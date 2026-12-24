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
	testenv.Must(t, SnapshotRelaunch(h.store, h.caller, tool, ""))
	got, err := h.store.Get(h.caller.ID)
	testenv.Must(t, err)
	if got.RelaunchSnapshot != nil {
		t.Fatalf("unavailable store left snapshot %v", got.RelaunchSnapshot)
	}

	testenv.Must(t, h.store.SetRelaunchSnapshot(h.caller.ID, map[string]int64{"keep": 2}))
	testenv.Must(t, SnapshotRelaunch(h.store, h.caller, tool, "known-id"))
	got, err = h.store.Get(h.caller.ID)
	testenv.Must(t, err)
	if got.RelaunchSnapshot["keep"] != 2 {
		t.Fatalf("known-id relaunch changed snapshot to %v", got.RelaunchSnapshot)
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

func TestRelaunchInPaneChecksRelativePathFromTheLiveDirectory(t *testing.T) {
	testenv.SkipPOSIXShell(t)
	h := newSessionHarness(t)
	original := h.caller.Cwd
	live := t.TempDir()
	for dir, version := range map[string]string{original: "1.0.0", live: "2.0.0"} {
		bin := filepath.Join(dir, "bin")
		testenv.Must(t, os.Mkdir(bin, 0o755))
		script := "#!/bin/sh\nif [ \"$1\" = --version ]; then printf '%s\\n' '" + version +
			"'; else printf '%s\\n' 'agent " + version + "'; fi\n"
		testenv.Must(t, os.WriteFile(filepath.Join(bin, "envshow"), []byte(script), 0o755))
	}
	h.sessions.loadConfig = testConfigLoader(t, sessionConfig+`
[tools.moving]
command = "envshow"
mcp = "none"
`)
	_, err := h.store.SetEnvVars("moving", map[string]string{"PATH": "bin"})
	testenv.Must(t, err)
	created, err := h.sessions.Create(h.caller.ID, CreateSessionOptions{
		Tool: "moving", Name: "moving", Directory: original, Environment: envName("moving"),
	})
	testenv.Must(t, err)
	waitForSessionOutput(t, h.sessions, h.caller.ID, created.ID, "agent 1.0.0")
	waitForAgentGone(t, h.driver, created.ID)
	testenv.Must(t, h.driver.SendKeys(created.ID, "cd "+tmux.ShellQuote(live), "Enter"))
	want, err := filepath.EvalSymlinks(live)
	testenv.Must(t, err)
	if !testenv.WaitFor(3*time.Second, func() bool {
		path, err := h.driver.PaneCurrentPath(created.ID)
		return err == nil && path == want
	}) {
		t.Fatal("pane did not change directories")
	}
	tool := config.Tool{Command: "envshow", MCP: "none", MinimumVersion: "2.0.0"}
	_, _, err = RelaunchInPane(h.driver, h.store, hooks.NewManager(t.TempDir()), nil, created.ID, tool, "", resumeOverride{})
	testenv.Must(t, err)
	waitForSessionOutput(t, h.sessions, h.caller.ID, created.ID, "agent 2.0.0")
}
