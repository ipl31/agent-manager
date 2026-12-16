package ui

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/YoanWai/agent-manager/internal/status"
	"github.com/YoanWai/agent-manager/internal/store"
	"github.com/YoanWai/agent-manager/internal/testenv"
	tea "github.com/charmbracelet/bubbletea"
)

func TestQuitStopsFilteredAndArchivedSessionsAndPreservesResume(t *testing.T) {
	t.Parallel()
	m := buildModel(t)
	dir := t.TempDir()
	for _, name := range []string{"visible", "hidden", "archived"} {
		createSession(t, m, name, dir, "")
	}
	sessions := m.sessionRows()
	var visible store.Session
	for _, sess := range sessions {
		testenv.Must(t, m.services.store.SetAgentSessionID(sess.ID, sess.Name+"-conversation"))
		if sess.Name == "archived" {
			testenv.Must(t, m.services.store.SetArchived(sess.ID, true))
		}
		if sess.Name == "visible" {
			visible = sess
		}
	}
	queued := store.InboxMessage{SessionID: visible.ID, SenderID: "sender", Body: "queued before quit", Fingerprint: "proof", SentAt: time.Now()}
	_, err := m.services.store.Enqueue(queued, store.DefaultInboxLimits)
	testenv.Must(t, err)
	m.applyCmd(t, m.refreshCmd())
	m.rail.SetSearch("visible", false)
	if listed := m.listedSessions(); len(listed) != 1 || listed[0].ID != visible.ID {
		t.Fatalf("filtered list = %v, want only visible session", listed)
	}

	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'q'}})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'s'}})
	m.drainEffects(t)
	quit := m.nextEffectCmd()
	if quit == nil {
		t.Fatalf("workspace shutdown did not finish: %q", m.errBar.text)
	}
	msg := quit()
	if _, ok := msg.(tea.QuitMsg); !ok {
		t.Fatalf("shutdown completion = %T, want quit", msg)
	}
	for _, sess := range sessions {
		got, err := m.services.store.Get(sess.ID)
		testenv.Must(t, err)
		if m.services.tmux.Exists(sess.ID) || got.Status != status.Dead || got.Archived != (sess.Name == "archived") ||
			got.AgentSessionID != sess.Name+"-conversation" || got.Cwd != sess.Cwd {
			t.Errorf("%s after shutdown: %+v", sess.Name, got)
		}
	}

	argsFile := filepath.Join(t.TempDir(), "resume-args")
	tool := m.services.cfg.Tools[visible.Tool]
	tool.ResumeByIDCommand = argCaptureCommand(argsFile) + " --resume {id}"
	m.services.cfg.Tools[visible.Tool] = tool
	reopened, err := New(m.services.cfg, m.services.store, m.services.tmux, m.services.engine, m.services.hooks, "dev")
	testenv.Must(t, err)
	reopened.layout.width, reopened.layout.height = 120, 40
	reopened.applyCmd(t, reopened.refreshCmd())
	reopened.rail.SetSearch("visible", false)
	reopened.reviveAllDead()
	reopened.drainEffects(t)
	if args := readWhenWritten(t, argsFile); !strings.Contains(args, "--resume\nvisible-conversation") {
		t.Fatalf("revive args = %q", args)
	}
	message, ok, err := reopened.services.store.HeadMessage(visible.ID)
	testenv.Must(t, err)
	if !ok || message.Body != queued.Body {
		t.Fatalf("queued message after revive = %+v, present=%t", message, ok)
	}
}

func TestQuitShutdownIncludesAnAcceptedSpawn(t *testing.T) {
	t.Parallel()
	m := buildModel(t)
	spawn := submitFormSpawn(t, m, "spawning", t.TempDir())
	if _, cmd := m.quitWithSessions(true); cmd != nil || !m.effects.stopOnDrain {
		t.Fatal("shutdown should wait for the accepted spawn")
	}
	m.applyCmd(t, spawn)
	sessions, err := m.services.store.ListSessions(true)
	testenv.Must(t, err)
	if len(sessions) != 1 || sessions[0].Status != status.Dead || m.services.tmux.Exists(sessions[0].ID) {
		t.Fatalf("shutdown did not stop the accepted spawn: %v", sessions)
	}
}

func TestQuitShutdownKeepsManagerOpenOnPartialFailure(t *testing.T) {
	t.Parallel()
	m := buildModel(t)
	dir := t.TempDir()
	createSession(t, m, "blocked", dir, "")
	m.selectSessionRow(t, "blocked")
	waitForPreview(t, m)
	blocked := railSelectedSession(m)
	createSession(t, m, "stoppable", dir, "")
	m.selectSessionRow(t, "stoppable")
	stoppable := railSelectedSession(m)
	setSnapshot := m.services.setSnapshot
	m.services.setSnapshot = func(id, pane string) error {
		if id == blocked.ID {
			return errors.New("snapshot write refused")
		}
		return setSnapshot(id, pane)
	}

	m.quitWithSessions(true)
	m.drainEffects(t)
	if m.effects.Quitting || m.nextEffectCmd() != nil {
		t.Fatal("the manager should stay open after a partial shutdown")
	}
	if got := m.errBar.text; !strings.Contains(got, "stopped 1 local sessions") || !strings.Contains(got, "snapshot write refused") {
		t.Fatalf("shutdown error = %q", got)
	}
	if !m.services.tmux.Exists(blocked.ID) || m.services.tmux.Exists(stoppable.ID) {
		t.Fatal("shutdown should keep the failed session and stop the rest")
	}
	m.services.setSnapshot = setSnapshot
	m.quitWithSessions(true)
	m.drainEffects(t)
	if !m.effects.Quitting || m.services.tmux.Exists(blocked.ID) {
		t.Fatalf("retry did not stop remaining session: %q", m.errBar.text)
	}
}
