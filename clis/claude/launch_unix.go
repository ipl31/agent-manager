//go:build !windows

package claude

import (
	"github.com/YoanWai/agent-manager/internal/hooks"
	"github.com/YoanWai/agent-manager/internal/status"
)

func statusScript(state string) string {
	return `printf ` + state + ` > "$` + hooks.EnvStatusFile + `"`
}

// readAgent sets a to the agent_id of the hook's input, which Claude Code
// writes on one line, only for a background agent and ahead of tool_input,
// whose own fields may share the name.
const readAgent = `a=$(sed -n 's/"tool_input".*//; s/.*"agent_id" *: *"\([^"]*\)".*/\1/p'); `

// askCommand writes waiting, naming the background agent that asks.
func askCommand(_ string) hookCommand {
	return shellHook(readAgent + `printf '` + status.Waiting + `%s' "${a:+ $a}" > "$` + hooks.EnvStatusFile + `"`)
}

// noticeCommand writes waiting unless the file already holds one, whose
// agent the notice does not name.
func noticeCommand(_ string) hookCommand {
	return shellHook(`case $(cat "$` + hooks.EnvStatusFile + `" 2>/dev/null) in ` + status.Waiting + `*) ;; *) ` + statusScript(status.Waiting) + `;; esac`)
}

// toolCommand writes working, unless a background agent would overwrite a
// waiting that it did not raise.
func toolCommand(_ string) hookCommand {
	return shellHook(readAgent + `s=$(cat "$` + hooks.EnvStatusFile + `" 2>/dev/null); ` +
		`if [ -z "$a" ] || [ "${s%% *}" != ` + status.Waiting + ` ] || [ "$s" = "` + status.Waiting + ` $a" ]; then ` + statusScript(status.Working) + `; fi`)
}

func sessionEndCommand(_ string) hookCommand {
	return shellHook(`rm -f "$` + hooks.EnvStatusFile + `"`)
}

func statusCommand(_, state string) hookCommand {
	return shellHook(statusScript(state))
}

func shellHook(script string) hookCommand {
	return hookCommand{Type: "command", Command: script}
}
