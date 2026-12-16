package ui

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/YoanWai/agent-manager/internal/sessioncmd"
	"github.com/YoanWai/agent-manager/internal/status"
	"github.com/YoanWai/agent-manager/internal/store"
	"github.com/YoanWai/agent-manager/internal/testenv"
	"github.com/YoanWai/agent-manager/internal/tmux"
	tea "github.com/charmbracelet/bubbletea"
)

func TestQuitStopsFilteredAndArchivedSessionsAndPreservesResume(t *testing.T) {
	t.Parallel()
	m := buildModel(t)
	t.Cleanup(m.ReleaseWorkspaceLock)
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
	m.StopEffects()
	m.ReleaseWorkspaceLock()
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
	t.Cleanup(m.ReleaseWorkspaceLock)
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
	t.Cleanup(m.ReleaseWorkspaceLock)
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

func TestQuitShutdownReadsTheConversationBeforeStoppingItsProcess(t *testing.T) {
	testenv.SkipPOSIXShell(t)
	for _, style := range []string{"muse", "antigravity"} {
		t.Run(style, func(t *testing.T) {
			m := buildModel(t)
			t.Cleanup(m.ReleaseWorkspaceLock)
			dir, ext := filepath.Join(t.TempDir(), "muse", "sessions"), ".json"
			if style == "antigravity" {
				dir, ext = filepath.Join(t.TempDir(), "antigravity-cli", "presence"), ".lock"
			}
			testenv.Must(t, os.MkdirAll(dir, 0o755))
			tool := m.services.cfg.Tools["claude"]
			tool.SessionReport = style
			script := "exec 3>\"$1\"; echo ready-to-switch; read answer; exec 3>\"$2\"; echo switched-conversation; exec cat"
			tool.Command = "sh -c " + tmux.ShellQuote(script) + " -- " + tmux.ShellQuote(filepath.Join(dir, "previous"+ext)) + " " + tmux.ShellQuote(filepath.Join(dir, "current"+ext))
			m.services.cfg.Tools["claude"] = tool
			createSession(t, m, "switching", t.TempDir(), "")
			sess := m.sessionRows()[0]
			waitForText := func(marker string) {
				t.Helper()
				if !testenv.WaitFor(10*time.Second, func() bool {
					pane, err := m.services.tmux.CapturePane(sess.ID)
					return err == nil && strings.Contains(pane, marker)
				}) {
					t.Fatalf("session never drew %q", marker)
				}
			}
			waitForText("ready-to-switch")
			testenv.Must(t, m.services.store.SetAgentSessionID(sess.ID, "previous"))
			testenv.Must(t, m.services.tmux.SendKeys(sess.ID, "Enter"))
			waitForText("switched-conversation")
			agentFile := m.services.hooks.AgentFile(sess.ID)
			original, err := os.ReadFile(agentFile)
			testenv.Must(t, err)
			testenv.Must(t, os.Remove(agentFile))
			testenv.Must(t, os.Mkdir(agentFile, 0o700))
			m.quitWithSessions(true)
			m.drainEffects(t)
			if m.effects.Quitting || !m.services.tmux.Exists(sess.ID) || !strings.Contains(m.errBar.text, "reading the current conversation") {
				t.Fatalf("shutdown should keep the pane live if the conversation is unreadable: %q", m.errBar.text)
			}
			testenv.Must(t, os.Remove(agentFile))
			testenv.Must(t, os.WriteFile(agentFile, original, 0o600))

			m.quitWithSessions(true)
			m.drainEffects(t)
			row, err := m.services.store.Get(sess.ID)
			testenv.Must(t, err)
			if row.AgentSessionID != "current" || row.Status != status.Dead {
				t.Fatalf("shutdown stored conversation %q and status %q: %s", row.AgentSessionID, row.Status, m.errBar.text)
			}
		})
	}
}

func TestQuitShutdownRefusesItsHostingPane(t *testing.T) {
	testenv.SkipPOSIXShell(t)
	m := buildModel(t)
	for _, name := range []string{"first", "host"} {
		createSession(t, m, name, t.TempDir(), "")
	}
	m.selectSessionRow(t, "host")
	host := railSelectedSession(m)
	raw, err := exec.Command(tmux.Binary, tmux.SocketArgs(m.services.tmux.SocketName(), "display-message", "-p", "-t", tmux.PaneTarget(host.ID), "#{socket_path},#{pid},0 #{pane_id}")...).Output()
	testenv.Must(t, err)
	env, pane, _ := strings.Cut(strings.TrimSpace(string(raw)), " ")
	t.Setenv("TMUX", env)
	t.Setenv("TMUX_PANE", pane)

	m.quitWithSessions(true)
	m.drainEffects(t)
	if m.effects.Quitting || !strings.Contains(m.errBar.text, "running inside a managed session") {
		t.Fatalf("hosting pane was not refused: %q", m.errBar.text)
	}
	for _, sess := range m.sessionRows() {
		if !m.services.tmux.Exists(sess.ID) {
			t.Errorf("session %s was killed before the refusal", sess.Name)
		}
	}
}

func TestQuitShutdownReportsSocketPermissionDenied(t *testing.T) {
	testenv.SkipPOSIXShell(t)
	m := buildModel(t)
	createSession(t, m, "live", t.TempDir(), "")
	tmuxThroughWrapper(t, m, `case " $* " in *" list-sessions "*) echo 'error connecting to /tmp/agentmgr (Permission denied)' >&2; exit 1 ;; esac`)
	m.quitWithSessions(true)
	m.drainEffects(t)
	if m.effects.Quitting || !strings.Contains(m.errBar.text, "Permission denied") || !m.services.tmux.Exists(m.sessionRows()[0].ID) {
		t.Fatalf("permission denial did not leave the manager and session running: %q", m.errBar.text)
	}
}

func TestQuitShutdownBlocksLaunchThroughCompletion(t *testing.T) {
	t.Parallel()
	m := buildModel(t)
	t.Cleanup(m.ReleaseWorkspaceLock)
	dir := t.TempDir()
	createSession(t, m, "first", dir, "")
	waitForPreview(t, m)
	otherDriver, err := tmux.NewWithSocket(m.services.tmux.SocketName())
	testenv.Must(t, err)
	other, err := sessioncmd.NewLifecycle(sessioncmd.Runtime{
		Config: m.services.cfg, Store: m.services.store, Driver: otherDriver, Hooks: m.services.hooks,
		Snapshot: m.services.store.SetSnapshot,
	})
	testenv.Must(t, err)
	var during error
	launch := func() error {
		_, err := other.Launch(sessioncmd.LaunchRequest{
			Session: store.Session{ID: newID(), Name: "late", Cwd: dir, Tool: shellToolName, Status: status.Starting},
			Tool:    m.services.cfg.Tools[shellToolName],
		})
		return err
	}
	m.services.setSnapshot = func(id, pane string) error {
		during = launch()
		return m.services.store.SetSnapshot(id, pane)
	}
	m.quitWithSessions(true)
	m.drainEffects(t)
	if !m.effects.Quitting || during == nil || !strings.Contains(during.Error(), "shutdown in progress") {
		t.Fatalf("shutdown=%t, concurrent launch error=%v, UI error=%q", m.effects.Quitting, during, m.errBar.text)
	}
	if err := launch(); err == nil || !strings.Contains(err.Error(), "shutdown in progress") {
		t.Fatalf("launch before quitting finished: %v", err)
	}
	m.StopEffects()
	if err := launch(); err == nil || !strings.Contains(err.Error(), "shutdown in progress") {
		t.Fatalf("launch during runtime teardown: %v", err)
	}
	m.ReleaseWorkspaceLock()
	testenv.Must(t, launch())
}

func TestQuitShutdownRetriesBookkeepingAfterPaneDies(t *testing.T) {
	t.Parallel()
	m := buildModel(t)
	t.Cleanup(m.ReleaseWorkspaceLock)
	createSession(t, m, "archived", t.TempDir(), "")
	sess := m.sessionRows()[0]
	st := m.services.store
	testenv.Must(t, st.SetArchived(sess.ID, true))
	testenv.Must(t, st.UpdateStatus(sess.ID, status.Starting))
	path := m.services.hooks.StatusFile(sess.ID)
	testenv.Must(t, os.MkdirAll(filepath.Dir(path), 0o755))
	testenv.Must(t, os.RemoveAll(path))
	testenv.Must(t, os.Mkdir(path, 0o700))
	testenv.Must(t, os.WriteFile(filepath.Join(path, "obstruction"), []byte("test"), 0o600))

	m.quitWithSessions(true)
	m.drainEffects(t)
	row, err := st.Get(sess.ID)
	testenv.Must(t, err)
	if m.effects.Quitting || m.services.tmux.Exists(sess.ID) || row.Status != status.Starting || len(m.effects.shutdownRetry) != 1 {
		t.Fatalf("expected a stopped pane with unfinished cleanup: status=%q retry=%v error=%q", row.Status, m.effects.shutdownRetry, m.errBar.text)
	}
	testenv.Must(t, os.RemoveAll(path))
	testenv.Must(t, os.WriteFile(path, []byte("stale"), 0o600))

	m.quitWithSessions(true)
	m.drainEffects(t)
	row, err = st.Get(sess.ID)
	testenv.Must(t, err)
	_, statErr := os.Stat(path)
	if !m.effects.Quitting || row.Status != status.Dead || !row.Archived || !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("shutdown retry left unfinished cleanup: row=%+v status file=%v error=%q", row, statErr, m.errBar.text)
	}
}

func TestQuitShutdownRefusesUnmatchedSessionsBeforeKilling(t *testing.T) {
	t.Parallel()
	m := buildModel(t)
	dir := t.TempDir()
	createSession(t, m, "owned", dir, "")
	owned := m.sessionRows()[0].ID
	foreign := newID()
	testenv.Must(t, m.services.tmux.Create(foreign, dir, "", nil, 80, 24))

	m.quitWithSessions(true)
	m.drainEffects(t)
	if m.effects.Quitting || !strings.Contains(m.errBar.text, "outside this profile: "+foreign) ||
		!m.services.tmux.Exists(owned) || !m.services.tmux.Exists(foreign) {
		t.Fatalf("unmatched session did not block shutdown before any kills: %q", m.errBar.text)
	}
}

func TestQuitShutdownVerifiesTheFinalInventory(t *testing.T) {
	t.Parallel()
	m := buildModel(t)
	dir := t.TempDir()
	createSession(t, m, "first", dir, "")
	waitForPreview(t, m)
	late := newID()
	var launchErr error
	m.services.setSnapshot = func(id, pane string) error {
		// An older manager or someone using tmux directly can bypass
		// the workspace lock.
		launchErr = m.services.tmux.Create(late, dir, "", nil, 80, 24)
		return m.services.store.SetSnapshot(id, pane)
	}
	m.quitWithSessions(true)
	m.drainEffects(t)
	testenv.Must(t, launchErr)
	if m.effects.Quitting || !strings.Contains(m.errBar.text, "still running after shutdown") || !m.services.tmux.Exists(late) {
		t.Fatalf("new session was not detected: %q", m.errBar.text)
	}
}
