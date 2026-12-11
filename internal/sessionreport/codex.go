package sessionreport

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/YoanWai/agent-manager/internal/tmux"
)

const (
	codexBanner = "  >_ OpenAI Codex (v"
	codexPath   = "     "
	codexFork   = "• Thread forked from "
	codexMoved  = "• Working directory changed to: "
)

// CodexDirectory reads the current workspace from a plain Codex pane.
// The second result says whether the pane supersedes older directory evidence.
func CodexDirectory(screen string) (string, bool) {
	lines := strings.Split(screen, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.HasPrefix(lines[i], tmux.AgentExitNoticePrefix) {
			return "", true
		}
		// A switch that carries conversation history displays its lineage
		// instead of a startup header.
		if strings.HasPrefix(lines[i], codexFork) {
			if path, moved := codexSwitchDirectory(lines[i+1:], "", ""); moved {
				return path, true
			}
		}
		if i+1 == len(lines) || !strings.HasPrefix(lines[i], codexBanner) {
			continue
		}
		display, ok := strings.CutPrefix(lines[i+1], codexPath)
		if !ok {
			continue // /status uses the same title, without a session header's path row.
		}
		home, _ := os.UserHomeDir()
		if display == "~" {
			display = home
		} else if strings.HasPrefix(display, "~"+string(filepath.Separator)) && home != "" {
			display = home + display[1:]
		}
		if path := existingDirectory(display); path != "" {
			return path, true
		}
		// The banner abbreviates long paths. The switch notice carries the
		// complete path and can wrap across several lines in a narrow pane.
		prefix, suffix, truncated := strings.Cut(display, "…")
		if !truncated {
			return "", true
		}
		path, _ := codexSwitchDirectory(lines[i+2:], prefix, suffix)
		return path, true
	}
	return "", false
}

func codexSwitchDirectory(lines []string, prefix, suffix string) (string, bool) {
	for i := len(lines) - 1; i >= 0; i-- {
		line, ok := strings.CutPrefix(lines[i], codexMoved)
		if !ok {
			continue
		}
		parts := []string{line}
		for _, continuation := range lines[i+1:] {
			if continuation == "" {
				break
			}
			parts = append(parts, continuation)
		}
		for _, separator := range []string{"", " "} {
			path := strings.Join(parts, separator)
			if strings.HasPrefix(path, prefix) && strings.HasSuffix(path, suffix) {
				if cwd := existingDirectory(path); cwd != "" {
					return cwd, true
				}
			}
		}
		return "", true
	}
	return "", false
}

func existingDirectory(path string) string {
	if filepath.IsAbs(path) {
		if info, err := os.Stat(path); err == nil && info.IsDir() {
			return path
		}
	}
	return ""
}
