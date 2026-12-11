package sessionreport

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/YoanWai/agent-manager/internal/tmux"
)

const (
	codexBanner = "  >_ OpenAI Codex (v"
	codexPath   = "     "
	codexFork   = "• Thread forked from "
	codexMoved  = "• Working directory changed to:"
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
			// Codex can redraw the transcript in the alternate screen, where
			// tmux has no scrollback. A complete /status card is also evidence.
			if lines[i+1] == "" {
				if path := codexStatusDirectory(lines[i+2:]); path != "" {
					return path, true
				}
			}
			continue
		}
		display = filepath.ToSlash(display)
		prefix, suffix, truncated := strings.Cut(display, "…")
		// A pane may launch under a different HOME. Only the switch notice
		// can turn a home-relative banner into an absolute path.
		if display == "~" || strings.HasPrefix(display, "~/") {
			if !truncated {
				suffix = display[1:]
			}
			path, _ := codexSwitchDirectory(lines[i+2:], "", suffix)
			return path, true
		}
		if !truncated {
			return existingDirectory(filepath.FromSlash(display)), true
		}
		path, _ := codexSwitchDirectory(lines[i+2:], prefix, suffix)
		return path, true
	}
	return "", false
}

func codexStatusDirectory(lines []string) string {
	var directory string
	for i, line := range lines {
		if !strings.HasPrefix(line, "  ") {
			break
		}
		if field, ok := strings.CutPrefix(line, "  Directory:"); ok {
			directory = strings.TrimLeft(field, " ")
			if directory == "" {
				continue
			}
			indent := strings.Repeat(" ", len(line)-len(directory))
			for _, continuation := range lines[i+1:] {
				part, ok := strings.CutPrefix(continuation, indent)
				if !ok {
					break
				}
				directory += "\n" + part
			}
		}
		if id, ok := strings.CutPrefix(line, "  Session:"); ok && strings.TrimSpace(id) != "" {
			return unwrapCodexPath(directory, "", "")
		}
	}
	return ""
}

func codexSwitchDirectory(lines []string, prefix, suffix string) (string, bool) {
	for i := len(lines) - 1; i >= 0; i-- {
		line, ok := strings.CutPrefix(lines[i], codexMoved)
		if !ok {
			continue
		}
		end := i + 1
		for end < len(lines) && lines[end] != "" {
			end++
		}
		notice := strings.TrimPrefix(line, " ")
		if end > i+1 {
			notice += "\n" + strings.Join(lines[i+1:end], "\n")
		}
		notice = strings.TrimPrefix(notice, "\n")
		return unwrapCodexPath(notice, prefix, suffix), true
	}
	return "", false
}

// A wrap can split a path component mid-word or consume spaces between
// words. Match uncertain components against the entries in their parent,
// and only adopt a path if it is the sole match for the notice and banner.
func unwrapCodexPath(notice, prefix, suffix string) string {
	matchesBanner := func(path string) bool {
		path = filepath.ToSlash(path)
		return strings.HasPrefix(path, prefix) && strings.HasSuffix(path, suffix)
	}
	if !strings.Contains(notice, "\n") {
		if matchesBanner(notice) {
			return existingDirectory(notice)
		}
		return ""
	}
	if !filepath.IsAbs(notice) {
		return ""
	}
	volume := filepath.VolumeName(notice)
	tail := filepath.ToSlash(notice[len(volume):])
	components := strings.Split(strings.TrimPrefix(tail, "/"), "/")
	parents := []string{volume + string(filepath.Separator)}
	for _, component := range components {
		if !strings.Contains(component, "\n") {
			for i, parent := range parents {
				parents[i] = filepath.Join(parent, component)
			}
			continue
		}
		pattern := regexp.MustCompile("^" + strings.ReplaceAll(regexp.QuoteMeta(component), "\n", " *") + "$")
		var next []string
		for _, parent := range parents {
			entries, _ := os.ReadDir(parent)
			for _, entry := range entries {
				if pattern.MatchString(entry.Name()) {
					next = append(next, filepath.Join(parent, entry.Name()))
				}
			}
		}
		parents = next
	}
	var result string
	for _, path := range parents {
		if matchesBanner(path) && existingDirectory(path) != "" {
			if result != "" && result != path {
				return ""
			}
			result = path
		}
	}
	return result
}
func existingDirectory(path string) string {
	if filepath.IsAbs(path) {
		if info, err := os.Stat(path); err == nil && info.IsDir() {
			return path
		}
	}
	return ""
}
