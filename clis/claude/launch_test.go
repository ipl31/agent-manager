package claude

import (
	"encoding/json"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/YoanWai/agent-manager/internal/clitest"
	"github.com/YoanWai/agent-manager/internal/hooks"
	"github.com/YoanWai/agent-manager/internal/sessionreport"
	"github.com/YoanWai/agent-manager/internal/status"
	"github.com/YoanWai/agent-manager/internal/testenv"
	"github.com/YoanWai/agent-manager/internal/tmux"
)

const spacedExe = `C:\Program Files\Agent Manager\agent-manager.exe`

func assertStatusHook(t *testing.T, hook hookCommand, action, scriptFragment string) {
	t.Helper()
	if hook.Type != "command" {
		t.Fatalf("hook type = %q, want command", hook.Type)
	}
	if runtime.GOOS == "windows" {
		if hook.Command != spacedExe || !slices.Equal(hook.Args, []string{"hook-status", action}) {
			t.Fatalf("hook = %+v, want direct exec of %q with hook-status %s", hook, spacedExe, action)
		}
	} else if len(hook.Args) != 0 || !strings.Contains(hook.Command, scriptFragment) {
		t.Fatalf("hook = %+v, want shell command containing %q", hook, scriptFragment)
	}
}

func fireStatusHook(t *testing.T, hook hookCommand, path, input string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		if len(hook.Args) != 2 || hook.Args[0] != "hook-status" {
			t.Fatalf("unexpected exec hook: %+v", hook)
		}
		t.Setenv(hooks.EnvStatusFile, path)
		if err := HookStatus(hook.Args[1:], strings.NewReader(input)); err != nil {
			t.Fatalf("run exec hook: %v", err)
		}
		return
	}
	cmd := exec.Command("sh", "-c", hook.Command)
	cmd.Env = append(os.Environ(), hooks.EnvStatusFile+"="+path)
	cmd.Stdin = strings.NewReader(input)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("run shell hook: %v: %s", err, out)
	}
}

func launchOf(manager *hooks.Manager, id, launch string) sessionreport.Target {
	return sessionreport.Target{
		HooksDir: manager.Dir(), SettingsFile: manager.SettingsFile(id), StatusFile: manager.StatusFile(id),
		SessionID: id, Launch: launch, Exe: spacedExe,
	}
}

func decodeWrittenSettings(t *testing.T, target sessionreport.Target, trackCommand string, parsed any) {
	t.Helper()
	if err := writeSettings(target, trackCommand); err != nil {
		t.Fatalf("writeSettings: %v", err)
	}
	raw, err := os.ReadFile(target.SettingsFile)
	if err != nil {
		t.Fatalf("read settings: %v", err)
	}
	if err := json.Unmarshal(raw, parsed); err != nil {
		t.Fatalf("settings is not valid JSON: %v", err)
	}
}

func TestWriteSettingsWritesValidHookJSON(t *testing.T) {
	var parsed settingsFile
	decodeWrittenSettings(t, launchOf(hooks.NewManager(t.TempDir()), "abcd1234", "0"), "", &parsed)
	events := map[string]struct{ action, script string }{
		"UserPromptSubmit":  {hooks.Submitted, "printf " + hooks.Submitted},
		"PreToolUse":        {hookTool, "printf " + status.Working},
		"PostToolUse":       {hookTool, "printf " + status.Working},
		"PermissionRequest": {hookPermission, "printf '" + status.Waiting},
		"Notification":      {hookNotice, "printf " + status.Waiting},
		"Stop":              {status.Finished, "printf " + status.Finished},
		"StopFailure":       {status.Errored, "printf " + status.Errored},
		"SessionStart":      {status.Idle, "printf " + status.Idle},
		"SessionEnd":        {hookEnd, "rm -f"},
	}
	if len(parsed.Hooks) != len(events) {
		t.Fatalf("hooks has %d events, want %d: %v", len(parsed.Hooks), len(events), parsed.Hooks)
	}
	for event, want := range events {
		matchers := parsed.Hooks[event]
		if len(matchers) != 1 || len(matchers[0].Hooks) != 1 {
			t.Fatalf("event %s has unexpected hooks: %+v", event, matchers)
		}
		hook := matchers[0].Hooks[0]
		assertStatusHook(t, hook, want.action, want.script)
		if runtime.GOOS != "windows" && !strings.Contains(hook.Command, `"$`+hooks.EnvStatusFile+`"`) {
			t.Fatalf("event %s command does not reference the status file: %q", event, hook.Command)
		}
	}
	for _, event := range []string{"PreToolUse", "PostToolUse"} {
		if got := parsed.Hooks[event][0].Matcher; got != "*" {
			t.Fatalf("%s matcher = %q, want *", event, got)
		}
	}
	notification := parsed.Hooks["Notification"][0]
	if notification.Matcher != blockingNotifications {
		t.Fatalf("Notification matcher = %q, want %q", notification.Matcher, blockingNotifications)
	}
	// the idle reminder, auth success and background agents finishing all
	// arrive as Notification too, and the matcher is what keeps them out
	for _, unwanted := range []string{"idle_prompt", "auth_success", "agent_completed"} {
		if strings.Contains(notification.Matcher, unwanted) {
			t.Fatalf("Notification matcher %q subscribes to %s", notification.Matcher, unwanted)
		}
	}
	if got := parsed.Hooks["SessionStart"][0].Matcher; got != "startup|resume|clear" {
		t.Fatalf("SessionStart matcher = %q, want startup|resume|clear", got)
	}
	stopFailure := parsed.Hooks["StopFailure"][0]
	if stopFailure.Matcher != "" {
		t.Fatalf("StopFailure matcher = %q, want every error type", stopFailure.Matcher)
	}
}

// /background reruns a conversation under Claude Code's daemon, whose environment is another session's.
func TestWriteSettingsCarriesTheSessionIdentity(t *testing.T) {
	manager := hooks.NewManager(t.TempDir())
	for _, id := range []string{"aaaa1111", "bbbb2222"} {
		var parsed struct {
			Env map[string]string `json:"env"`
		}
		decodeWrittenSettings(t, launchOf(manager, id, "1700000000000000000"), "", &parsed)
		want := map[string]string{hooks.EnvSessionID: id, hooks.EnvLaunch: "1700000000000000000", hooks.EnvStatusFile: manager.StatusFile(id)}
		if len(parsed.Env) != len(want) || parsed.Env[hooks.EnvSessionID] != want[hooks.EnvSessionID] ||
			parsed.Env[hooks.EnvLaunch] != want[hooks.EnvLaunch] || parsed.Env[hooks.EnvStatusFile] != want[hooks.EnvStatusFile] {
			t.Fatalf("settings env for %s = %v, want %v", id, parsed.Env, want)
		}
	}
}

// Every way a conversation starts reports it, /branch and /resume included,
// while the status write keeps its narrower matcher.
func TestWriteSettingsReportsEveryConversationStart(t *testing.T) {
	var parsed settingsFile
	decodeWrittenSettings(t, launchOf(hooks.NewManager(t.TempDir()), "abcd1234", "0"), "'/bin/am' track-conversation --tool claude --key session_id", &parsed)
	starts := parsed.Hooks["SessionStart"]
	if len(starts) != 2 {
		t.Fatalf("SessionStart entries = %+v, want the status write and the report", starts)
	}
	if starts[0].Matcher != "startup|resume|clear" {
		t.Fatalf("status entry = %+v", starts[0])
	}
	assertStatusHook(t, starts[0].Hooks[0], status.Idle, "printf "+status.Idle)
	report := starts[1]
	if report.Matcher != "" || len(report.Hooks) != 1 || len(report.Hooks[0].Args) != 0 || report.Hooks[0].Command != "'/bin/am' track-conversation --tool claude --key session_id" {
		t.Fatalf("report entry = %+v, want the track command with no matcher", report)
	}
}

func TestWriteSettingsIdempotent(t *testing.T) {
	target := launchOf(hooks.NewManager(t.TempDir()), "abcd1234", "0")
	if err := writeSettings(target, "track"); err != nil {
		t.Fatalf("first writeSettings: %v", err)
	}
	info, err := os.Stat(target.SettingsFile)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if err := writeSettings(target, "track"); err != nil {
		t.Fatalf("second writeSettings: %v", err)
	}
	if files, err := os.ReadDir(target.HooksDir); err != nil || len(files) != 1 {
		t.Fatalf("two writes left %v, %v; want the one settings file", files, err)
	}
	again, err := os.Stat(target.SettingsFile)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if !info.ModTime().Equal(again.ModTime()) {
		t.Fatal("unchanged settings should not be rewritten")
	}
}

func TestAddHooksReportsConversationsOnlyWhenTheLaunchTracksThem(t *testing.T) {
	for _, tracks := range []bool{true, false} {
		target := clitest.Target(t)
		target.Tracks = tracks
		command, err := addHooks(target, "claude --resume x")
		testenv.Must(t, err)
		if want := "claude --resume x --settings " + tmux.ShellQuote(target.SettingsFile); command != want {
			t.Fatalf("command = %q, want %q", command, want)
		}
		raw, err := os.ReadFile(target.SettingsFile)
		testenv.Must(t, err)
		if got := strings.Contains(string(raw), " track-conversation --tool acme --key session_id --source source"); got != tracks {
			t.Fatalf("a launch that tracks = %v: settings report the conversation = %v:\n%s", tracks, got, raw)
		}
	}
}

// Claude Code ends a failed turn with StopFailure instead of Stop, and the
// prompt already wrote working. Every error type, a new one included, has
// to leave errored behind or the session stays working.
func TestStopFailureWritesErroredForEveryErrorType(t *testing.T) {
	manager := hooks.NewManager(t.TempDir())
	var parsed settingsFile
	decodeWrittenSettings(t, launchOf(manager, "fail1234", "0"), "", &parsed)
	for _, errorType := range []string{"authentication_failed", "billing_error", "rate_limit", "server_error", "max_output_tokens", "unknown", "some_future_error"} {
		t.Run(errorType, func(t *testing.T) {
			var commands []hookCommand
			for _, matcher := range parsed.Hooks["StopFailure"] {
				// Claude Code reads an empty or "*" matcher as every value and anything else as a regex
				if matcher.Matcher != "" && matcher.Matcher != "*" && !regexp.MustCompile("^(?:"+matcher.Matcher+")$").MatchString(errorType) {
					continue
				}
				commands = append(commands, matcher.Hooks...)
			}
			if len(commands) != 1 {
				t.Fatalf("StopFailure %s runs %d hooks, want 1", errorType, len(commands))
			}
			statusFile := manager.StatusFile("fail1234")
			if err := os.WriteFile(statusFile, []byte(status.Working), 0o644); err != nil {
				t.Fatalf("seed working: %v", err)
			}
			fireStatusHook(t, commands[0], statusFile, `{"hook_event_name":"StopFailure","error":"`+errorType+`"}`)
			if got, ok := manager.Read("fail1234"); !ok || got.State != status.Errored {
				t.Fatalf("status after StopFailure %s = %q, %v, want %s", errorType, got.State, ok, status.Errored)
			}
		})
	}
}

// A background agent keeps using tools while a dialog waits on the user, and
// the Notification that follows its own prompt does not name it. Its tool
// hooks leave a waiting alone unless that agent's own prompt raised it.
func TestBackgroundAgentToolUseLeavesAnotherDialogWaiting(t *testing.T) {
	manager := hooks.NewManager(t.TempDir())
	var parsed settingsFile
	decodeWrittenSettings(t, launchOf(manager, "agent123", "0"), "", &parsed)
	fire := func(event, agent string) {
		t.Helper()
		// the order Claude Code 2.1.353 writes, one line; a tool's own input
		// may hold or quote a field of the same name
		input := `{"session_id":"s",`
		if agent != "" {
			input += `"agent_id":"` + agent + `","agent_type":"general-purpose",`
		}
		input += `"hook_event_name":"` + event + `","tool_name":"mcp__crm__update","tool_input":{"agent_id":"record-7","note":"{\"agent_id\":\"x\"}"}}`
		fireStatusHook(t, parsed.Hooks[event][0].Hooks[0], manager.StatusFile("agent123"), input)
	}
	expect := func(step, want string) {
		t.Helper()
		if got, ok := manager.Read("agent123"); !ok || got.State != want {
			t.Fatalf("%s: status = %q, %v, want %s", step, got.State, ok, want)
		}
	}
	fire("PermissionRequest", "")
	fire("PreToolUse", "a1")
	expect("an agent's tool use behind the main agent's question", status.Waiting)
	fire("PostToolUse", "")
	expect("the main agent's tool use once it was answered", status.Working)

	fire("PermissionRequest", "a1")
	fire("Notification", "")
	fire("PostToolUse", "a2")
	expect("another agent's tool use behind a1's prompt", status.Waiting)
	fire("PostToolUse", "a1")
	expect("a1's tool use once its prompt was answered", status.Working)

	fire("Notification", "")
	expect("a notice with no hook before it", status.Waiting)
	fire("PostToolUse", "")
	expect("the main agent's tool use after that notice", status.Working)
}
