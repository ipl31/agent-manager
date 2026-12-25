package execution

import (
	"database/sql"
	"errors"
	"slices"
	"sort"

	"time"

	"github.com/YoanWai/agent-manager/internal/agentsession"

	"github.com/YoanWai/agent-manager/internal/store"

	"github.com/YoanWai/agent-manager/internal/tmux"
)

// idMinting reports whether a live, not-yet-captured session belongs to a
// tool that mints its own conversation id.
func (p *Runner) idMinting(sess store.Session, panes map[string]tmux.Pane) bool {
	return !sess.Archived && panes[sess.ID].PID != 0 && sess.AgentSessionID == "" &&
		p.sessionTools[sess.Tool].SessionStore != ""
}

func (p *Runner) isHeld(id string) bool {
	p.holdMu.Lock()
	defer p.holdMu.Unlock()
	return p.held[id]
}

func (p *Runner) holdGeneration() uint64 {
	p.holdMu.Lock()
	defer p.holdMu.Unlock()
	return p.holdSeq
}

// Bind under the hold lock. A hold can move a session to a different
// store, so any change after the scope read invalidates the peer list.
// Earlier holds still block if they touched a peer during this pass.
func (p *Runner) bindUnlessHeld(sess store.Session, agentID string, waitOn []string, since, scopedAt uint64) (bound, held bool, err error) {
	p.holdMu.Lock()
	defer p.holdMu.Unlock()
	if p.holdSeq > scopedAt || slices.ContainsFunc(waitOn, func(id string) bool { return p.held[id] || p.holdChangedAt[id] > since }) {
		return false, true, nil
	}
	bound, err = p.store.BindAgentSessionID(sess.ID, sess.Tool, agentID, sess.AgentLaunchedAt, sess.CaptureContext)
	return bound, false, err
}

// startCaptureIfIdle runs id capture off the poll lock. Capturing an
// some ids shell out to the tool's CLI, which can take seconds;
// doing it inside refreshOnce would hold runMu and stall every refresh,
// including a freshly submitted session's first appearance. One pass runs at
// a time, on a snapshot, and a pass that captures anything pokes a refresh so
// the UI and store pick up the new ids.
func (p *Runner) startCaptureIfIdle(sessions []store.Session, panes map[string]tmux.Pane, since uint64) {
	hasWork := false
	for _, sess := range sessions {
		if p.idMinting(sess, panes) && !p.isHeld(sess.ID) {
			hasWork = true
			break
		}
	}
	if !hasWork || !p.captureBusy.CompareAndSwap(false, true) {
		return
	}
	snapshot := append([]store.Session(nil), sessions...)
	p.captureWait.Add(1)
	go func() {
		defer p.captureWait.Done()
		defer p.captureBusy.Store(false)
		captured, err := p.captureAgentSessionIDs(snapshot, panes, since)
		if err != nil {
			p.mu.Lock()
			p.captureErr = err
			p.mu.Unlock()
		}
		if captured > 0 || err != nil {
			p.RequestRefresh()
		}
	}()
}

// captureAgentSessionIDs binds each not-yet-captured id-minting session to
// the conversation its CLI wrote, returning how many it bound. Sessions are
// processed in launch order so the earliest one claims
// the earliest unclaimed conversation in its directory; a later session
// started in the same directory then skips that one via claimed and captures
// its own. Launch times carry nanosecond precision, so sessions launched a
// moment apart in the same directory still order deterministically.
func (p *Runner) captureAgentSessionIDs(sessions []store.Session, panes map[string]tmux.Pane, since uint64) (int, error) {
	claimed := make(map[string]bool, len(sessions))
	for _, sess := range sessions {
		if sess.AgentSessionID != "" {
			claimed[sess.AgentSessionID] = true
		}
		// A restart's old conversation still sits in the directory, newer
		// than every other candidate; claiming it keeps the fresh run from
		// binding straight back to the context the restart dropped.
		if sess.RetiredAgentSessionID != "" {
			claimed[sess.RetiredAgentSessionID] = true
		}
	}
	pending := make([]int, 0, len(sessions))
	for i, sess := range sessions {
		if p.idMinting(sess, panes) {
			pending = append(pending, i)
		}
	}
	sort.SliceStable(pending, func(a, b int) bool {
		return sessions[pending[a]].LaunchTime().Before(sessions[pending[b]].LaunchTime())
	})
	type scope struct{ store, cwd, path string }
	overlaps := func(a, b scope) bool {
		return a.store == b.store && a.cwd == b.cwd && (a.path == "" || b.path == "" || a.path == b.path || agentsession.SameStore(a.path, b.path))
	}
	type captureTarget struct {
		scope
		context *store.CaptureContext
	}
	targetFor := func(sess store.Session) captureTarget {
		target := captureTarget{scope: scope{store: p.sessionTools[sess.Tool].SessionStore, cwd: sess.Cwd}, context: sess.CaptureContext}
		if target.context != nil && target.context.Store != target.store {
			target.context = nil
			target.cwd = agentsession.StoreIdentity(target.cwd)
			return target
		}
		if target.context == nil && sess.Environment == "" {
			session := agentsession.Launch{Cwd: sess.Cwd, Profile: sess.Choice.Profile}
			target.context = session.CaptureContext(target.store)
		}
		if target.context != nil {
			target.scope = scope{store: target.context.Store, cwd: target.context.Cwd, path: agentsession.StoreIdentity(target.context.Path)}
		}
		target.cwd = agentsession.StoreIdentity(target.cwd)
		return target
	}
	// Archived rows count too: a restore holds its session while still archived.
	scopedAt := p.holdGeneration()
	everySession, err := p.store.ListSessions(true)
	if err != nil {
		return 0, err
	}
	relaunchScopes := map[scope]int{}
	var heldScopes []scope
	scopePeers := map[scope][]string{}
	for _, sess := range everySession {
		target := targetFor(sess)
		scopePeers[target.scope] = append(scopePeers[target.scope], sess.ID)
		if p.idMinting(sess, panes) && (!sess.AgentLaunchedAt.IsZero() || sess.RelaunchSnapshot != nil) {
			relaunchScopes[target.scope]++
		}
		if p.isHeld(sess.ID) {
			// A held launch can still move to a different store during the
			// action. Protect its workspace until the action settles.
			heldScopes = append(heldScopes, scope{store: target.store, cwd: target.cwd})
		}
	}
	captured := 0
cands:
	for _, i := range pending {
		sess := sessions[i]
		target := targetFor(sess)
		// A held session still counts as a peer so another session cannot
		// take a conversation the held launch is about to claim.
		if p.isHeld(sess.ID) {
			heldScopes = append(heldScopes, target.scope)
			continue
		}
		if target.context == nil && sess.CaptureContext == nil && sess.Environment != "" {
			target.context = p.recoverCaptureContext(sess, target.store, panes[sess.ID].TTY)
		}
		if target.context == nil || target.context.Unavailable || target.context.LaunchStamp != store.LaunchStamp(sess.AgentLaunchedAt) && sess.CaptureContext != nil {
			p.clearRecaptureSeen(sess.ID)
			continue
		}
		if slices.ContainsFunc(heldScopes, func(held scope) bool { return overlaps(target.scope, held) }) {
			p.clearRecaptureSeen(sess.ID)
			continue
		}
		session := agentsession.Launch{Cwd: target.context.Cwd, Capture: target.context}
		var agentID string
		var ok bool
		if sess.AgentLaunchedAt.IsZero() && sess.RelaunchSnapshot == nil {
			agentID, ok = agentsession.Capture(target.store, session, sess.LaunchTime(), claimed, panes[sess.ID].TTY)
		} else {
			count := 0
			for peer, n := range relaunchScopes {
				if overlaps(target.scope, peer) {
					count += n
				}
			}
			if count > 1 {
				p.clearRecaptureSeen(sess.ID)
				continue
			}
			if sess.RelaunchSnapshot == nil {
				// No pre-launch snapshot means the relaunch predates snapshot
				// capture; recapture refuses rather than guess.
				continue
			}
			agentID, ok = agentsession.Recapture(target.store, session, sess.RelaunchSnapshot, claimed)
			if ok && !p.stableRecapture(sess.ID, sess.AgentLaunchedAt, agentID) {
				// First sighting: bind once the next pass sees it again, so
				// a picker still settling is not mistaken for the resumed
				// conversation.
				continue cands
			}
		}
		if !ok {
			p.clearRecaptureSeen(sess.ID)
			continue
		}
		// The raw field, never LaunchTime(): the compare-and-set matches the
		// stored column, which is zero for a session that never restarted,
		// while LaunchTime() answers CreatedAt and would match nothing.
		var peers []string
		for peer, ids := range scopePeers {
			if overlaps(target.scope, peer) {
				peers = append(peers, ids...)
			}
		}
		bound, held, err := p.bindUnlessHeld(sess, agentID, peers, since, scopedAt)
		if held {
			heldScopes = append(heldScopes, target.scope)
			continue
		}
		if err != nil {
			return captured, err
		}
		if !bound {
			// The session was restarted (or bound elsewhere) while this pass
			// was reading the tool's store, so this id answers a launch that
			// is over. The next pass captures the one now in the pane. A bind
			// or restart that landed after this pass's snapshot still claims
			// its ids.
			current, err := p.store.Get(sess.ID)
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				return captured, err
			}
			if current.AgentSessionID != "" {
				claimed[current.AgentSessionID] = true
			}
			if current.RetiredAgentSessionID != "" {
				claimed[current.RetiredAgentSessionID] = true
			}
			continue
		}
		claimed[agentID] = true
		captured++
	}
	return captured, nil
}

func (p *Runner) stableRecapture(sessID string, launchedAt time.Time, agentID string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	want := recaptureSighting{agentID: agentID, launchedAt: launchedAt}
	if p.recaptureSeen[sessID] == want {
		delete(p.recaptureSeen, sessID)
		return true
	}
	p.recaptureSeen[sessID] = want
	return false
}

// A later sighting starts its two-pass count fresh.
func (p *Runner) clearRecaptureSeen(sessID string) {
	p.mu.Lock()
	delete(p.recaptureSeen, sessID)
	p.mu.Unlock()
}
