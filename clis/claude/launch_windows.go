//go:build windows

package claude

import (
	"github.com/YoanWai/agent-manager/internal/hooks"
	"github.com/YoanWai/agent-manager/internal/pwsh"
	"github.com/YoanWai/agent-manager/internal/sessionreport"
	"github.com/YoanWai/agent-manager/internal/status"
	"github.com/YoanWai/agent-manager/internal/tmux"
)

// hookPrefix runs an encoded script. Claude Code runs a hook under Git
// Bash when it has one and PowerShell otherwise; this line, with base64
// holding no shell metacharacters, parses the same in bash, PowerShell
// and cmd, and powershell.exe ships with every Windows install.
const hookPrefix = "powershell.exe -NoProfile -NonInteractive -EncodedCommand "

func statusCommand(state string) string {
	return hookPrefix + pwsh.EncodedCommand("[IO.File]::WriteAllText($env:"+hooks.EnvStatusFile+", '"+state+"')")
}

// readAgent sets $a to the agent_id of the hook's input, which Claude Code
// sets only for a background agent.
const readAgent = "$a=([Console]::In.ReadToEnd()|ConvertFrom-Json).agent_id; "

// readStatus sets $s to what the status file holds, empty without one.
const readStatus = "$s=''; try{$s=[IO.File]::ReadAllText($env:" + hooks.EnvStatusFile + ")}catch{}; "

const pendingQuestion = "($s -eq '" + hooks.ClosingQuestion + "' -or $s -eq '" + hooks.RestoredQuestion + "')"

// The pane shows background dialogs while a closing question remains pending.
func askCommand() string {
	return hookPrefix + pwsh.EncodedCommand(readAgent+readStatus+
		"if(-not $a -or -not "+pendingQuestion+"){[IO.File]::WriteAllText($env:"+hooks.EnvStatusFile+", ('"+status.Waiting+" '+$a).Trim())}")
}

// The notification arrives without the agent identity of the permission hook.
func noticeCommand() string {
	return hookPrefix + pwsh.EncodedCommand(readStatus+
		"if($s -notlike '"+status.Waiting+"*' -and -not "+pendingQuestion+"){[IO.File]::WriteAllText($env:"+hooks.EnvStatusFile+", '"+status.Waiting+"')}")
}

func toolCommand() string {
	return hookPrefix + pwsh.EncodedCommand(readAgent+readStatus+
		"if(-not $a -or ($s -notlike '"+status.Waiting+"*' -and -not "+pendingQuestion+") -or $s -eq \""+status.Waiting+" $a\"){[IO.File]::WriteAllText($env:"+hooks.EnvStatusFile+", '"+status.Working+"')}")
}

func sessionEndCommand() string {
	return hookPrefix + pwsh.EncodedCommand("Remove-Item -LiteralPath $env:"+hooks.EnvStatusFile+" -ErrorAction SilentlyContinue")
}

func lifecycleCommand(target sessionreport.Target, action string) string {
	return hookPrefix + pwsh.EncodedCommand("$OutputEncoding = [Console]::InputEncoding = [Text.UTF8Encoding]::new($false); [Console]::In.ReadToEnd() | "+tmux.ShellInvoke(target.Exe)+" status-hook "+target.CLI+" "+action)
}
