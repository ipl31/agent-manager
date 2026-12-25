package sessioncmd

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/YoanWai/agent-manager/internal/config"
	"github.com/YoanWai/agent-manager/internal/hooks"
	"github.com/YoanWai/agent-manager/internal/store"
	"github.com/YoanWai/agent-manager/internal/testenv"
	"github.com/YoanWai/agent-manager/internal/tmux"
	"github.com/charmbracelet/x/ansi"
	"github.com/google/uuid"
)

func TestSnapshotRelaunchClearsUnavailableAndSkipsKnownIDs(t *testing.T) {
	h := newSessionHarness(t)
	tool := config.Tool{SessionStore: "codex"}
	testenv.Must(t, h.store.SetRelaunchSnapshot(h.caller.ID, map[string]int64{"stale": 1}))
	t.Setenv("CODEX_HOME", t.TempDir())
	_, err := snapshotRelaunch(h.store, h.caller, "", captureContext(h.caller, tool, nil), time.Time{})
	testenv.Must(t, err)
	got, err := h.store.Get(h.caller.ID)
	testenv.Must(t, err)
	if got.RelaunchSnapshot != nil {
		t.Fatalf("unavailable store left snapshot %v", got.RelaunchSnapshot)
	}

	testenv.Must(t, h.store.SetRelaunchSnapshot(h.caller.ID, map[string]int64{"keep": 2}))
	_, err = snapshotRelaunch(h.store, h.caller, "known-id", captureContext(h.caller, tool, nil), time.Time{})
	testenv.Must(t, err)
	got, err = h.store.Get(h.caller.ID)
	testenv.Must(t, err)
	if got.RelaunchSnapshot["keep"] != 2 {
		t.Fatalf("known-id relaunch changed snapshot to %v", got.RelaunchSnapshot)
	}
}

func TestReviveSnapshotsTheProfileStore(t *testing.T) {
	h := newSessionHarness(t)
	cwd, manager, profile := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("CODEX_HOME", manager)
	_, err := h.store.SetEnvVars("work", map[string]string{"CODEX_HOME": profile})
	testenv.Must(t, err)
	for id, home := range map[string]string{"manager-id": manager, "profile-id": profile} {
		dir := filepath.Join(home, "sessions")
		testenv.Must(t, os.MkdirAll(dir, 0o755))
		line := fmt.Sprintf(`{"type":"session_meta","payload":{"session_id":%q,"cwd":%q}}`+"\n", id, filepath.ToSlash(cwd))
		testenv.Must(t, os.WriteFile(filepath.Join(dir, "rollout-"+id+".jsonl"), []byte(line), 0o600))
	}
	sess := store.Session{ID: "profiled", Name: "profiled", Tool: "saver", Cwd: cwd, Environment: "work"}
	testenv.Must(t, h.store.CreateSession(sess))
	lifecycle, err := NewLifecycle(harnessRuntime(t, h))
	testenv.Must(t, err)
	_, err = lifecycle.Revive(sess, PaneSize{Width: 80, Height: 24})
	testenv.Must(t, err)
	got, err := h.store.Get(sess.ID)
	testenv.Must(t, err)
	if got.CaptureContext == nil || got.CaptureContext.Path != filepath.Join(profile, "sessions") ||
		got.CaptureContext.LaunchStamp != store.LaunchStamp(got.AgentLaunchedAt) {
		t.Fatalf("persisted launch context = %+v, want the profile store and current launch stamp", got.CaptureContext)
	}
	if len(got.RelaunchSnapshot) != 1 || got.RelaunchSnapshot["profile-id"] == 0 {
		t.Fatalf("relaunch snapshot = %v, want profile-id only", got.RelaunchSnapshot)
	}
}

func TestRelaunchInPaneCapturesTheStoreAfterDroppingAnOldProfileKey(t *testing.T) {
	testenv.SkipPOSIXShell(t)
	h := newSessionHarness(t)
	bin, data := t.TempDir(), t.TempDir()
	managerDB, oldDB := filepath.Join(t.TempDir(), "manager.db"), filepath.Join(t.TempDir(), "old.db")
	t.Setenv("OPENCODE_DB", managerDB)
	script := `#!/bin/sh
case "$1" in
	debug) printf '%s\n' "${OPENCODE_DB:-$XDG_DATA_HOME/default.db}" ;;
	session) printf '[]\n' ;;
esac
`
	testenv.Must(t, os.WriteFile(filepath.Join(bin, "opencode"), []byte(script), 0o700))
	sess := store.Session{ID: "profiled", Name: "profiled", Tool: "echoer", Cwd: h.caller.Cwd, Environment: "work"}
	testenv.Must(t, h.store.CreateSession(sess))
	_, err := h.store.SetEnvVars("work", map[string]string{
		"PATH": bin + string(os.PathListSeparator) + os.Getenv("PATH"), "XDG_DATA_HOME": data,
	})
	testenv.Must(t, err)
	testenv.Must(t, h.driver.Create(sess.ID, sess.Cwd, "", map[string]string{"OPENCODE_DB": oldDB}, 80, 24))
	t.Cleanup(func() { _ = h.driver.Kill(sess.ID) })
	// Wait for the launch script to finish and leave the shell it exported into.
	testenv.Must(t, h.driver.SendKeys(sess.ID, "echo pane-ready", "Enter"))
	waitForPaneText(t, h.driver, sess.ID, "pane-ready")
	runtime := harnessRuntime(t, h)
	tool := runtime.Config.Tools[sess.Tool]
	tool.SessionStore = "opencode"
	_, _, err = RelaunchInPane(h.driver, h.store, runtime.Hooks, runtime.Events, sess.ID, tool, "", resumeOverride{})
	testenv.Must(t, err)
	got, err := h.store.Get(sess.ID)
	testenv.Must(t, err)
	if got.CaptureContext == nil || got.CaptureContext.Path != filepath.Join(data, "default.db") {
		t.Fatalf("relaunch context = %+v, want the pane's default store", got.CaptureContext)
	}
}

func TestInjectPickerKeysStopsOnInvalidInputAndPaneDisappearance(t *testing.T) {
	h := newSessionHarness(t)
	InjectPickerKeys(h.driver, h.caller.ID, config.Tool{InputPrefix: "[", ResumePickerKeys: "DO-NOT-SEND"})
	time.Sleep(100 * time.Millisecond)
	pane, err := h.driver.CapturePane(h.caller.ID)
	testenv.Must(t, err)
	if strings.Contains(pane, "DO-NOT-SEND") {
		t.Fatal("invalid composer pattern still injected keys")
	}

	goneID := "gonepane"
	testenv.Must(t, h.driver.Create(goneID, filepath.Dir(h.caller.Cwd), "cat", nil, 80, 24))
	InjectPickerKeys(h.driver, goneID, config.Tool{InputPrefix: "NEVER-APPEARS", ResumePickerKeys: "/sessions"})
	time.Sleep(50 * time.Millisecond)
	testenv.Must(t, h.driver.Kill(goneID))
	if !testenv.WaitFor(5*time.Second, func() bool { return !h.driver.Exists(goneID) }) {
		t.Fatal("picker injection kept a disappeared pane alive")
	}
}

func startPickerPane(t *testing.T, h *sessionHarness, script string) string {
	t.Helper()
	testenv.SkipPOSIXShell(t)
	path := filepath.Join(t.TempDir(), "tui.sh")
	testenv.Must(t, os.WriteFile(path, []byte(script), 0o755))
	id := uuid.NewString()[:8]
	testenv.Must(t, h.driver.Create(id, h.caller.Cwd, "bash "+path, nil, 80, 24))
	t.Cleanup(func() { _ = h.driver.Kill(id) })
	return id
}

func waitForPaneText(t *testing.T, driver *tmux.Driver, id, text string) string {
	t.Helper()
	var pane string
	if !testenv.WaitFor(5*time.Second, func() bool {
		captured, err := driver.CapturePane(id)
		testenv.Must(t, err)
		pane = ansi.Strip(captured)
		return strings.Contains(pane, text)
	}) {
		t.Fatalf("pane never showed %q:\n%s", text, pane)
	}
	return pane
}

func TestInjectPickerKeysWaitsForTheCaretAndStopsOnceThePickerOpens(t *testing.T) {
	h := newSessionHarness(t)
	id := startPickerPane(t, h, `printf '>\n----\n'
IFS= read -r -t 2 early && printf 'EARLY %s\n' "$early"
printf '> '
IFS= read -r keys
printf '\npicker for %s\n' "$keys"
IFS= read -r -t 2 picked && printf 'PICKED TOP ROW\n'
printf 'picker still open\n'
sleep 30
`)
	InjectPickerKeys(h.driver, id, config.Tool{ActivityCutoff: "(?m)^[>!]", ResumePickerKeys: "/resume"})
	pane := waitForPaneText(t, h.driver, id, "picker still open")
	if strings.Contains(pane, "EARLY") {
		t.Fatalf("keys went to a stale composer:\n%s", pane)
	}
	if !strings.Contains(pane, "picker for /resume") {
		t.Fatalf("keys never reached the live composer:\n%s", pane)
	}
	if strings.Contains(pane, "PICKED TOP ROW") {
		t.Fatalf("an extra Enter picked the picker's top row:\n%s", pane)
	}
}

func TestInjectPickerKeysWaitsOutAPickerSlowToDraw(t *testing.T) {
	h := newSessionHarness(t)
	id := startPickerPane(t, h, `printf '> '
IFS= read -r keys
printf '> %s' "$keys"
sleep 0.8
printf '\npicker for %s\n' "$keys"
IFS= read -r -t 3 picked && printf 'PICKED TOP ROW\n'
printf 'picker still open\n'
sleep 30
`)
	InjectPickerKeys(h.driver, id, config.Tool{ActivityCutoff: "(?m)^[>!]", ResumePickerKeys: "/resume"})
	if pane := waitForPaneText(t, h.driver, id, "picker still open"); strings.Contains(pane, "PICKED TOP ROW") {
		t.Fatalf("an extra Enter picked the top row of a picker that drew late:\n%s", pane)
	}
}

func TestInjectPickerKeysConfirmsACompletionTheComposerKept(t *testing.T) {
	h := newSessionHarness(t)
	id := startPickerPane(t, h, `printf '> '
IFS= read -r keys
printf '> %s' "$keys"
IFS= read -r -t 3 again && printf '\nOPENED %s\n' "$keys"
sleep 30
`)
	InjectPickerKeys(h.driver, id, config.Tool{InputPrefix: "^>", ResumePickerKeys: "/sessions"})
	waitForPaneText(t, h.driver, id, "OPENED /sessions")
}

// waitForAgentGone waits for the pane to hold nothing but its shell, and
// for that to still be true on a second reading: the launch script's own
// exit leaves a process visible for a moment after the agent is done.
func waitForAgentGone(t *testing.T, driver *tmux.Driver, sessID string) {
	t.Helper()
	quiet := 0
	if !testenv.WaitFor(10*time.Second, func() bool {
		running, err := AgentRunning(driver, sessID)
		if err == nil && !running {
			quiet++
		} else {
			quiet = 0
		}
		return quiet == 2
	}) {
		t.Fatalf("session %s never came back to its shell", sessID)
	}
}

// The caller's copy of the row can predate a switch the agent reported
// before it quit, so the relaunch reads the row itself.
func TestRelaunchInPaneResumesTheStoredConversationUnderItsStampedLaunch(t *testing.T) {
	testenv.SkipPOSIXShell(t)
	h := newSessionHarness(t)
	created, err := h.sessions.Create(h.caller.ID, CreateSessionOptions{Name: "switcher", Tool: "reporter"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	waitForSessionOutput(t, h.sessions, h.caller.ID, created.ID, "launched launch=0")
	waitForAgentGone(t, h.driver, created.ID)
	if result, err := h.store.ReportAgentSessionID(created.ID, "reporter", "conv-switched", 0); err != nil || result != store.ReportAdopted {
		t.Fatalf("report: %v %v", result, err)
	}
	tool := testConfigTool(t, "reporter")
	relaunched, _, err := RelaunchInPane(h.driver, h.store, hooks.NewManager(t.TempDir()), nil, created.ID, tool, "", resumeOverride{})
	if err != nil {
		t.Fatalf("RelaunchInPane: %v", err)
	}
	stored, err := h.store.Get(created.ID)
	testenv.Must(t, err)
	if relaunched.AgentSessionID != "conv-switched" || !relaunched.AgentLaunchedAt.Equal(stored.AgentLaunchedAt) || stored.AgentLaunchedAt.IsZero() {
		t.Fatalf("relaunched %+v, stored %+v", relaunched, stored)
	}
	waitForSessionOutput(t, h.sessions, h.caller.ID, created.ID, fmt.Sprintf("resumed conv-switched launch=%d", store.LaunchStamp(stored.AgentLaunchedAt)))
}

func testConfigTool(t *testing.T, name string) config.Tool {
	t.Helper()
	cfg, err := testConfigLoader(t, sessionConfig)()
	testenv.Must(t, err)
	return cfg.Tools[name]
}
