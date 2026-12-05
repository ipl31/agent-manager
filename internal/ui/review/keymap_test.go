package review

import (
	"reflect"
	"testing"

	git "github.com/YoanWai/agent-manager/internal/git/value"
	"github.com/YoanWai/agent-manager/internal/keybind"
	"github.com/YoanWai/agent-manager/internal/ui/presentation"
	tea "github.com/charmbracelet/bubbletea"
)

// The footer reads the keymap, so it still says what it said when it was
// written out by hand.
func TestLegendReadsTheKeymap(t *testing.T) {
	m := New(false)
	want := []LegendSection{
		{Title: "Review", Pairs: [][2]string{
			{"c", "comment"}, {"d", "remove/handle"}, {"C", "send"}, {"space", "reviewed"}, {"A", "all reviewed"},
			{"s", "scope: " + m.scope.String()}, {"r", "repo"}, {"b", "branch"}, {"B", "target"},
		}},
		{Title: "Move", Quiet: true, Pairs: [][2]string{
			{"↑↓/jk", "scroll line"}, {"ctrl+d/ctrl+u", "half page"}, {"pgup/pgdn", "page"},
			{"g/G", "top/bottom"}, {"tab/J K/shift+tab", "file"}, {"n/N", "change"},
			{"u", "layout"}, {"f", "code only"}, {"o/f3", "open file"}, {"?", "keys"},
			{"esc/q", "close"}, {"ctrl+c", "quit"},
		}},
	}
	got := m.Legend(defaultHelpKey(), presentation.DefaultGlyphMode)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("legend =\n%v\nwant\n%v", got, want)
	}
}

// The commit keys join the footer only while the commit scope is in view.
func TestLegendNamesTheCommitKeysInTheCommitScope(t *testing.T) {
	m := New(false)
	m.scope = git.ScopeCommit
	review := m.Legend(defaultHelpKey(), presentation.DefaultGlyphMode)[0].Pairs
	want := [][2]string{{"L", "commit"}, {"[/]", "older/newer"}, {"{/}", "oldest/newest"}}
	if got := review[len(review)-len(want):]; !reflect.DeepEqual(got, want) {
		t.Fatalf("commit scope legend ends %v, want %v", got, want)
	}
}

// Every action in the table has an entry and a dispatcher.
func TestEveryActionIsNamedAndHandled(t *testing.T) {
	named := map[string]bool{}
	for _, e := range keymap {
		for _, action := range e.Actions {
			named[action] = true
		}
	}
	for _, action := range keybind.DefaultReview().Actions() {
		if !named[action.Name] {
			t.Errorf("%s is in no footer pair", action.Name)
		}
		if result := (&Model{}).run(action.Name, KeyContext{CodeHeight: 10}); !result.Consumed {
			t.Errorf("run does not handle %s", action.Name)
		}
	}
}

// Every key a folded pair names still runs one of the pair's actions.
func TestFoldedPairKeysRunTheirActions(t *testing.T) {
	m := New(false)
	keys := m.bindings(defaultHelpKey())
	for _, e := range keymap {
		for _, action := range e.Actions {
			for _, key := range keys.Binding(action).Keys() {
				if got, _ := keys.ActionFor(key.Tea()); got != action {
					t.Errorf("%s runs %q, want %s", key, got, action)
				}
			}
		}
	}
}

// A key no binding claims is left to root, unconsumed.
func TestUnboundKeyIsNotConsumed(t *testing.T) {
	m := New(false)
	if result := m.Key(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("z")}, KeyContext{CodeHeight: 10}); result.Consumed {
		t.Fatalf("z was consumed: %+v", result)
	}
	if result := m.Key(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("?")}, KeyContext{CodeHeight: 10, HelpKey: defaultHelpKey()}); result.Navigation != NavigationHelp {
		t.Fatalf("? = %+v", result)
	}
}

// The ? map's review rows come from the keymap, in its order.
func TestHelpRowsReadTheKeymap(t *testing.T) {
	want := [][2]string{
		{"c", "comment on the line"},
		{"d", "remove a draft, or mark sent feedback handled / open"},
		{"C", "send drafts to the agent as the next review round"},
		{"space", "mark the file reviewed"},
		{"A", "mark every listed file reviewed, or clear them all"},
		{"s", "cycle the scope (uncommitted / vs target / commit / staged)"},
		{"r", "pick the repo when the session dir holds several"},
		{"b", "switch to another worktree, listed by branch"},
		{"B", "pick the target branch, bounding the branch diff and commit list"},
		{"L", "pick the commit the commit scope shows"},
		{"[ / ]", "older / newer commit"},
		{"{ / }", "oldest / newest commit"},
		{"↑↓ / jk", "move a line"},
		{"ctrl+d / ctrl+u", "half a page"},
		{"pgup / pgdn", "page"},
		{"g / G", "top / bottom of the file"},
		{"tab / shift+tab", "next / previous file (J / K too)"},
		{"n / N", "next / previous change"},
		{"u", "unified / split layout"},
		{"f", "code files only (hides images, assets, lock files)"},
		{"o / f3", "open the current file in your editor"},
		{"?", "this key map"},
		{"esc / q", "close the review"},
	}
	m := New(false)
	if got := m.HelpRows(defaultHelpKey(), presentation.DefaultGlyphMode); !reflect.DeepEqual(got, want) {
		t.Fatalf("help rows =\n%v\nwant\n%v", got, want)
	}
}

func defaultHelpKey() keybind.Binding { return keybind.DefaultList().Binding(keybind.Help) }

// The help row follows the configured key, less any key Review already
// answers to, and leaves the footer and the map when nothing is left.
func TestHelpRowNamesTheConfiguredKey(t *testing.T) {
	key, err := keybind.Parse("H")
	if err != nil {
		t.Fatal(err)
	}
	m := New(false)
	for _, tc := range []struct {
		binding keybind.Binding
		want    string
	}{
		{keybind.Keys(key), "H"},
		{keybind.Binding{}, ""},
	} {
		got := ""
		for _, row := range m.HelpRows(tc.binding, presentation.DefaultGlyphMode) {
			if row[1] == "this key map" {
				got = row[0]
			}
		}
		if got != tc.want {
			t.Fatalf("help row key = %q, want %q", got, tc.want)
		}
		got = ""
		for _, section := range m.Legend(tc.binding, presentation.DefaultGlyphMode) {
			for _, pair := range section.Pairs {
				if pair[1] == "keys" {
					got = pair[0]
				}
			}
		}
		if got != tc.want {
			t.Fatalf("footer key = %q, want %q", got, tc.want)
		}
	}
}

// The footer draws a help key as its glyph in Advanced mode, as the ? map
// never does: the map spells the name, so searching it for the key finds
// the row.
func TestHelpRowSpellsTheKeyTheFooterDraws(t *testing.T) {
	key, err := keybind.Parse("backspace")
	if err != nil {
		t.Fatal(err)
	}
	m := New(false)
	for _, tc := range []struct {
		mode         presentation.GlyphMode
		footer, help string
	}{
		{presentation.GlyphModeAdvanced, "⌫", "backspace"},
		{presentation.GlyphModeBasic, "backspace", "backspace"},
	} {
		help := ""
		for _, row := range m.HelpRows(keybind.Keys(key), tc.mode) {
			if row[1] == "this key map" {
				help = row[0]
			}
		}
		footer := ""
		for _, section := range m.Legend(keybind.Keys(key), tc.mode) {
			for _, pair := range section.Pairs {
				if pair[1] == "keys" {
					footer = pair[0]
				}
			}
		}
		if help != tc.help || footer != tc.footer {
			t.Errorf("%s: help row %q, footer %q; want %q, %q", tc.mode, help, footer, tc.help, tc.footer)
		}
	}
}

// A help key the user sets never takes a key the table gives another
// action, so adding an action to the table is all it takes to protect it.
func TestHelpKeyNeverTakesATableKey(t *testing.T) {
	m := New(false)
	for _, action := range m.keys.Actions() {
		if action.Name == keybind.Help {
			continue
		}
		for _, key := range m.keys.Binding(action.Name).Keys() {
			if got := m.bindings(keybind.Keys(key)).Binding(keybind.Help).Label(); got != "" {
				t.Errorf("help key %q kept although %s holds it", got, action.Name)
			}
		}
	}
}
