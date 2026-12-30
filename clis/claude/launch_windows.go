//go:build windows

package claude

func statusCommand(exe, state string) hookCommand {
	return hookCommand{Type: "command", Command: exe, Args: []string{"hook-status", state}}
}

func askCommand(exe string) hookCommand {
	return statusCommand(exe, hookPermission)
}

func noticeCommand(exe string) hookCommand {
	return statusCommand(exe, hookNotice)
}

func toolCommand(exe string) hookCommand {
	return statusCommand(exe, hookTool)
}

func sessionEndCommand(exe string) hookCommand {
	return statusCommand(exe, hookEnd)
}
