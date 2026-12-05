package review

import (
	"fmt"
	"path/filepath"
	"strings"

	git "github.com/YoanWai/agent-manager/internal/git/value"
	"github.com/YoanWai/agent-manager/internal/keybind"
	"github.com/YoanWai/agent-manager/internal/ui/presentation"
)

// entry is one footer pair. It names a group of actions together, the way
// the footer folds a pair of opposite moves into one, and draws the keys
// each action is bound to. The ? map lists each action on its own row.
type entry struct {
	Actions []string
	// Footer is the pair's footer label, computed from the review's state.
	// "" leaves it out of this frame's footer, for a key the scope in view
	// does not answer.
	Footer func(*Model) string
	// Words name each action on its own, for the footer to unfold a group
	// when one of its actions has no key.
	Words []string
	// Move puts the pair in the quiet Move tier instead of Review.
	Move bool
	// Shipped is how the footer draws the group's keys while each of its
	// actions holds its shipped keys, for a shorthand that joining the keys
	// would not reach.
	Shipped []KeySpan
}

// KeySpan is one piece of a footer pair's keys and the action a click on
// that piece runs; "" for the marks between keys.
type KeySpan struct {
	Text   string
	Action string
}

func label(text string) func(*Model) string { return func(*Model) string { return text } }

// keymap is every footer pair, in the order the footer and the ? map show
// them. The keys come from the review table.
var keymap = []entry{
	{Actions: []string{keybind.ReviewComment}, Footer: label("comment")},
	{Actions: []string{keybind.ReviewDiscard}, Footer: label("remove/handle")},
	{Actions: []string{keybind.ReviewSend}, Footer: sendLabel},
	{Actions: []string{keybind.ReviewReviewed}, Footer: label("reviewed")},
	{Actions: []string{keybind.ReviewMarkAll}, Footer: label("all reviewed")},
	{Actions: []string{keybind.ReviewScope}, Footer: func(m *Model) string { return "scope: " + m.scope.String() }},
	{Actions: []string{keybind.ReviewRepo}, Footer: repoLabel},
	{Actions: []string{keybind.ReviewBranch}, Footer: label("branch")},
	{Actions: []string{keybind.ReviewTarget}, Footer: label("target")},
	{Actions: []string{keybind.ReviewCommitPicker}, Footer: commitScopeLabel("commit")},
	{Actions: []string{keybind.ReviewOlderCommit, keybind.ReviewNewerCommit}, Footer: commitScopeLabel("older/newer"), Words: []string{"older", "newer"}},
	{Actions: []string{keybind.ReviewOldestCommit, keybind.ReviewNewestCommit}, Footer: commitScopeLabel("oldest/newest"), Words: []string{"oldest", "newest"}},
	{Actions: []string{keybind.ReviewLineUp, keybind.ReviewLineDown}, Move: true, Footer: label("scroll line"), Words: []string{"line up", "line down"},
		Shipped: []KeySpan{{"↑", keybind.ReviewLineUp}, {"↓", keybind.ReviewLineDown}, {"/", ""}, {"j", keybind.ReviewLineDown}, {"k", keybind.ReviewLineUp}}},
	{Actions: []string{keybind.ReviewHalfDown, keybind.ReviewHalfUp}, Move: true, Footer: label("half page"), Words: []string{"half down", "half up"}},
	{Actions: []string{keybind.ReviewPageUp, keybind.ReviewPageDown}, Move: true, Footer: label("page"), Words: []string{"page up", "page down"}},
	{Actions: []string{keybind.ReviewTop, keybind.ReviewBottom}, Move: true, Footer: label("top/bottom"), Words: []string{"top", "bottom"}},
	{Actions: []string{keybind.ReviewNextFile, keybind.ReviewPrevFile}, Move: true, Footer: label("file"), Words: []string{"next file", "prev file"},
		Shipped: []KeySpan{{"tab", keybind.ReviewNextFile}, {"/", ""}, {"J", keybind.ReviewNextFile}, {" ", ""}, {"K", keybind.ReviewPrevFile}, {"/", ""}, {"shift+tab", keybind.ReviewPrevFile}}},
	{Actions: []string{keybind.ReviewNextChange, keybind.ReviewPrevChange}, Move: true, Footer: label("change"), Words: []string{"next change", "prev change"}},
	{Actions: []string{keybind.ReviewLayout}, Move: true, Footer: label("layout")},
	{Actions: []string{keybind.ReviewCodeOnly}, Move: true, Footer: filterLabel},
	{Actions: []string{keybind.ReviewOpenFile}, Move: true, Footer: label("open file")},
	{Actions: []string{keybind.Help}, Move: true, Footer: label("keys")},
	{Actions: []string{keybind.ReviewClose}, Move: true, Footer: label("close")},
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

// bound reports whether every one of the entry's actions has a key, so the
// footer can fold the group into one pair.
func (e entry) bound(keys keybind.Table) bool {
	for _, action := range e.Actions {
		if len(keys.Binding(action).Keys()) == 0 {
			return false
		}
	}
	return true
}

// pairs is the entry as footer pairs: the group folded into one while
// every action has a key, otherwise one pair per action under its own
// word, a keyless one painted as a word a click still runs.
func (e entry) pairs(keys keybind.Table, text string, mode presentation.GlyphMode) []footerPair {
	if len(e.Actions) == 1 || e.bound(keys) {
		return []footerPair{{spans: e.spans(keys, e.Actions, mode), word: text, action: e.Actions[0]}}
	}
	pairs := make([]footerPair, 0, len(e.Actions))
	for i, action := range e.Actions {
		pairs = append(pairs, footerPair{spans: e.spans(keys, []string{action}, mode), word: e.Words[i], action: action})
	}
	return pairs
}

// footerPair is one footer pair: its keys in pieces, each running its own
// action, its word, and the action a click on the word runs.
type footerPair struct {
	spans  []KeySpan
	word   string
	action string
}

func (p footerPair) key() string {
	var text strings.Builder
	for _, span := range p.spans {
		text.WriteString(span.Text)
	}
	return text.String()
}

// spans is the keys of actions as the footer joins them with "/": the
// shipped shorthand while the whole group holds it, otherwise each key in
// turn. esc closes whatever the table says, so the close entry names it
// first.
func (e entry) spans(keys keybind.Table, actions []string, mode presentation.GlyphMode) []KeySpan {
	if len(actions) == len(e.Actions) && e.Shipped != nil && e.shipped(keys) {
		return navigationSpans(e.Shipped, mode)
	}
	var spans []KeySpan
	add := func(text, action string) {
		if len(spans) > 0 {
			spans = append(spans, KeySpan{Text: "/"})
		}
		spans = append(spans, KeySpan{Text: text, Action: action})
	}
	if actions[0] == keybind.ReviewClose {
		add("esc", keybind.ReviewClose)
	}
	advanced := mode.Effective() == presentation.GlyphModeAdvanced
	for _, action := range actions {
		for _, key := range keys.Binding(action).Keys() {
			add(keybind.Keys(key).Text("", advanced), action)
		}
	}
	return spans
}

// navigationSpans spells a shorthand's arrows the way the glyph mode does,
// keeping the "/" that mode puts between two arrows that touch.
func navigationSpans(spans []KeySpan, mode presentation.GlyphMode) []KeySpan {
	out := make([]KeySpan, 0, len(spans))
	for i, span := range spans {
		text := presentation.NavigationLabel(mode, span.Text)
		if i > 0 && text != span.Text && out[len(out)-1].Text != spans[i-1].Text {
			out = append(out, KeySpan{Text: "/"})
		}
		out = append(out, KeySpan{Text: text, Action: span.Action})
	}
	return out
}

// noComments is the send key's answer with no draft to send, naming the
// comment key while it has one.
func (m *Model) noComments() string {
	if keys := m.keys.Binding(keybind.ReviewComment).Keys(); len(keys) > 0 {
		return "no comments to send - press " + keys[0].Tea() + " on a line first"
	}
	return "no comments to send - add a line comment first"
}

func (m *Model) KeyBindings() keybind.Table { return m.keys }

// SetKeyBindings puts a saved review table to work from the next key.
func (m *Model) SetKeyBindings(keys keybind.Table) { m.keys = keys }

// controlHint names the action's first key before keyboard, or says mouse
// when the action has no key.
func (m *Model) controlHint(action string, mode presentation.GlyphMode, keyboard, mouse string) string {
	keys := m.keys.Binding(action).Keys()
	if len(keys) == 0 {
		return mouse
	}
	return keybind.Keys(keys[0]).Text("", mode.Effective() == presentation.GlyphModeAdvanced) + keyboard
}

// HelpRows are the ? map's rows, one per action in the footer's order,
// naming its current keys, or off for one the user turned off, with the
// action a click on each row runs. The map spells each key by name in
// either glyph mode, where the footer draws it, so a search for the name
// finds its row and a literal ↵ never reads as enter.
func (m *Model) HelpRows() ([][2]string, []string) {
	does := make(map[string]string, len(m.keys.Actions()))
	for _, action := range m.keys.Actions() {
		does[action.Name] = action.Does
	}
	var rows [][2]string
	var actions []string
	for _, e := range keymap {
		for _, action := range e.Actions {
			var names []string
			if action == keybind.ReviewClose {
				names = append(names, "esc")
			}
			if text := m.keys.Binding(action).Label(); text != "" {
				names = append(names, text)
			}
			key := strings.Join(names, " / ")
			if key == "" {
				key = "off"
			}
			rows = append(rows, [2]string{key, does[action]})
			actions = append(actions, action)
		}
	}
	return rows, actions
}

// pillKey is the header pill's key: the action's keys joined with "/", or
// none when it has none and the pill is a click alone.
func (m *Model) pillKey(action string, mode presentation.GlyphMode) string {
	return m.keys.Binding(action).Text("/", mode.Effective() == presentation.GlyphModeAdvanced)
}
