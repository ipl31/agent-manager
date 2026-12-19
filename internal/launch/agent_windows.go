//go:build windows

package launch

import (
	"strconv"

	"github.com/YoanWai/agent-manager/internal/tmux"
)

// tracksConversations: PowerShell has no exec to hand the agent a pid
// recorded before it starts, so a Windows launch records no agent and wires
// no conversation report. A session keeps the conversation it launched with.
const tracksConversations = false

func agentCommand(base string) string {
	return base
}

const claudeReviveFlagArg = "$am_revive_flag"

func claudeRevivePrelude(probe string) string {
	return "$am_revive_flag = " + probe + "; if ($LASTEXITCODE -ne 0) { return }; "
}

func asAgentProcess(_ string, _ int64, command string) string {
	return command
}

func asRevivedAgentProcess(_, exitFile string, launch int64, command string) string {
	return "& { " + command + " }; ('" + strconv.FormatInt(launch, 10) +
		" ' + $LASTEXITCODE) | Set-Content -LiteralPath " + tmux.ShellQuote(exitFile)
}
