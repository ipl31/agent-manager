package ui

import (
	"fmt"
	"slices"
	"strings"

	remote "github.com/YoanWai/agent-manager/internal/remote/value"
	"github.com/YoanWai/agent-manager/internal/store"
	uiconnections "github.com/YoanWai/agent-manager/internal/ui/connections"
	uilink "github.com/YoanWai/agent-manager/internal/ui/connections/link"
	uidialogs "github.com/YoanWai/agent-manager/internal/ui/dialogs"
	"github.com/YoanWai/agent-manager/internal/ui/presentation"
	uirail "github.com/YoanWai/agent-manager/internal/ui/rail"
	uirailpersist "github.com/YoanWai/agent-manager/internal/ui/rail/persist"
	uilifecycle "github.com/YoanWai/agent-manager/internal/ui/session/lifecycle"
	"github.com/YoanWai/agent-manager/internal/ui/spawn"
	tea "github.com/charmbracelet/bubbletea"
)

type markedActions struct {
	local   uilifecycle.Target
	remote  []uilink.Call
	skipped []string
}

var markedLifecycle = map[uirail.ActionKind]uilifecycle.Action{
	uirail.Archive: uilifecycle.Archive, uirail.Restore: uilifecycle.Restore,
	uirail.Kill: uilifecycle.Kill, uirail.Revive: uilifecycle.Revive, uirail.Delete: uilifecycle.Remove,
}

func (m *Model) runMarkedIntent(intent uirail.Intent) tea.Cmd {
	if intent.Kind == uirail.MoveToGroup {
		return m.openMarkedMove(intent.Marked)
	}
	action := markedLifecycle[intent.Kind]
	batch := markedActions{local: uilifecycle.Target{
		Action: action, Batch: true, Selection: uilifecycle.Selection{Kind: uilifecycle.SelectMarked},
	}}
	acknowledged := false
	remoteCalls, remoteSkipped := m.markedRemoteActions(intent)
	batch.remote, batch.skipped = remoteCalls, remoteSkipped
	for _, target := range intent.Marked {
		if target.Remote() {
			continue
		}
		sess, ok := m.sessionByID(target.SessionID)
		if !ok {
			continue
		}
		if intent.Kind == uirail.MarkIdle {
			acknowledged = m.queueAcknowledge(sess) || acknowledged
			continue
		}
		if !m.markedLifecycleApplies(action, sess) {
			continue
		}
		if m.ledger.lifecycle.Overlaps(uilifecycle.Target{Sessions: []store.Session{sess}}) {
			batch.skipped = append(batch.skipped, sess.Name+" (action already in progress)")
			continue
		}
		batch.local.Sessions = append(batch.local.Sessions, sess)
	}

	if action == uilifecycle.Remove {
		m.filterMarkedDeletes(&batch)
	}
	count := len(batch.local.Sessions)
	for _, request := range batch.remote {
		count += max(1, len(request.Sessions))
	}
	if count == 0 && !acknowledged && len(batch.skipped) == 0 {
		if action == uilifecycle.Kill || action == uilifecycle.Revive {
			m.reportErr("no marked sessions to " + string(action))
		}
		return nil
	}
	if count > 0 && (action == uilifecycle.Kill || action == uilifecycle.Remove) {
		label := fmt.Sprintf("%s %d marked session%s?", action, count, pluralSuffix(count))
		if len(batch.skipped) > 0 {
			label += " " + skippedMarks(batch.skipped)
		}
		m.openConfirm(confirmTarget{
			prompt: uidialogs.Confirm{Action: uidialogs.ConfirmAction(action), Label: label},
			marked: &batch,
		})
		return nil
	}
	return m.queueMarked(batch)
}

func pluralSuffix(count int) string {
	if count == 1 {
		return ""
	}
	return "s"
}

func (m *Model) markedLifecycleApplies(action uilifecycle.Action, sess store.Session) bool {
	switch action {
	case uilifecycle.Kill:
		return !sess.Archived && m.sessionWindowProjectedLive(sess.ID)
	case uilifecycle.Revive:
		return !sess.Archived && (!m.isShell(sess.Tool) || !m.sessionWindowProjectedLive(sess.ID))
	case uilifecycle.Archive:
		return !sess.Archived
	case uilifecycle.Restore:
		return sess.Archived
	}
	return true
}

func (m *Model) markedRemote(row uiconnections.Row, kind uirail.ActionKind) (uilink.Call, string) {
	call := uiconnections.SessionCall(row, kind, m.listKeyHint)
	if call.Refusal != "" {
		return uilink.Call{}, call.Refusal
	}
	if !call.Answered {
		return uilink.Call{}, uirail.RemoteRefusal(uiconnections.Refusals[kind])
	}
	if call.Op == uiconnections.OpNone {
		return uilink.Call{}, ""
	}
	if call.Op == uiconnections.OpCloseTerminal && row.ParentID != "" {
		return uilink.Call{}, "only its parent session can close this nested terminal"
	}
	if call.Op == uiconnections.OpCloseTerminal && !row.OpenedWithoutSession {
		return uilink.Call{}, "this terminal was opened in the host manager"
	}
	if refusal, offline := m.ssh.Offline(row.Host); offline {
		return uilink.Call{}, refusal
	}
	request := remoteCall(row.Host, row.Ref, row.Name)
	request.Op, request.Dead = remoteOp[call.Op], call.Dead
	if call.Op == uiconnections.OpMove {
		request.Op = uilink.Move
	}
	if m.remoteAnyInFlight(request) {
		return uilink.Call{}, "action already in progress"
	}
	return request, ""
}

func (m *Model) markedRemoteActions(intent uirail.Intent) ([]uilink.Call, []string) {
	marked := make(map[remote.Ref]bool)
	var rows []uiconnections.Row
	var skipped []string
	for _, target := range intent.Marked {
		if !target.Remote() {
			continue
		}
		if row, ok := m.ssh.Row(target); ok {
			rows = append(rows, row)
			marked[row.Ref] = true
		} else {
			skipped = append(skipped, target.SessionID+" on "+target.Host+" (row unavailable)")
		}
	}
	var calls []uilink.Call
	covered := make(map[remote.Ref]bool)
	for _, terminal := range []bool{false, true} {
		for _, row := range rows {
			if row.Terminal != terminal || covered[row.Ref] {
				continue
			}
			call, refusal := m.markedRemote(row, intent.Kind)
			if refusal == "" {
				refusal = m.confirmMarkedRemoteFamily(row, &call, marked, covered)
			}
			if refusal != "" {
				skipped = append(skipped, skippedRemote(row, refusal))
			} else if call.Op != 0 {
				calls = append(calls, call)
			}
		}
	}
	return calls, skipped
}

func (m *Model) confirmMarkedRemoteFamily(row uiconnections.Row, call *uilink.Call, marked, covered map[remote.Ref]bool) string {
	if call.Op != uilink.Delete && call.Op != uilink.Archive && call.Op != uilink.Restore {
		return ""
	}
	family := []string{row.Ref.ID}
	for _, id := range m.ssh.Nested(row.Host, row.Ref.ID) {
		child, _ := m.ssh.Row(uirail.Selection{Kind: uirail.SessionRow, Host: row.Host, SessionID: id})
		if call.Op != uilink.Delete && child.Archived != row.Archived {
			continue
		}
		if !marked[child.Ref] {
			return "mark its affected terminals too, or use its individual action"
		}
		family = append(family, id)
	}
	call.Sessions = family
	if m.remoteAnyInFlight(*call) {
		return "action already in progress"
	}
	for _, id := range family {
		covered[remote.Ref{Host: row.Host, ID: id}] = true
	}
	return ""
}

func (m *Model) filterMarkedDeletes(batch *markedActions) {
	eligible := make(map[string]bool)
	for _, sess := range batch.local.Sessions {
		eligible[sess.ID] = true
	}
	blocked := make(map[string]bool)
	for _, child := range m.workspace.sessions {
		if child.ParentID != "" && !eligible[child.ID] {
			blocked[child.ParentID] = true
		}
	}
	batch.local.Sessions = slices.DeleteFunc(batch.local.Sessions, func(sess store.Session) bool {
		if !blocked[sess.ID] {
			return false
		}
		batch.skipped = append(batch.skipped, sess.Name+" (delete its unmarked terminals first, or use its individual delete action)")
		return true
	})
}

func skippedRemote(row uiconnections.Row, reason string) string {
	return row.Name + " on " + row.Host + " (" + reason + ")"
}

func skippedMarks(skipped []string) string {
	return "Skipped " + presentation.EscapeControlsInline(strings.Join(skipped, "; "))
}

func (m *Model) queueMarked(batch markedActions) tea.Cmd {
	m.clearErr()
	var cmds []tea.Cmd
	if len(batch.local.Sessions) > 0 {
		if m.ledger.lifecycle.Overlaps(batch.local) {
			batch.skipped = append(batch.skipped, "local selection (action already in progress)")
		} else {
			cmds = append(cmds, m.queueLifecycle(batch.local, batch.local.Action == uilifecycle.Revive, "no marked sessions to revive"))
		}
	}
	var admitted []uilink.Call
	for _, request := range batch.remote {
		if refusal, offline := m.ssh.Offline(request.Host); offline {
			batch.skipped = append(batch.skipped, request.Name+" on "+request.Host+" ("+refusal+")")
		} else if m.remoteAnyInFlight(request) {
			batch.skipped = append(batch.skipped, request.Name+" on "+request.Host+" (action already in progress)")
		} else {
			admitted = append(admitted, request)
		}
	}
	if len(admitted) > 0 && !m.effects.Quitting {
		m.effects.NextChain++
		chain := m.effects.NextChain
		if m.effects.markedRemoteBatches == nil {
			m.effects.markedRemoteBatches = make(map[uint64]*markedRemoteOutcome)
		}
		m.effects.markedRemoteBatches[chain] = &markedRemoteOutcome{pending: len(admitted), skipped: batch.skipped}
		for _, request := range admitted {
			m.enqueueEffect(request, chain, false)
		}
		m.rebuildRows()
		cmds = append(cmds, m.startStartupTick())
	}
	if len(batch.skipped) > 0 {
		m.reportErr(skippedMarks(batch.skipped))
	}
	return tea.Batch(append(cmds, m.nextEffectCmd())...)
}

type markedRemoteOutcome struct {
	pending, completed         int
	skipped, failures, notices []string
}

func (m *Model) finishMarkedRemote(chain uint64, batch *markedRemoteOutcome, request uilink.Call, result uilink.Result, err error) tea.Cmd {
	name := request.Name + " on " + request.Host
	if err != nil {
		batch.failures = append(batch.failures, name+" ("+err.Error()+")")
	} else {
		batch.completed += max(1, len(request.Sessions))
		if result.Notice != "" {
			batch.notices = append(batch.notices, name+" ("+result.Notice+")")
		}
	}
	batch.pending--
	if batch.pending == 0 {
		delete(m.effects.markedRemoteBatches, chain)
		lines := []string{fmt.Sprintf("Completed %d marked SSH session%s", batch.completed, pluralSuffix(batch.completed))}
		if len(batch.skipped) != 0 {
			lines = append(lines, skippedMarks(batch.skipped))
		}
		if len(batch.failures) != 0 {
			lines = append(lines, "Failed "+presentation.EscapeControlsInline(strings.Join(batch.failures, "; ")))
		}
		if len(batch.notices) != 0 {
			lines = append(lines, presentation.EscapeControlsInline(strings.Join(batch.notices, "; ")))
		}
		if len(lines) == 1 {
			m.reportDone(lines[0])
		} else {
			m.reportErr(strings.Join(lines, ". "))
		}
	}
	m.rebuildRows()
	return m.ssh.PollHost(request.Host)
}

type markedMoveRoot struct {
	moveRoot
	local   []store.Session
	remote  []uiconnections.Row
	skipped []string
}

func (m *Model) openMarkedMove(targets []uirail.Selection) tea.Cmd {
	root := markedMoveRoot{moveRoot: moveRoot{m}}
	for _, target := range targets {
		if !target.Remote() {
			if sess, ok := m.sessionByID(target.SessionID); ok {
				root.local = append(root.local, sess)
			}
			continue
		}
		row, ok := m.ssh.Row(target)
		if !ok {
			continue
		}
		if row.Terminal {
			root.remote = append(root.remote, row)
			continue
		}
		_, refusal := m.markedRemote(row, uirail.MoveToGroup)
		if refusal != "" {
			root.skipped = append(root.skipped, skippedRemote(row, refusal))
		} else {
			root.remote = append(root.remote, row)
		}
	}
	var paths []string
	var firstID, firstGroup string
	if len(root.local) > 0 {
		firstID, firstGroup = root.local[0].ID, root.local[0].Group
		paths = appendMovePaths(paths, m.groupPickerIncluding(firstGroup, m.rail.ShowArchived()))
	}
	for _, row := range root.remote {
		if row.Terminal {
			continue
		}
		if firstID == "" {
			firstID, firstGroup = row.Ref.ID, row.Group
		}
		paths = appendMovePaths(paths, m.remoteMovePicker(row))
	}
	if firstID == "" {
		for _, row := range root.remote {
			_, refusal := m.markedRemote(row, uirail.MoveToGroup)
			root.skipped = append(root.skipped, skippedRemote(row, refusal))
		}
		if len(root.skipped) > 0 {
			m.reportErr(skippedMarks(root.skipped))
		}
		return nil
	}
	options, index := spawn.Options(paths, nil, func(string) bool { return false }, firstGroup)
	picker := spawn.Picker{Groups: options, GroupIndex: index}
	if len(root.local) > 0 && !slices.ContainsFunc(root.remote, func(row uiconnections.Row) bool { return !row.Terminal }) &&
		!slices.ContainsFunc(root.local, func(sess store.Session) bool { return !m.isShell(sess.Tool) }) {
		parentID := ""
		if len(root.local) == 1 && root.local[0].Archived {
			parentID = root.local[0].ParentID
		}
		uidialogs.NestAgents(&picker, m.agentMoveTargets(parentID), parentID)
	}
	move := uidialogs.MoveSession(firstID)
	m.gens.dialog++
	m.push(uidialogs.NewMoveSurface(root, move, picker, m.prefs.glyphMode))
	if len(root.skipped) > 0 {
		m.reportErr(skippedMarks(root.skipped))
	}
	return nil
}

func appendMovePaths(paths []string, picker spawn.Picker) []string {
	for _, option := range picker.Groups {
		if option.Path != "" && !slices.Contains(paths, option.Path) {
			paths = append(paths, option.Path)
		}
	}
	return paths
}

func hasMovePath(picker spawn.Picker, path string) bool {
	return slices.ContainsFunc(picker.Groups, func(option spawn.GroupOption) bool { return option.Path == path })
}

func (r markedMoveRoot) PlaceMove(_ uidialogs.Move, picker *spawn.Picker) tea.Cmd {
	r.Pop()
	destination := picker.Picked()
	group := destination.Path
	batch := markedActions{skipped: r.skipped}
	local := make(map[string]bool)
	for _, sess := range r.local {
		if hasMovePath(r.groupPickerIncluding(sess.Group, r.rail.ShowArchived()), group) {
			local[sess.ID] = true
		} else {
			batch.skipped = append(batch.skipped, sess.Name+" (destination unavailable locally)")
		}
	}
	// Place parents first, then verify at execution whether the parent's
	// placement actually carried each marked child.
	for _, covered := range []bool{false, true} {
		for _, sess := range r.local {
			if !local[sess.ID] || local[sess.ParentID] != covered {
				continue
			}
			mutation := uirail.Mutation{Kind: uirail.PlaceSession, SessionID: sess.ID, Group: group, ParentID: destination.SessionID}
			placement := uirailpersist.Precondition{
				Verify: true, SourceGroup: sess.Group, SourceParentID: sess.ParentID,
				TargetID: destination.SessionID, TargetGroup: group, CheckCarriedChild: covered,
			}
			r.effects.NextChain++
			r.enqueueEffect(uirailpersist.Request{Mutation: mutation, Placement: placement}, r.effects.NextChain, false)
		}
	}
	carried := make(map[remote.Ref]bool)
	for _, row := range r.remote {
		if row.Terminal {
			continue
		}
		now, ok := r.ssh.Row(uirail.Selection{Kind: uirail.SessionRow, Host: row.Host, SessionID: row.Ref.ID})
		if !ok {
			batch.skipped = append(batch.skipped, skippedRemote(row, "row unavailable"))
			continue
		}
		if now.Group == group {
			continue
		}
		host, _ := r.ssh.Host(now.Host)
		groups := make(map[string]bool, len(host.Groups))
		for _, option := range host.Groups {
			groups[option.Path] = option.Archived
		}
		if _, exists := groups[group]; group != "" && (!exists || store.EffectivelyArchived(groups, group)) {
			batch.skipped = append(batch.skipped, skippedRemote(now, "destination unavailable on this host"))
			continue
		}
		request, refusal := r.markedRemote(now, uirail.MoveToGroup)
		if refusal != "" {
			batch.skipped = append(batch.skipped, skippedRemote(now, refusal))
			continue
		}
		request.Group = group
		batch.remote = append(batch.remote, request)
		for _, id := range r.ssh.Nested(now.Host, now.Ref.ID) {
			carried[remote.Ref{Host: now.Host, ID: id}] = true
		}
	}
	for _, row := range r.remote {
		if row.Terminal && !carried[row.Ref] {
			_, refusal := r.markedRemote(row, uirail.MoveToGroup)
			batch.skipped = append(batch.skipped, skippedRemote(row, refusal))
		}
	}
	return r.queueMarked(batch)
}
