package keepawake

import (
	"context"
	"os/exec"

	"github.com/YoanWai/agent-manager/internal/pwsh"
)

func acquireWSL(ctx context.Context) (lease, error) {
	path, err := exec.LookPath("powershell.exe")
	if err != nil {
		path = "/mnt/c/Windows/System32/WindowsPowerShell/v1.0/powershell.exe"
	}
	return acquireCommand(ctx, exec.Command(path, "-NoProfile", "-NonInteractive", "-EncodedCommand", pwsh.EncodedCommand(wslAssertion)))
}

// The call, pipe wait and cleanup run on the same Windows thread because
// execution state belongs to that thread.
const wslAssertion = `
$ErrorActionPreference = 'Stop'
Add-Type @'
using System;
using System.Runtime.InteropServices;

public static class AgentManagerAwake {
    [DllImport("kernel32.dll")]
    private static extern uint SetThreadExecutionState(uint flags);

    public static void Hold() {
        const uint Continuous = 0x80000000;
        const uint SystemRequired = 0x00000001;
        if (SetThreadExecutionState(Continuous | SystemRequired) == 0)
            throw new InvalidOperationException("Could not inhibit idle sleep");
        try {
            Console.WriteLine("ready");
            Console.Out.Flush();
            Console.ReadLine();
        } finally {
            SetThreadExecutionState(Continuous);
        }
    }
}
'@
[AgentManagerAwake]::Hold()
`
