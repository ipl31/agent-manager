package execution

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/YoanWai/agent-manager/internal/status"
	"github.com/YoanWai/agent-manager/internal/store"
	"github.com/YoanWai/agent-manager/internal/testenv"
	"github.com/YoanWai/agent-manager/internal/tmux"
)

func TestAckedWaitingHoldsIdleUntilTheScreenChanges(t *testing.T) {
	m := buildModel(t)
	sess := store.Session{ID: "ackwait01", Tool: "claude-hooked"}
	pane := "Run the tests?\nEnter to confirm\n❯ \n"
	writeHookStatus(t, m, sess.ID, status.Finished)

	if got := observeWaitingScreen(t, m, &sess, pane); got != status.Waiting {
		t.Fatalf("the prompt should derive waiting, got %q", got)
	}
	sess.Status, sess.Acked = status.Idle, true
	for range 2 {
		if got := deriveStatus(t, m, sess, pane, true); got != status.Idle {
			t.Fatalf("an acked waiting screen should hold idle, got %q", got)
		}
	}
	next := "Run the tests?\nyes\nDelete the cache?\nEnter to confirm\n❯ \n"
	if got := deriveStatus(t, m, sess, next, true); got != status.Waiting {
		t.Fatalf("a new prompt should derive waiting again, got %q", got)
	}
}

func TestAckedWaitingIgnoresBlankRowsFromPaneResize(t *testing.T) {
	m := buildModel(t)
	sess := store.Session{ID: "resizewait", Tool: "claude-hooked"}
	writeHookStatus(t, m, sess.ID, status.Finished)
	pane := "Run the tests?\nEnter to confirm"
	if got := observeWaitingScreen(t, m, &sess, pane+"\n\n"); got != status.Waiting {
		t.Fatalf("the prompt should derive waiting, got %q", got)
	}
	sess.Status, sess.Acked = status.Idle, true
	if got := deriveStatus(t, m, sess, "\n"+pane+"\n\n\n", true); got != status.Idle {
		t.Fatalf("blank rows after a resize should keep the acknowledged question idle, got %q", got)
	}
}

func TestAckOfAFinishedTurnDoesNotHoldALaterPrompt(t *testing.T) {
	m := buildModel(t)
	sess := store.Session{ID: "ackwait02", Tool: "claude-hooked", Status: status.Idle, Acked: true}
	writeHookStatus(t, m, sess.ID, status.Finished)
	if got := deriveStatus(t, m, sess, "Run the tests?\nEnter to confirm\n❯ \n", true); got != status.Waiting {
		t.Fatalf("a prompt no ack saw should derive waiting, got %q", got)
	}
}

func TestAckedWaitingHoldsIdleThroughStatusLineTicks(t *testing.T) {
	m := buildModel(t)
	sess := store.Session{ID: "ackwait03", Tool: "claude-hooked"}
	writeHookStatus(t, m, sess.ID, status.Finished)
	frame := func(clock string) string {
		return "Run the tests?\nEnter to confirm\n❯ \n  " + clock + " · 5h 20% · ctx 41k\n"
	}
	dialog := func(question string) string {
		return "❯ ship it\n● Bash(make release)\n Bash command\n " + question + "\n ❯ 1. Yes\n Enter to confirm"
	}

	if got := observeWaitingScreen(t, m, &sess, frame("12:01")); got != status.Waiting {
		t.Fatalf("the prompt should derive waiting, got %q", got)
	}
	sess.Status, sess.Acked = status.Idle, true
	if got := deriveStatus(t, m, sess, frame("12:02"), true); got != status.Idle {
		t.Fatalf("a status line tick should keep the acked session idle, got %q", got)
	}

	sess.Acked = false
	if got := observeWaitingScreen(t, m, &sess, dialog("Do you want to proceed?")); got != status.Waiting {
		t.Fatalf("a permission dialog should derive waiting, got %q", got)
	}
	sess.Acked = true
	if got := deriveStatus(t, m, sess, dialog("Do you want to proceed?"), true); got != status.Idle {
		t.Fatalf("an acked dialog should hold idle, got %q", got)
	}
	if got := deriveStatus(t, m, sess, dialog("Do you want to delete dist?"), true); got != status.Waiting {
		t.Fatalf("a new dialog below the input box should derive waiting again, got %q", got)
	}
}

func TestManualFinishedSurvivesRepeatedIdlePolls(t *testing.T) {
	m := buildModel(t)
	createSessionOn(t, m, "flagged", "ready-tool", t.TempDir())
	sess := m.sessionRows()[0]
	settledPane(t, m, sess.ID, "❯")
	m.applyCmd(t, nil)
	if err := m.store.UpdateStatus(sess.ID, status.Idle); err != nil {
		t.Fatal(err)
	}
	if err := m.store.ToggleFinished(sess.ID, status.Idle, ""); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		m.applyCmd(t, nil)
		got := m.sessionRows()[0]
		if got.Status != status.Finished || !got.ManualFinished {
			t.Fatalf("idle poll lost the manual flag: status %q, manual %v", got.Status, got.ManualFinished)
		}
	}
	if err := m.store.ToggleFinished(sess.ID, status.Finished, ""); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		m.applyCmd(t, nil)
		got := m.sessionRows()[0]
		if got.Status != status.Idle || got.ManualFinished || !got.Acked {
			t.Fatalf("idle poll lost acknowledgement: status %q, manual %v, acked %v", got.Status, got.ManualFinished, got.Acked)
		}
	}
}

func observeWaitingScreen(t *testing.T, m *harness, sess *store.Session, pane string) string {
	t.Helper()
	state, fingerprint, err := m.poller.derivePaneStatus(*sess, pane, true, map[string]uint64{})
	if err != nil {
		t.Fatal(err)
	}
	sess.WaitingFingerprint = fingerprint
	return state
}

func TestManualFinishedOnDismissedQuestionSurvivesRunnerRestart(t *testing.T) {
	m := buildModel(t)
	createSessionOn(t, m, "waiting", "claude-hooked", t.TempDir())
	id := m.sessionRows()[0].ID
	writeHookStatus(t, m, id, status.Finished)
	waitForPane(t, m, id, "Enter to confirm")
	m.applyCmd(t, nil)
	if got := m.sessionRows()[0]; got.Status != status.Waiting || got.WaitingFingerprint == "" {
		t.Fatalf("waiting observation = %q with fingerprint %q", got.Status, got.WaitingFingerprint)
	}
	for _, previous := range []string{status.Waiting, status.Idle} {
		if err := m.store.ToggleFinished(id, previous, m.sessionRows()[0].WaitingFingerprint); err != nil {
			t.Fatal(err)
		}
	}

	reopened, err := store.Open(m.dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reopened.Close() })
	m.poller = New(Dependencies{Store: reopened, TMux: m.tmux, Engine: m.poller.engine, Hooks: m.hooks, Git: m.gitDrv}, OptionsFromConfig(m.cfg))
	m.applyCmd(t, nil)
	if got := m.sessionRows()[0]; got.Status != status.Finished || !got.ManualFinished || !got.Acked {
		t.Fatalf("same question after restart: status %q, manual %v, acked %v", got.Status, got.ManualFinished, got.Acked)
	}

	waitForPane(t, m, id, "A different question")
	m.applyCmd(t, nil)
	if got := m.sessionRows()[0]; got.Status != status.Waiting || got.ManualFinished || got.Acked {
		t.Fatalf("changed question after restart: status %q, manual %v, acked %v", got.Status, got.ManualFinished, got.Acked)
	}
}

func TestUnreadableLivePaneKeepsManualFinished(t *testing.T) {
	testenv.SkipPOSIXShell(t)
	m := buildModel(t)
	createSessionOn(t, m, "shell", "terminal", t.TempDir())
	id := m.sessionRows()[0].ID
	if err := m.store.UpdateStatus(id, status.Idle); err != nil {
		t.Fatal(err)
	}
	if err := m.store.ToggleFinished(id, status.Idle, ""); err != nil {
		t.Fatal(err)
	}
	binary, err := exec.LookPath(tmux.Binary)
	if err != nil {
		t.Fatal(err)
	}
	shim := t.TempDir()
	t.Setenv("AM496_REAL_TMUX", binary)
	if err := os.WriteFile(filepath.Join(shim, tmux.Binary), []byte(`#!/bin/sh
for arg do
    if [ "$arg" = capture-pane ]; then exit 1; fi
done
exec "$AM496_REAL_TMUX" "$@"
`), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", strings.Join([]string{shim, os.Getenv("PATH")}, string(os.PathListSeparator)))
	broken, err := tmux.NewWithSocket(m.tmux.SocketName())
	if err != nil {
		t.Fatal(err)
	}
	if panes, err := broken.Panes(); err != nil || panes[id].PID == 0 {
		t.Fatalf("expected a live pane before failing capture, panes = %v, err = %v", panes, err)
	}
	if _, err := broken.CapturePane(id); err == nil {
		t.Fatal("the capture shim did not intercept capture-pane")
	}

	m.poller.tmux = broken
	m.applyCmd(t, nil)
	if got := m.sessionRows()[0]; got.Status != status.Finished || !got.ManualFinished {
		t.Fatalf("unreadable live pane: status %q, manual %v", got.Status, got.ManualFinished)
	}
	m.poller.tmux = m.tmux
	m.applyCmd(t, nil)
	if got := m.sessionRows()[0]; got.Status != status.Finished || !got.ManualFinished {
		t.Fatalf("recovered capture: status %q, manual %v", got.Status, got.ManualFinished)
	}
	if err := m.tmux.Kill(id); err != nil {
		t.Fatal(err)
	}
	m.applyCmd(t, nil)
	if got := m.sessionRows()[0]; got.Status != status.Dead || got.ManualFinished {
		t.Fatalf("missing pane: status %q, manual %v", got.Status, got.ManualFinished)
	}
}
