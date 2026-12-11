package sessionreport

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/YoanWai/agent-manager/internal/tmux"
)

func TestCodexDirectoryUsesTheLatestSessionHeader(t *testing.T) {
	old, current := t.TempDir(), t.TempDir()
	heading := func(path string) string {
		return "  >_ OpenAI Codex (v0.159.2)\n     " + path + "\n"
	}
	pane := heading(old) + heading(current) + "\n/status\n  >_ OpenAI Codex (v0.159.2)\n\n  Directory: old output\n"
	if got, found := codexDirectoryForTest(pane); !found || got != current {
		t.Fatalf("directory = %q, %v, want %q", got, found, current)
	}
	if got, found := codexDirectoryForTest(pane + tmux.AgentExitNoticePrefix); !found || got != "" {
		t.Fatalf("directory = %q, %v, want no path after the agent exited", got, found)
	}
	pane += heading(filepath.Join(current, "gone"))
	if got, found := codexDirectoryForTest(pane); !found || got != "" {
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
	if got, found := codexDirectoryForTest(header + notice); !found || got != dir {
		t.Fatalf("directory = %q, %v, want %q", got, found, dir)
	}
	if got, found := codexDirectoryForTest(notice); found || got != "" {
		t.Fatalf("unpaired notice was treated as a session header: %q, %v", got, found)
	}
	lineage := "• Thread forked from first prompt (01a2650b-f954-7073-ba8b-d79cf07e34dd)\n\n› first prompt\n\n• response\n\n"
	if got, found := codexDirectoryForTest(lineage + notice); !found || got != dir {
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
	if got, _ := codexDirectoryForTest(header + notice); got != dir {
		t.Fatalf("mixed wrapped directory = %q, want %q", got, dir)
	}
	if err := os.Mkdir(filepath.FromSlash(root+"/worktrees/secondpath"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got, _ := codexDirectoryForTest(header + notice); got != "" {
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
		if got, found := codexDirectoryForTest(header); !found || got != "" {
			t.Fatalf("directory from an abbreviated home alone = %q, %v", got, found)
		}
		if got, found := codexDirectoryForTest(header + "• Working directory changed to: " + dir + "\n"); !found || got != dir {
			t.Fatalf("directory from the pane's absolute notice = %q, %v, want %q", got, found, dir)
		}
	}
}

func TestCodexDirectoryReadsACompleteStatusCard(t *testing.T) {
	dir := t.TempDir()
	card := "\n/status\n\n  >_ OpenAI Codex (v0.173.0)\n\n" +
		"  Model:               gpt-5.4\n  Directory:           " + dir + "\n  Permissions:         Workspace\n"
	if got, found := codexDirectoryForTest(card); found || got != "" {
		t.Fatalf("directory from an incomplete card = %q, %v", got, found)
	}
	card += "  Session:             01a26529-7ea9-7c92-92ea-780b217e719a\n\n"
	if got, found := codexDirectoryForTest(card); !found || got != dir {
		t.Fatalf("directory from the status card = %q, %v, want %q", got, found, dir)
	}
}

func TestCodexDirectoryUsesAVisibleNoticeCorroboratedByTheComposer(t *testing.T) {
	dir, old := t.TempDir(), t.TempDir()
	notice := "• Working directory changed to: " + dir + "\n\n"
	composer := "› Ask Codex to do anything\n\n  gpt-5.4 default · "
	screen := notice + composer + dir + "\n  ? for shortcuts\n"
	if got, _, observed := CodexDirectory(screen, old, ""); !observed || got != dir {
		t.Fatalf("directory after the header scrolled away = %q, %v, want %q", got, observed, dir)
	}
	if got, _, observed := CodexDirectory(notice+composer+old+"\n", old, ""); observed || got != "" {
		t.Fatalf("directory from a conflicting notice = %q, %v, want no observation", got, observed)
	}
}

func TestCodexDirectoryKeepsThePaneHomeAcrossANewThread(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "inside")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	header := "  >_ OpenAI Codex (v0.173.0)\n     ~/inside\n\n"
	notice := "• Working directory changed to: " + dir + "\n"
	path, learnedHome, observed := CodexDirectory(header+notice, "", "")
	if !observed || path != dir || learnedHome != home {
		t.Fatalf("switch = (%q, %q, %v), want (%q, %q, true)", path, learnedHome, observed, dir, home)
	}
	for _, redraw := range []struct{ display, want string }{{"~/inside", dir}, {"~", home}} {
		screen := strings.Replace(header, "~/inside", redraw.display, 1)
		if got, _, observed := CodexDirectory(screen, path, learnedHome); !observed || got != redraw.want {
			t.Errorf("redraw of %q = %q, %v, want %q", redraw.display, got, observed, redraw.want)
		}
	}
	if got, _, observed := CodexDirectory(header, path, ""); !observed || got != dir {
		t.Errorf("compatible directory without a learned home = %q, %v, want %q", got, observed, dir)
	}
}

func TestCodexDirectoryReadsAWrappedSwitchLabelAndPath(t *testing.T) {
	root := filepath.ToSlash(t.TempDir())
	dir := filepath.FromSlash(root + "/worktrees/location/second path")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	screen := "  >_ OpenAI Codex (v0.173.0)\n     …/…tion/second path\n\n" +
		"• Working directory changed\nto: " + root + "/worktrees/loca\ntion/second\npath\n\n"
	if got, found := codexDirectoryForTest(screen); !found || got != dir {
		t.Fatalf("wrapped switch = %q, %v, want %q", got, found, dir)
	}
}

func codexDirectoryForTest(screen string) (string, bool) {
	path, _, observed := CodexDirectory(screen, "", "")
	return path, observed
}
