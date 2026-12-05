package review

import (
	"fmt"
	"path/filepath"
	"strings"

	git "github.com/YoanWai/agent-manager/internal/git/value"
	"github.com/YoanWai/agent-manager/internal/keybind"
	"github.com/YoanWai/agent-manager/internal/ui/presentation"
)

// entry is one footer pair and one ? map row. It names a group of actions
// together, the way the footer folds a pair of opposite moves into one,
// and draws the keys each action is bound to.
type entry struct {
	Actions []string
	// Footer is the pair's footer label, computed from the review's state.
	// "" leaves it out of this frame's footer, for a key the scope in view
	// does not answer.
	Footer func(*Model) string
	// Long is the ? map's description.
	Long string
	// Move puts the pair in the quiet Move tier instead of Review.
	Move bool
	// Shipped is how the entry reads while each of its actions holds its
	// shipped keys, for a shorthand that joining the keys would not reach.
	Shipped shorthand
}

type shorthand struct {
	Legend, Help, Long string
}

func label(text string) func(*Model) string { return func(*Model) string { return text } }

// keymap is every footer pair and ? map row, in the order they show. The
// keys come from the review table.
var keymap = []entry{
	{Actions: []string{keybind.ReviewComment}, Footer: label("comment"), Long: "comment on the line"},
	{Actions: []string{keybind.ReviewDiscard}, Footer: label("remove/handle"), Long: "remove a draft, or mark sent feedback handled / open"},
	{Actions: []string{keybind.ReviewSend}, Footer: sendLabel, Long: "send drafts to the agent as the next review round"},
	{Actions: []string{keybind.ReviewReviewed}, Footer: label("reviewed"), Long: "mark the file reviewed"},
	{Actions: []string{keybind.ReviewMarkAll}, Footer: label("all reviewed"), Long: "mark every listed file reviewed, or clear them all"},
	{Actions: []string{keybind.ReviewScope}, Footer: func(m *Model) string { return "scope: " + m.scope.String() },
		Long: "cycle the scope (uncommitted / vs target / commit / staged)"},
	{Actions: []string{keybind.ReviewRepo}, Footer: repoLabel, Long: "pick the repo when the session dir holds several"},
	{Actions: []string{keybind.ReviewBranch}, Footer: label("branch"), Long: "switch to another worktree, listed by branch"},
	{Actions: []string{keybind.ReviewTarget}, Footer: label("target"), Long: "pick the target branch, bounding the branch diff and commit list"},
	{Actions: []string{keybind.ReviewCommitPicker}, Footer: commitScopeLabel("commit"), Long: "pick the commit the commit scope shows"},
	{Actions: []string{keybind.ReviewOlderCommit, keybind.ReviewNewerCommit}, Footer: commitScopeLabel("older/newer"), Long: "older / newer commit"},
	{Actions: []string{keybind.ReviewOldestCommit, keybind.ReviewNewestCommit}, Footer: commitScopeLabel("oldest/newest"), Long: "oldest / newest commit"},
	{Actions: []string{keybind.ReviewLineUp, keybind.ReviewLineDown}, Move: true, Footer: label("scroll line"), Long: "move a line",
		Shipped: shorthand{Legend: "↑↓/jk", Help: "↑↓ / jk"}},
	{Actions: []string{keybind.ReviewHalfDown, keybind.ReviewHalfUp}, Move: true, Footer: label("half page"), Long: "half a page"},
	{Actions: []string{keybind.ReviewPageUp, keybind.ReviewPageDown}, Move: true, Footer: label("page"), Long: "page"},
	{Actions: []string{keybind.ReviewTop, keybind.ReviewBottom}, Move: true, Footer: label("top/bottom"), Long: "top / bottom of the file"},
	{Actions: []string{keybind.ReviewNextFile, keybind.ReviewPrevFile}, Move: true, Footer: label("file"), Long: "next / previous file",
		Shipped: shorthand{Legend: "tab/J K/shift+tab", Help: "tab / shift+tab", Long: "next / previous file (J / K too)"}},
	{Actions: []string{keybind.ReviewNextChange, keybind.ReviewPrevChange}, Move: true, Footer: label("change"), Long: "next / previous change"},
	{Actions: []string{keybind.ReviewLayout}, Move: true, Footer: label("layout"), Long: "unified / split layout"},
	{Actions: []string{keybind.ReviewCodeOnly}, Move: true, Footer: filterLabel, Long: "code files only (hides images, assets, lock files)"},
	{Actions: []string{keybind.ReviewOpenFile}, Move: true, Footer: label("open file"), Long: "open the current file in your editor"},
	{Actions: []string{keybind.Help}, Move: true, Footer: label("keys"), Long: "this key map"},
	{Actions: []string{keybind.ReviewClose}, Move: true, Footer: label("close"), Long: "close the review"},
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

// shipped reports whether each of the entry's actions holds its shipped
// keys in keys.
func (e entry) shipped(keys keybind.Table) bool {
	defaults := keys.Defaults()
	for _, action := range e.Actions {
		if keys.Binding(action).Label() != defaults.Binding(action).Label() {
			return false
		}
	}
	return true
}

// keyText is the entry's keys as the footer (sep "/") or the ? map (sep
// " / ") names them: the shipped shorthand while it holds, otherwise each
// action's keys in turn. esc closes whatever the table says, so the close
// entry names it first. Only the footer draws a key as its glyph; the map
// spells the key's name, so a search for the name finds its row.
func (e entry) keyText(keys keybind.Table, sep string, mode presentation.GlyphMode) string {
	short := e.Shipped.Legend
	if sep != "/" {
		short = e.Shipped.Help
	}
	if short != "" && e.shipped(keys) {
		return presentation.NavigationLabel(mode, short)
	}
	var names []string
	if e.Actions[0] == keybind.ReviewClose {
		names = append(names, "esc")
	}
	for _, action := range e.Actions {
		drawn := sep == "/" && mode.Effective() == presentation.GlyphModeAdvanced
		if text := keys.Binding(action).Text(sep, drawn); text != "" {
			names = append(names, text)
		}
	}
	return strings.Join(names, sep)
}

// long is the entry's ? map description.
func (e entry) long(keys keybind.Table) string {
	if e.Shipped.Long != "" && e.shipped(keys) {
		return e.Shipped.Long
	}
	return e.Long
}

// bindings is the review table with Help on the configured help keys less
// any the table gives another action.
func (m *Model) bindings(helpKey keybind.Binding) keybind.Table {
	var keys []keybind.Key
	for _, key := range helpKey.Keys() {
		if owner, taken := m.keys.ActionFor(key.Tea()); !taken || owner == keybind.Help {
			keys = append(keys, key)
		}
	}
	return m.keys.With(keybind.Help, keybind.Keys(keys...))
}

// HelpRows are the ? map's rows. The help row names the configured help
// key, less any key Review already answers to, and leaves the map when
// nothing is left.
func (m *Model) HelpRows(helpKey keybind.Binding, mode presentation.GlyphMode) [][2]string {
	keys := m.bindings(helpKey)
	var rows [][2]string
	for _, e := range keymap {
		key := e.keyText(keys, " / ", mode)
		if key == "" {
			continue
		}
		rows = append(rows, [2]string{key, e.long(keys)})
	}
	return rows
}
