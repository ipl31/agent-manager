package sessionreport

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/YoanWai/agent-manager/internal/tmux"
)

func TestCodexDirectoryUsesTheLatestSessionHeader(t *testing.T) {
	old, current := t.TempDir(), t.TempDir()
	heading := func(path string) string {
		return "  >_ OpenAI Codex (v0.159.2)\n     " + path + "\n"
	}
	pane := heading(old) + heading(current) + "\n/status\n  >_ OpenAI Codex (v0.159.2)\n\n  Directory: old output\n"
	if got, found := CodexDirectory(pane); !found || got != current {
		t.Fatalf("directory = %q, %v, want %q", got, found, current)
	}
	if got, found := CodexDirectory(pane + tmux.AgentExitNoticePrefix); !found || got != "" {
		t.Fatalf("directory = %q, %v, want no path after the agent exited", got, found)
	}
	pane += heading(filepath.Join(current, "gone"))
	if got, found := CodexDirectory(pane); !found || got != "" {
		t.Fatalf("directory = %q, %v, want no path from the previous header", got, found)
	}
}

func TestCodexDirectoryRecoversAFullPathFromTheSwitchNotice(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "worktrees", "some repo")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	notice := "• Working directory changed to: " + root + string(filepath.Separator) + "\nworktrees" + string(filepath.Separator) + "some repo\n\n"
	header := "  >_ OpenAI Codex (v0.173.0)\n     " + root + string(filepath.Separator) + "…" + string(filepath.Separator) + "some repo\n\n"
	if got, found := CodexDirectory(header + notice); !found || got != dir {
		t.Fatalf("directory = %q, %v, want %q", got, found, dir)
	}
	if got, found := CodexDirectory(notice); found || got != "" {
		t.Fatalf("unpaired notice was treated as a session header: %q, %v", got, found)
	}
	lineage := "• Thread forked from first prompt (01a2650b-f954-7073-ba8b-d79cf07e34dd)\n\n› first prompt\n\n• response\n\n"
	if got, found := CodexDirectory(lineage + notice); !found || got != dir {
		t.Fatalf("directory after continuing a conversation in a worktree = %q, %v, want %q", got, found, dir)
	}
}

func TestCodexDirectoryResolvesMixedWrapAgainstTheFilesystem(t *testing.T) {
	root := filepath.ToSlash(t.TempDir())
	dir := filepath.FromSlash(root + "/worktrees/second path")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	header := "  >_ OpenAI Codex (v0.173.0)\n     " + root + "/…path\n\n"
	notice := "• Working directory changed to: " + root + "/\nworktrees/second\npath\n"
	if got, _ := CodexDirectory(header + notice); got != dir {
		t.Fatalf("mixed wrapped directory = %q, want %q", got, dir)
	}
	if err := os.Mkdir(filepath.FromSlash(root+"/worktrees/secondpath"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got, _ := CodexDirectory(header + notice); got != "" {
		t.Fatalf("ambiguous wrapped directory = %q, want no guess", got)
	}
}

func TestCodexDirectoryUsesTheAbsoluteNoticeForAPaneHome(t *testing.T) {
	home := t.TempDir()
	for _, subdir := range []string{"", "repo"} {
		dir := filepath.Join(home, subdir)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		display := filepath.Join("~", subdir)
		header := "  >_ OpenAI Codex (v0.173.0)\n     " + display + "\n\n"
		if got, found := CodexDirectory(header); !found || got != "" {
			t.Fatalf("directory from an abbreviated home alone = %q, %v", got, found)
		}
		if got, found := CodexDirectory(header + "• Working directory changed to: " + dir + "\n"); !found || got != dir {
			t.Fatalf("directory from the pane's absolute notice = %q, %v, want %q", got, found, dir)
		}
	}
}

func TestCodexDirectoryReadsACompleteStatusCard(t *testing.T) {
	dir := t.TempDir()
	card := "\n/status\n\n  >_ OpenAI Codex (v0.173.0)\n\n" +
		"  Model:               gpt-5.4\n  Directory:           " + dir + "\n  Permissions:         Workspace\n"
	if got, found := CodexDirectory(card); found || got != "" {
		t.Fatalf("directory from an incomplete card = %q, %v", got, found)
	}
	card += "  Session:             01a26529-7ea9-7c92-92ea-780b217e719a\n\n"
	if got, found := CodexDirectory(card); !found || got != dir {
		t.Fatalf("directory from the status card = %q, %v, want %q", got, found, dir)
	}
}
