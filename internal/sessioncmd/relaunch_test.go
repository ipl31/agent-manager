package sessioncmd

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"testing"
	"time"

	"github.com/YoanWai/agent-manager/internal/config"
	"github.com/YoanWai/agent-manager/internal/hooks"
	"github.com/YoanWai/agent-manager/internal/launch"
	"github.com/YoanWai/agent-manager/internal/status"
	"github.com/YoanWai/agent-manager/internal/store"
	"github.com/YoanWai/agent-manager/internal/testenv"
	"github.com/YoanWai/agent-manager/internal/tmux"
	"github.com/charmbracelet/x/ansi"
	"github.com/google/uuid"
)

func TestRelaunchInPaneRevivesClaudeBeforeAndAfterATurn(t *testing.T) {
	for _, scenario := range []string{"unused ID", "saved turn", "saved in pane environment", "inconclusive lookup"} {
		t.Run(scenario, func(t *testing.T) {
			configDir := t.TempDir()
			environment := "claude-test"
			if scenario == "saved in pane environment" {
				t.Setenv("CLAUDE_CONFIG_DIR", configDir)
				environment = ""
			}
			h := newSessionHarness(t)
			_, err := h.store.SetEnvVars("claude-test", map[string]string{"CLAUDE_CONFIG_DIR": configDir})
			testenv.Must(t, err)
			runtime := harnessRuntime(t, h)
			lifecycle, sess := spawnClaudeForRevive(t, h, runtime, environment)
			waitForAgentGone(t, h.driver, sess.ID)
			tool := runtime.Config.Tools["claude"]
			tool.Command = "printf 'CLAUDE-RELAUNCH %s %s\\n'"
			want := "CLAUDE-RELAUNCH --session-id " + sess.AgentSessionID
			switch scenario {
			case "saved turn", "saved in pane environment":
				writeClaudeReviveTranscript(t, sess, sess.AgentSessionID, configDir)
				want = "CLAUDE-RELAUNCH --resume " + sess.AgentSessionID
			case "inconclusive lookup":
				testenv.Must(t, os.WriteFile(filepath.Join(configDir, "projects"), nil, 0o600))
				want = "CLAUDE-RELAUNCH --resume " + sess.AgentSessionID
			}
			runtime.Config.Tools["claude"] = tool
			result, err := lifecycle.Revive(sess, claudeTestPane)
			testenv.Must(t, err)
			stored, err := h.store.Get(sess.ID)
			testenv.Must(t, err)
			if !result.ReusedPane || stored.Status != status.Starting || stored.AgentSessionID != sess.AgentSessionID || stored.AgentLaunchedAt.IsZero() {
				t.Fatalf("revived row = %+v, reused pane = %v", stored, result.ReusedPane)
			}
			waitForPaneText(t, h.driver, sess.ID, want)
		})
	}
}

func TestClaudeReviveReportsAFailedNativeResume(t *testing.T) {
	for _, paneState := range []string{"dead", "shell-backed"} {
		t.Run(paneState, func(t *testing.T) {
			configDir := t.TempDir()
			projects := filepath.Join(configDir, "projects")
			if goruntime.GOOS == "windows" {
				testenv.Must(t, os.WriteFile(projects, nil, 0o600))
			} else {
				sibling := filepath.Join(projects, "unreadable-sibling")
				testenv.Must(t, os.MkdirAll(sibling, 0o755))
				testenv.Must(t, os.Chmod(sibling, 0))
				t.Cleanup(func() { testenv.Must(t, os.Chmod(sibling, 0o755)) })
				if _, err := os.Stat(filepath.Join(sibling, "missing.jsonl")); !errors.Is(err, os.ErrPermission) {
					t.Skipf("cannot make sibling inaccessible: %v", err)
				}
			}
			h := newSessionHarness(t)
			_, err := h.store.SetEnvVars("claude-test", map[string]string{"CLAUDE_CONFIG_DIR": configDir})
			testenv.Must(t, err)
			rt := harnessRuntime(t, h)
			lifecycle, sess := spawnClaudeForRevive(t, h, rt, "claude-test")
			waitForAgentGone(t, h.driver, sess.ID)
			if paneState == "dead" {
				sess, err = lifecycle.Kill(sess)
				testenv.Must(t, err)
			}
			tool := rt.Config.Tools["claude"]
			// printf prints the arguments before the invalid conversion makes it exit nonzero.
			tool.Command = "printf 'CLAUDE-RELAUNCH %s %s\\n%'"
			rt.Config.Tools["claude"] = tool
			_, err = lifecycle.Revive(sess, claudeTestPane)
			if !errors.Is(err, launch.ErrClaudeReviveExit) {
				t.Fatalf("revive error = %v, want Claude exit failure", err)
			}
			pane := waitForPaneText(t, h.driver, sess.ID, "CLAUDE-RELAUNCH --resume "+sess.AgentSessionID)
			if !strings.Contains(pane, "cannot check conversation "+sess.AgentSessionID) {
				t.Fatalf("fallback diagnostic missing:\n%s", pane)
			}
			waitForAgentGone(t, h.driver, sess.ID)
			stored, err := h.store.Get(sess.ID)
			testenv.Must(t, err)
			if stored.Status != status.Errored || stored.AgentSessionID != sess.AgentSessionID {
				t.Fatalf("settled row = %+v, want errored with the original ID", stored)
			}
		})
	}
}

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
	relaunched, _, err := RelaunchInPane(h.driver, h.store, hooks.NewManager(t.TempDir()), nil, created.ID, tool, "")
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
