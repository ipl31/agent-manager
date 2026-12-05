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
// written out by hand, with the keys pair leading the Move tier.
func TestLegendReadsTheKeymap(t *testing.T) {
	m := New(false)
	want := []LegendSection{
		{Title: "Review", Pairs: [][2]string{
			{"c", "comment"}, {"d", "remove/handle"}, {"C", "send"}, {"space", "reviewed"}, {"A", "all reviewed"},
			{"s", "scope: " + m.scope.String()}, {"r", "repo"}, {"b", "branch"}, {"B", "target"},
		}},
		{Title: "Move", Quiet: true, Pairs: [][2]string{
			{"?", "keys"}, {"↑↓/jk", "scroll line"}, {"ctrl+d/ctrl+u", "half page"}, {"pgup/pgdn", "page"},
			{"g/G", "top/bottom"}, {"tab/J K/shift+tab", "file"}, {"n/N", "change"},
			{"u", "layout"}, {"f", "code only"}, {"o/f3", "open file"},
			{"esc/q", "close"}, {"ctrl+c", "quit"},
		}},
	}
	got := m.Legend(presentation.DefaultGlyphMode)
	for i := range got {
		got[i].Actions, got[i].Spans = nil, nil
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("legend =\n%v\nwant\n%v", got, want)
	}
}

// The commit keys join the footer only while the commit scope is in view.
func TestLegendNamesTheCommitKeysInTheCommitScope(t *testing.T) {
	m := New(false)
	m.scope = git.ScopeCommit
	review := m.Legend(presentation.DefaultGlyphMode)[0].Pairs
	want := [][2]string{{"L", "commit"}, {"[/]", "older/newer"}, {"{/}", "oldest/newest"}}
	if got := review[len(review)-len(want):]; !reflect.DeepEqual(got, want) {
		t.Fatalf("commit scope legend ends %v, want %v", got, want)
	}
}

// footerTargets is every action a click on the footer runs: each pair's
// own action and each of its keys'.
func footerTargets(m Model) map[string]bool {
	targets := map[string]bool{}
	for _, section := range m.Legend(presentation.DefaultGlyphMode) {
		for i := range section.Pairs {
			targets[section.Actions[i]] = true
			for _, span := range section.Spans[i] {
				targets[span.Action] = true
			}
		}
	}
	return targets
}

// Every action in the table has an entry and a dispatcher, and the footer
// gives it a click of its own, with its keys or with any one of them off.
func TestEveryActionIsNamedHandledAndClickable(t *testing.T) {
	for _, action := range keybind.DefaultReview().Actions() {
		if result := (&Model{}).run(action.Name, KeyContext{CodeHeight: 10}); !result.Consumed {
			t.Errorf("run does not handle %s", action.Name)
		}
		for _, off := range keybind.DefaultReview().Actions() {
			m := New(false)
			m.scope = git.ScopeCommit
			m.SetKeyBindings(keybind.DefaultReview().With(off.Name, keybind.Binding{}))
			if !footerTargets(m)[action.Name] {
				t.Errorf("with %s off, no footer click runs %s", off.Name, action.Name)
			}
		}
	}
}

// Each key a folded pair names is its own click, running the key's action.
func TestFoldedPairKeysRunTheirActions(t *testing.T) {
	m := New(false)
	got := map[string][]KeySpan{}
	for _, section := range m.Legend(presentation.DefaultGlyphMode) {
		for i, pair := range section.Pairs {
			got[pair[1]] = section.Spans[i]
		}
	}
	for word, want := range map[string][]KeySpan{
		"change":      {{"n", keybind.ReviewNextChange}, {"/", ""}, {"N", keybind.ReviewPrevChange}},
		"scroll line": {{"↑", keybind.ReviewLineUp}, {"↓", keybind.ReviewLineDown}, {"/", ""}, {"j", keybind.ReviewLineDown}, {"k", keybind.ReviewLineUp}},
		"close":       {{"esc", keybind.ReviewClose}, {"/", ""}, {"q", keybind.ReviewClose}},
	} {
		if !reflect.DeepEqual(got[word], want) {
			t.Errorf("%s spans = %v, want %v", word, got[word], want)
		}
	}
	basic := map[string]string{}
	for _, section := range m.Legend(presentation.GlyphModeBasic) {
		for _, pair := range section.Pairs {
			basic[pair[1]] = pair[0]
		}
	}
	if basic["scroll line"] != "up/down/jk" {
		t.Errorf("basic scroll line = %q", basic["scroll line"])
	}
}

// A group with an action turned off unfolds: each action keeps a pair under
// its own word, the keyless one a word a click runs.
func TestAGroupWithAnActionOffUnfolds(t *testing.T) {
	m := New(false)
	m.SetKeyBindings(keybind.DefaultReview().With(keybind.ReviewPrevChange, keybind.Binding{}))
	move := m.Legend(presentation.DefaultGlyphMode)[1]
	found := 0
	for i, pair := range move.Pairs {
		switch pair {
		case [2]string{"n", "next change"}:
			found++
			if move.Actions[i] != keybind.ReviewNextChange {
				t.Errorf("next change runs %q", move.Actions[i])
			}
		case [2]string{"", "prev change"}:
			found++
			if move.Actions[i] != keybind.ReviewPrevChange {
				t.Errorf("prev change runs %q", move.Actions[i])
			}
		case [2]string{"n/N", "change"}, [2]string{"n", "change"}:
			t.Errorf("the group stayed folded: %v", pair)
		}
	}
	if found != 2 {
		t.Fatalf("move tier = %v", move.Pairs)
	}
}

// A key no binding claims is left to root, unconsumed.
func TestUnboundKeyIsNotConsumed(t *testing.T) {
	m := New(false)
	if result := m.Key(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("z")}, KeyContext{CodeHeight: 10}); result.Consumed {
		t.Fatalf("z was consumed: %+v", result)
	}
	if result := m.Key(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("?")}, KeyContext{CodeHeight: 10}); result.Navigation != NavigationHelp {
		t.Fatalf("? = %+v", result)
	}
}

// The ? map lists each action on its own row, in the footer's order, and a
// click on a row runs its action.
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
		{"[", "older commit"},
		{"]", "newer commit"},
		{"{", "oldest commit"},
		{"}", "newest commit"},
		{"up / k", "move a line up"},
		{"down / j", "move a line down"},
		{"ctrl+d", "move half a page down"},
		{"ctrl+u", "move half a page up"},
		{"pgup", "move a page up"},
		{"pgdn", "move a page down"},
		{"g", "top of the file"},
		{"G", "bottom of the file"},
		{"tab / J", "next file"},
		{"shift+tab / K", "previous file"},
		{"n", "next change"},
		{"N", "previous change"},
		{"u", "unified / split layout"},
		{"f", "code files only (hides images, assets, lock files)"},
		{"o / f3", "open the current file in your editor"},
		{"?", "this key map"},
		{"esc / q", "close the review"},
	}
	m := New(false)
	rows, actions := m.HelpRows()
	if !reflect.DeepEqual(rows, want) {
		t.Fatalf("help rows =\n%v\nwant\n%v", rows, want)
	}
	if len(actions) != len(rows) || actions[24] != keybind.ReviewNextChange || actions[25] != keybind.ReviewPrevChange {
		t.Fatalf("help row actions = %v", actions)
	}
}

// helpRow is the key the ? map names for the row that does does.
func helpRow(m Model, does string) string {
	rows, _ := m.HelpRows()
	for _, row := range rows {
		if row[1] == does {
			return row[0]
		}
	}
	return ""
}

// The footer draws a key as its glyph in Advanced mode, as the ? map never
// does: the map spells the name, so a search for it finds the row.
func TestHelpRowSpellsTheKeyTheFooterDraws(t *testing.T) {
	m := New(false)
	m.SetKeyBindings(keybind.DefaultReview().With(keybind.Help, keybind.Keys(mustKey(t, "backspace"))))
	for _, tc := range []struct {
		mode   presentation.GlyphMode
		footer string
	}{
		{presentation.GlyphModeAdvanced, "⌫"},
		{presentation.GlyphModeBasic, "backspace"},
	} {
		footer := ""
		for _, section := range m.Legend(tc.mode) {
			for _, pair := range section.Pairs {
				if pair[1] == "keys" {
					footer = pair[0]
				}
			}
		}
		if help := helpRow(m, "this key map"); help != "backspace" || footer != tc.footer {
			t.Errorf("%s: help row %q, footer %q; want backspace, %q", tc.mode, help, footer, tc.footer)
		}
	}
}

func mustKey(t *testing.T, spec string) keybind.Key {
	t.Helper()
	key, err := keybind.Parse(spec)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

// The help row and pair follow the table's Help keys. Turned off, the row
// says so and the pair stays as a label a click runs.
func TestHelpRowNamesTheConfiguredKey(t *testing.T) {
	key, err := keybind.Parse("H")
	if err != nil {
		t.Fatal(err)
	}
	m := New(false)
	for _, tc := range []struct {
		binding      keybind.Binding
		help, footer string
	}{
		{keybind.Keys(key), "H", "H"},
		{keybind.Binding{}, "off", ""},
	} {
		m.SetKeyBindings(keybind.DefaultReview().With(keybind.Help, tc.binding))
		if got := helpRow(m, "this key map"); got != tc.help {
			t.Fatalf("help row key = %q, want %q", got, tc.help)
		}
		found := false
		for _, section := range m.Legend(presentation.DefaultGlyphMode) {
			for i, pair := range section.Pairs {
				if pair[1] == "keys" {
					found = true
					if pair[0] != tc.footer || section.Actions[i] != keybind.Help {
						t.Fatalf("footer pair = %v runs %q, want %q runs help", pair, section.Actions[i], tc.footer)
					}
				}
			}
		}
		if !found {
			t.Fatal("the footer lost its keys pair")
		}
	}
}

// A remapped key runs its action, the old key is free, esc still closes,
// and the footer, the ? map and the header name the new keys.
func TestReviewRemapDispatchAndLabels(t *testing.T) {
	m := New(false)
	var layout keybind.Binding
	if err := layout.UnmarshalTOML([]any{"shift+x", "f8"}); err != nil {
		t.Fatal(err)
	}
	keys, err := keybind.ReviewTable(map[string]keybind.Binding{keybind.ReviewLayout: layout, keybind.ReviewClose: {}, keybind.ReviewLineDown: {}})
	if err != nil {
		t.Fatal(err)
	}
	m.SetKeyBindings(keys)
	ctx := KeyContext{CodeHeight: 10}
	for _, msg := range []tea.KeyMsg{{Type: tea.KeyRunes, Runes: []rune{'X'}}, {Type: tea.KeyF8}} {
		before := m.Snapshot().SideBySide
		if got := m.Key(msg, ctx); !got.Consumed || before == m.Snapshot().SideBySide {
			t.Errorf("%s did not toggle layout: %+v", msg, got)
		}
	}
	for _, r := range "uqj" {
		if result := m.Key(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}}, ctx); result.Consumed {
			t.Errorf("unbound %c consumed: %+v", r, result)
		}
	}
	if result := m.Key(tea.KeyMsg{Type: tea.KeyEsc}, ctx); result.Navigation != NavigationExit {
		t.Errorf("esc = %+v, want exit", result)
	}
	pairs := map[string]string{}
	for _, section := range m.Legend(presentation.DefaultGlyphMode) {
		for _, pair := range section.Pairs {
			pairs[pair[1]] = pair[0]
		}
	}
	if pairs["layout"] != "X/f8" || pairs["close"] != "esc" || pairs["line up"] != "↑/k" || pairs["line down"] != "" {
		t.Errorf("footer = %v", pairs)
	}
	if helpRow(m, "unified / split layout") != "X / f8" || helpRow(m, "close the review") != "esc" ||
		helpRow(m, "move a line up") != "up / k" || helpRow(m, "move a line down") != "off" {
		t.Errorf("help names the remapped keys wrong")
	}
}

// A footer entry whose actions all lost their keys keeps a pair per action
// as a label a click runs.
func TestUnboundEntryKeepsItsClick(t *testing.T) {
	m := New(false)
	m.SetKeyBindings(keybind.DefaultReview().With(keybind.ReviewTop, keybind.Binding{}).With(keybind.ReviewBottom, keybind.Binding{}))
	runs := map[string]string{}
	for _, section := range m.Legend(presentation.DefaultGlyphMode) {
		for i, pair := range section.Pairs {
			if pair[0] == "" {
				runs[pair[1]] = section.Actions[i]
			}
		}
	}
	if runs["top"] != keybind.ReviewTop || runs["bottom"] != keybind.ReviewBottom {
		t.Fatalf("keyless pairs run %v", runs)
	}
	if result := m.RunAction(keybind.ReviewTop, KeyContext{CodeHeight: 10}); !result.Consumed {
		t.Fatal("RunAction did not run an unbound action")
	}
}

// Sending with no draft names the comment key, or the way to comment
// without one.
func TestNoCommentsNamesTheCommentKey(t *testing.T) {
	m := New(false)
	if got := m.RunAction(keybind.ReviewSend, KeyContext{}).Error; got != "no comments to send - press c on a line first" {
		t.Fatalf("send = %q", got)
	}
	m.SetKeyBindings(keybind.DefaultReview().With(keybind.ReviewComment, keybind.Binding{}))
	if got := m.RunAction(keybind.ReviewSend, KeyContext{}).Error; got != "no comments to send - add a line comment first" {
		t.Fatalf("send with comment off = %q", got)
	}
}
