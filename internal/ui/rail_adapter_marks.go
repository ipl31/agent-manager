package ui

import (
	"fmt"
	"strings"

	"github.com/YoanWai/agent-manager/internal/store"
	uiconnections "github.com/YoanWai/agent-manager/internal/ui/connections"
	uilink "github.com/YoanWai/agent-manager/internal/ui/connections/link"
	uidialogs "github.com/YoanWai/agent-manager/internal/ui/dialogs"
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
	for _, target := range intent.Marked {
		if target.Remote() {
			row, exists := m.ssh.Row(target)
			if !exists {
				batch.skipped = append(batch.skipped, target.SessionID+" on "+target.Host+" (row unavailable)")
				continue
			}
			call, refusal := m.markedRemote(row, intent.Kind)
			switch {
			case refusal != "":
				batch.skipped = append(batch.skipped, skippedRemote(row, refusal))
			case call.Op != 0:
				batch.remote = append(batch.remote, call)
			}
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

	count := len(batch.local.Sessions) + len(batch.remote)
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
		return !sess.Archived && !m.sessionWindowProjectedLive(sess.ID)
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
	if refusal, offline := m.ssh.Offline(row.Host); offline {
		return uilink.Call{}, refusal
	}
	switch call.Op {
	case uiconnections.OpDelete, uiconnections.OpArchive, uiconnections.OpRestore:
		// These SSH calls operate on a family, and cannot take an explicit
		// set of terminal IDs.
		if row.Terminals > 0 {
			return uilink.Call{}, "the SSH action also affects its nested terminals"
		}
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

func skippedRemote(row uiconnections.Row, reason string) string {
	return row.Name + " on " + row.Host + " (" + reason + ")"
}

func skippedMarks(skipped []string) string {
	return "Skipped " + strings.Join(skipped, "; ")
}

func (m *Model) queueMarked(batch markedActions) tea.Cmd {
	m.clearErr()
	var cmds []tea.Cmd
	if len(batch.local.Sessions) > 0 {
		if m.ledger.lifecycle.Overlaps(batch.local) {
			batch.skipped = append(batch.skipped, "local selection (action already in progress)")
		} else {
			cmds = append(cmds, m.queueLifecycle(batch.local, false, "no marked sessions to revive"))
		}
	}
	for _, request := range batch.remote {
		if refusal, offline := m.ssh.Offline(request.Host); offline {
			batch.skipped = append(batch.skipped, request.Name+" on "+request.Host+" ("+refusal+")")
		} else {
			cmds = append(cmds, m.queueRemote(request))
		}
	}
	if len(batch.skipped) > 0 {
		m.reportErr(skippedMarks(batch.skipped))
	}
	return tea.Batch(append(cmds, m.nextEffectCmd())...)
}

type markedMoveRoot struct {
	moveRoot
	local   []store.Session
	remote  []uiconnections.Row
	skipped []string
}

func (m *Model) openMarkedMove(targets []uirail.Selection) tea.Cmd {
	root := markedMoveRoot{moveRoot: moveRoot{m}}
	host := ""
	local := false
	for _, target := range targets {
		if !target.Remote() {
			local = true
			break
		}
	}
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
		_, refusal := m.markedRemote(row, uirail.MoveToGroup)
		if refusal == "" && (local || host != "" && target.Host != host) {
			refusal = "the destination belongs to a different host"
		}
		if refusal != "" {
			root.skipped = append(root.skipped, skippedRemote(row, refusal))
		} else {
			host = row.Host
			root.remote = append(root.remote, row)
		}
	}
	var move uidialogs.Move
	var picker spawn.Picker
	switch {
	case len(root.local) > 0:
		first := root.local[0]
		move = uidialogs.MoveSession(first.ID)
		picker = m.groupPickerIncluding(first.Group, m.rail.ShowArchived())
	case len(root.remote) > 0:
		first := root.remote[0]
		move = uidialogs.MoveSession(first.Ref.ID)
		picker = m.remoteMovePicker(first)
	default:
		if len(root.skipped) > 0 {
			m.reportErr(skippedMarks(root.skipped))
		}
		return nil
	}
	m.gens.dialog++
	m.push(uidialogs.NewMoveSurface(root, move, picker, m.prefs.glyphMode))
	if len(root.skipped) > 0 {
		m.reportErr(skippedMarks(root.skipped))
	}
	return nil
}

func (r markedMoveRoot) PlaceMove(_ uidialogs.Move, picker *spawn.Picker) tea.Cmd {
	r.Pop()
	group := picker.GroupPath()
	// A marked terminal moves before its parent, whose move also updates
	// the group of any terminals that stay nested under it.
	for _, nested := range []bool{true, false} {
		for _, sess := range r.local {
			if (sess.ParentID != "") != nested {
				continue
			}
			mutation := uirail.Mutation{Kind: uirail.PlaceSession, SessionID: sess.ID, Group: group}
			r.enqueueEffect(uirailpersist.Request{Mutation: mutation,
				Placement: uirailpersist.Precondition{Verify: true, SourceGroup: sess.Group, SourceParentID: sess.ParentID},
			}, 0, false)
		}
	}
	batch := markedActions{skipped: r.skipped}
	for _, row := range r.remote {
		now, ok := r.ssh.Row(uirail.Selection{Kind: uirail.SessionRow, Host: row.Host, SessionID: row.Ref.ID})
		if !ok {
			batch.skipped = append(batch.skipped, skippedRemote(row, "row unavailable"))
			continue
		}
		if now.Group != group {
			request := remoteCall(now.Host, now.Ref, now.Name)
			request.Op, request.Group = uilink.Move, group
			batch.remote = append(batch.remote, request)
		}
	}
	return r.queueMarked(batch)
}
