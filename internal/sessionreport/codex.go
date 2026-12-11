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

// CodexDirectory reads the workspace from a plain Codex pane. A home
// learned from an absolute switch notice belongs to this pane's launch.
func CodexDirectory(screen, previous, home string) (directory, paneHome string, observed bool) {
	lines := strings.Split(screen, "\n")
	var notice string
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.HasPrefix(lines[i], tmux.AgentExitNoticePrefix) {
			return "", "", true
		}
		if notice == "" {
			if candidate := codexSwitchNotice(lines[i:]); candidate != "" {
				notice = candidate
				if path := unwrapCodexPath(notice, ""); path != "" && codexFooterHasDirectory(lines[i+1:], path) {
					return path, home, true
				}
			}
		}
		// Continuing a conversation in another worktree shows its lineage
		// instead of a startup header.
		if strings.HasPrefix(lines[i], codexFork) && notice != "" {
			return unwrapCodexPath(notice, ""), home, true
		}
		if i+1 == len(lines) || !strings.HasPrefix(lines[i], codexBanner) {
			continue
		}
		display, ok := strings.CutPrefix(lines[i+1], codexPath)
		if !ok {
			if lines[i+1] == "" {
				if path := codexStatusDirectory(lines[i+2:]); path != "" {
					return path, home, true
				}
			}
			continue
		}
		display = filepath.ToSlash(display)
		truncated := strings.ContainsRune(display, '…')
		if display == "~" || strings.HasPrefix(display, "~/") {
			if truncated {
				return unwrapCodexPath(notice, display), home, true
			}
			relative := display[1:]
			if path := unwrapCodexPath(notice, display); path != "" {
				paneHome := strings.TrimSuffix(filepath.ToSlash(path), relative)
				if paneHome == "" || paneHome == filepath.VolumeName(paneHome) {
					paneHome += "/"
				}
				return path, filepath.FromSlash(paneHome), true
			}
			if home != "" {
				return existingDirectory(filepath.Join(home, filepath.FromSlash(strings.TrimPrefix(relative, "/")))), home, true
			}
			if relative != "" && strings.HasSuffix(filepath.ToSlash(previous), relative) {
				return existingDirectory(previous), home, true
			}
			return "", home, true
		}
		if !truncated {
			return existingDirectory(filepath.FromSlash(display)), home, true
		}
		return unwrapCodexPath(notice, display), home, true
	}
	return "", home, false
}

// A notice can outlive its header in the alternate screen. The workspace
// in the current composer's status line corroborates it without treating
// an arbitrary path printed by the agent as a directory change.
func codexFooterHasDirectory(lines []string, path string) bool {
	for i := len(lines) - 1; i >= 0; i-- {
		if !strings.HasPrefix(lines[i], "›") {
			continue
		}
		for _, line := range lines[i+1:] {
			if !strings.HasPrefix(line, "  ") {
				continue
			}
			for _, field := range strings.Split(strings.TrimSpace(line), " · ") {
				if filepath.IsAbs(field) && filepath.Clean(field) == filepath.Clean(path) {
					return true
				}
			}
		}
		break
	}
	return false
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
			return unwrapCodexPath(directory, "")
		}
	}
	return ""
}

func codexSwitchNotice(lines []string) string {
	if !strings.HasPrefix(lines[0], "• ") {
		return ""
	}
	label := codexMoved
	for i, line := range lines {
		line = strings.TrimLeft(line, " ")
		if path, ok := strings.CutPrefix(line, label); ok {
			end := i + 1
			for end < len(lines) && lines[end] != "" && !strings.HasPrefix(lines[end], "›") {
				end++
			}
			path = strings.TrimPrefix(path, " ")
			if end > i+1 {
				path += "\n" + strings.Join(lines[i+1:end], "\n")
			}
			return strings.TrimPrefix(path, "\n")
		}
		if line == "" || !strings.HasPrefix(label, line) {
			break
		}
		label = strings.TrimPrefix(label[len(line):], " ")
	}
	return ""
}

// A wrap can split a path component mid-word or consume spaces between
// words. Match uncertain components against the entries in their parent,
// and only adopt a path if it is the sole match for the notice and banner.
func unwrapCodexPath(notice, display string) string {
	pattern := strings.ReplaceAll(regexp.QuoteMeta(display), "…", ".*")
	if strings.HasPrefix(display, "~") {
		pattern = ".*" + pattern[1:]
	}
	banner, err := regexp.Compile("^" + pattern + "$")
	if err != nil {
		return ""
	}
	matchesBanner := func(path string) bool {
		return display == "" || banner.MatchString(filepath.ToSlash(path))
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
		pattern, err := regexp.Compile("^" + strings.ReplaceAll(regexp.QuoteMeta(component), "\n", " *") + "$")
		if err != nil {
			return ""
		}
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
