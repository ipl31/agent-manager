package review

import (
	"fmt"
	"path/filepath"
	"strings"

	git "github.com/YoanWai/agent-manager/internal/git/value"
	"github.com/YoanWai/agent-manager/internal/keybind"
	"github.com/YoanWai/agent-manager/internal/ui/presentation"
)

// binding is one of Review's keys, said once. Key dispatches on Keys, the
// footer draws Legend and the ? map draws Help, so a key cannot be handled
// without being named, or named without being handled.
type binding struct {
	Keys []string
	// Action is the keybind action name the keys run.
	Action string
	// Legend is what the footer pair shows for the keys: a glyph, or several
	// keys folded into one pair. Empty uses the keys joined with "/".
	Legend string
	// Help is the ? map's key column. Empty uses Legend.
	Help string
	// Footer is the pair's footer label, computed from the review's state.
	// Nil leaves the binding out of the footer: its pair is a neighbour's.
	// "" leaves it out of this frame's footer, for a key the scope in view
	// does not answer.
	Footer func(*Model) string
	// Long is the ? map's description. Empty leaves it out of the map.
	Long string
	// Move puts the pair in the quiet Move tier instead of Review.
	Move bool
}

func label(text string) func(*Model) string { return func(*Model) string { return text } }

// keymap is every key Review answers to outside a draft or a send prompt,
// in the order the footer and the ? map show them.
var keymap = []binding{
	{Keys: []string{"c"}, Action: keybind.ReviewComment, Footer: label("comment"), Long: "comment on the line"},
	{Keys: []string{"d"}, Action: keybind.ReviewDiscard, Footer: label("remove/handle"), Long: "remove a draft, or mark sent feedback handled / open"},
	{Keys: []string{"C"}, Action: keybind.ReviewSend, Footer: sendLabel, Long: "send drafts to the agent as the next review round"},
	{Keys: []string{"space", " "}, Action: keybind.ReviewReviewed, Legend: "space", Footer: label("reviewed"), Long: "mark the file reviewed"},
	{Keys: []string{"A"}, Action: keybind.ReviewMarkAll, Footer: label("all reviewed"), Long: "mark every listed file reviewed, or clear them all"},
	{Keys: []string{"s"}, Action: keybind.ReviewScope, Footer: func(m *Model) string { return "scope: " + m.scope.String() },
		Long: "cycle the scope (uncommitted / vs target / commit / staged)"},
	{Keys: []string{"r"}, Action: keybind.ReviewRepo, Footer: repoLabel, Long: "pick the repo when the session dir holds several"},
	{Keys: []string{"b"}, Action: keybind.ReviewBranch, Footer: label("branch"), Long: "switch to another worktree, listed by branch"},
	{Keys: []string{"B"}, Action: keybind.ReviewTarget, Footer: label("target"), Long: "pick the target branch, bounding the branch diff and commit list"},
	{Keys: []string{"L"}, Action: keybind.ReviewCommitPicker, Footer: commitScopeLabel("commit"), Long: "pick the commit the commit scope shows"},
	{Keys: []string{"["}, Action: keybind.ReviewOlderCommit, Legend: "[/]", Footer: commitScopeLabel("older/newer"), Long: "older / newer commit"},
	{Keys: []string{"]"}, Action: keybind.ReviewNewerCommit},
	{Keys: []string{"{"}, Action: keybind.ReviewOldestCommit, Legend: "{/}", Footer: commitScopeLabel("oldest/newest"), Long: "oldest / newest commit"},
	{Keys: []string{"}"}, Action: keybind.ReviewNewestCommit},
	{Keys: []string{"up", "k"}, Action: keybind.ReviewLineUp, Legend: "↑↓/jk", Help: "↑↓ / jk", Move: true, Footer: label("scroll line"), Long: "move a line"},
	{Keys: []string{"down", "j"}, Action: keybind.ReviewLineDown},
	{Keys: []string{"ctrl+d"}, Action: keybind.ReviewHalfDown, Legend: "ctrl+d/ctrl+u", Move: true, Footer: label("half page"), Long: "half a page"},
	{Keys: []string{"ctrl+u"}, Action: keybind.ReviewHalfUp},
	{Keys: []string{"pgup"}, Action: keybind.ReviewPageUp, Legend: "pgup/pgdn", Move: true, Footer: label("page"), Long: "page"},
	{Keys: []string{"pgdn", "pgdown"}, Action: keybind.ReviewPageDown},
	{Keys: []string{"g"}, Action: keybind.ReviewTop, Legend: "g/G", Move: true, Footer: label("top/bottom"), Long: "top / bottom of the file"},
	{Keys: []string{"G"}, Action: keybind.ReviewBottom},
	{Keys: []string{"tab", "J"}, Action: keybind.ReviewNextFile, Legend: "tab/J K/shift+tab", Help: "tab / shift+tab", Move: true, Footer: label("file"),
		Long: "next / previous file (J / K too)"},
	{Keys: []string{"shift+tab", "K"}, Action: keybind.ReviewPrevFile},
	{Keys: []string{"n"}, Action: keybind.ReviewNextChange, Legend: "n/N", Move: true, Footer: label("change"), Long: "next / previous change"},
	{Keys: []string{"N", "shift+n"}, Action: keybind.ReviewPrevChange},
	{Keys: []string{"u"}, Action: keybind.ReviewLayout, Move: true, Footer: label("layout"), Long: "unified / split layout"},
	{Keys: []string{"f"}, Action: keybind.ReviewCodeOnly, Move: true, Footer: filterLabel, Long: "code files only (hides images, assets, lock files)"},
	{Keys: []string{"o", "f3"}, Action: keybind.ReviewOpenFile, Move: true, Footer: label("open file"), Long: "open the current file in your editor"},
	{Keys: []string{"?"}, Action: keybind.Help, Move: true, Footer: label("keys"), Long: "this key map"},
	{Keys: []string{"esc", "q"}, Action: keybind.ReviewClose, Move: true, Footer: label("close"), Long: "close the review"},
}

// quitPair is the one footer pair Review names but does not handle: root
// decides ctrl+c for every surface.
var quitPair = [2]string{"ctrl+c", "quit"}

func sendLabel(m *Model) string {
	if count := m.DraftCount(); count > 0 {
		return fmt.Sprintf("send %d", count)
	}
	return "send"
}

func repoLabel(m *Model) string {
	if len(m.repoRoots) > 0 {
		return "repo: " + presentation.EscapeControlsInline(filepath.Base(m.repoSel))
	}
	return "repo"
}

// commitScopeLabel shows text while the commit scope is in view, the only
// scope the commit keys act in.
func commitScopeLabel(text string) func(*Model) string {
	return func(m *Model) string {
		if m.scope != git.ScopeCommit {
			return ""
		}
		return text
	}
}

func filterLabel(m *Model) string {
	if m.codeOnly {
		return "all files"
	}
	return "code only"
}

// bindingFor is the binding a key name runs, if Review answers to it.
func bindingFor(key string) (binding, bool) {
	for _, b := range keymap {
		for _, k := range b.Keys {
			if k == key {
				return b, true
			}
		}
	}
	return binding{}, false
}

func (b binding) legendKey() string {
	if b.Legend != "" {
		return b.Legend
	}
	return strings.Join(b.Keys, "/")
}

func (b binding) helpKey() string {
	if b.Help != "" {
		return b.Help
	}
	return strings.ReplaceAll(b.legendKey(), "/", " / ")
}

// HelpRows are the ? map's rows. The help row names the configured help
// key, less any key Review already answers to.
func HelpRows(helpKey keybind.Binding, mode presentation.GlyphMode) [][2]string {
	var rows [][2]string
	for _, b := range keymap {
		if b.Long == "" {
			continue
		}
		key := presentation.NavigationLabel(mode, b.helpKey())
		if b.Action == keybind.Help {
			if key = EffectiveHelpBinding(helpKey).Label(); key == "" {
				continue
			}
		}
		rows = append(rows, [2]string{key, b.Long})
	}
	return rows
}
