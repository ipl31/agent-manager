//go:build !windows

package claude

import (
	"github.com/YoanWai/agent-manager/internal/hooks"
	"github.com/YoanWai/agent-manager/internal/sessionreport"
	"github.com/YoanWai/agent-manager/internal/status"
	"github.com/YoanWai/agent-manager/internal/tmux"
)

func statusCommand(state string) string {
	return `printf ` + state + ` > "$` + hooks.EnvStatusFile + `"`
}

// readAgent sets a to the agent_id of the hook's input, which Claude Code
// writes on one line, only for a background agent and ahead of tool_input,
// whose own fields may share the name.
const readAgent = `a=$(sed -n 's/"tool_input".*//; s/.*"agent_id" *: *"\([^"]*\)".*/\1/p'); `

const readStatus = `s=$(cat "$` + hooks.EnvStatusFile + `" 2>/dev/null); `
const pendingQuestion = `[ "$s" = ` + hooks.ClosingQuestion + ` ] || [ "$s" = ` + hooks.RestoredQuestion + ` ]`

// The pane shows background dialogs while a closing question remains pending.
func askCommand() string {
	return readAgent + readStatus +
		`if [ -z "$a" ] || ! { ` + pendingQuestion + `; }; then printf '` + status.Waiting + `%s' "${a:+ $a}" > "$` + hooks.EnvStatusFile + `"; fi`
}

// The notification arrives without the agent identity of the permission hook.
func noticeCommand() string {
	return readStatus + `if ! { ` + pendingQuestion + `; }; then case "$s" in ` + status.Waiting + `*) ;; *) ` + statusCommand(status.Waiting) + `;; esac; fi`
}

func toolCommand() string {
	return readAgent + readStatus +
		`if [ -z "$a" ] || { [ "${s%% *}" != ` + status.Waiting + ` ] && ! { ` + pendingQuestion + `; }; } || [ "$s" = "` + status.Waiting + ` $a" ]; then ` + statusCommand(status.Working) + `; fi`
}

func sessionEndCommand() string {
	return `rm -f "$` + hooks.EnvStatusFile + `"`
}

func lifecycleCommand(target sessionreport.Target, action string) string {
	return tmux.ShellInvoke(target.Exe) + " status-hook " + target.CLI + " " + action
}
