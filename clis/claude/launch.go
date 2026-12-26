package claude

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"strings"

	"github.com/YoanWai/agent-manager/internal/hooks"
	"github.com/YoanWai/agent-manager/internal/sessionreport"
	"github.com/YoanWai/agent-manager/internal/status"
	"github.com/YoanWai/agent-manager/internal/tmux"
)

type hookCommand struct {
	Type    string `json:"type"`
	Command string `json:"command"`
}

type hookMatcher struct {
	Matcher string        `json:"matcher,omitempty"`
	Hooks   []hookCommand `json:"hooks"`
}

type settingsFile struct {
	Env   map[string]string        `json:"env"`
	Hooks map[string][]hookMatcher `json:"hooks"`
}

// blockingNotifications are the Notification types that leave the turn
// stuck on the user. The event also fires for the idle reminder, for
// authentication and for background agents finishing, none of which
// block, so the matcher names the two that do.
const blockingNotifications = "permission_prompt|elicitation_dialog"

func settingsContent(target sessionreport.Target, trackCommand string) ([]byte, error) {
	hook := func(matcher, command string) []hookMatcher {
		return []hookMatcher{{Matcher: matcher, Hooks: []hookCommand{{Type: "command", Command: command}}}}
	}
	report := func(matcher, state string) []hookMatcher { return hook(matcher, statusCommand(state)) }
	content := settingsFile{
		// /background and the agent view rerun the conversation in Claude Code's daemon, under another session's environment.
		Env: map[string]string{hooks.EnvSessionID: target.SessionID, hooks.EnvLaunch: target.Launch, hooks.EnvStatusFile: target.StatusFile},
		Hooks: map[string][]hookMatcher{
			"UserPromptSubmit": hook("", lifecycleCommand(target, "submit")),
			// a background agent's tool use runs behind a dialog it did not open
			"PreToolUse":  hook("*", toolCommand()),
			"PostToolUse": hook("*", toolCommand()),
			// fires as a question, permission or plan prompt opens; Notification only seconds later, and without the agent
			"PermissionRequest": hook("*", askCommand()),
			"Notification":      hook(blockingNotifications, noticeCommand()),
			"Stop":              hook("", lifecycleCommand(target, "stop")),
			// every error type ends the turn without Stop: a usage limit, a signed-out or unpaid account, a failed request
			"StopFailure": report("", status.Errored),
			// compact fires SessionStart in the middle of an active turn
			"SessionStart": hook("startup|resume|clear", lifecycleCommand(target, "start")),
			"SessionEnd":   append(hook("", sessionEndCommand()), hook("clear", lifecycleCommand(target, "clear"))...),
		},
	}
	if trackCommand != "" {
		content.Hooks["SessionStart"] = append(content.Hooks["SessionStart"],
			hookMatcher{Hooks: []hookCommand{{Type: "command", Command: trackCommand}}})
	}
	return json.MarshalIndent(content, "", "  ")
}

// writeSettings writes a session's hook settings file, refreshing it when
// the wanted content changed (e.g. after an upgrade or a relaunch). A
// trackCommand runs on every SessionStart to report the conversation the
// session moved to.
func writeSettings(target sessionreport.Target, trackCommand string) error {
	if err := os.MkdirAll(target.HooksDir, 0o755); err != nil {
		return err
	}
	wanted, err := settingsContent(target, trackCommand)
	if err != nil {
		return err
	}
	existing, err := os.ReadFile(target.SettingsFile)
	if err == nil && bytes.Equal(existing, wanted) {
		return nil
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return os.WriteFile(target.SettingsFile, wanted, 0o644)
}

// addHooks has Claude Code run the hooks in a settings file of the manager's
// own, beside the user's.
func addHooks(target sessionreport.Target, command string) (string, error) {
	trackCommand := ""
	if target.Tracks {
		trackCommand = sessionreport.HookCommand(target, "session_id") + " --source source"
	}
	if err := writeSettings(target, trackCommand); err != nil {
		return "", err
	}
	return command + " --settings " + tmux.ShellQuote(target.SettingsFile), nil
}

func handleStatusHook(action string, input io.Reader, path string) error {
	var event struct {
		Session string `json:"session_id"`
		Source  string `json:"source"`
		Reply   string `json:"last_assistant_message"`
	}
	data, err := io.ReadAll(input)
	valid := err == nil && json.Unmarshal(data, &event) == nil
	state := status.Finished
	switch action {
	case "submit":
		state = hooks.Submitted
	case "start":
		state = status.Idle
		if valid && event.Source == "resume" && hooks.HasQuestion(path, event.Session) {
			state = hooks.RestoredQuestion
		}
	case "stop":
		if valid {
			reply := strings.TrimSpace(event.Reply)
			if strings.Contains(reply[strings.LastIndexByte(reply, '\n')+1:], "?") {
				state = hooks.ClosingQuestion
			}
		}
	case "clear":
		// SessionEnd carries the outgoing ID. SessionStart can name a new one.
		if valid {
			return hooks.SetQuestion(path, event.Session, false)
		}
		return nil
	default:
		return errors.New("unknown status hook action")
	}
	if valid && (action == "submit" || action == "stop") {
		if err := hooks.SetQuestion(path, event.Session, state == hooks.ClosingQuestion); err != nil {
			return err
		}
	}
	return hooks.WriteWhole(path, state)
}
