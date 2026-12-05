package review

import (
	"maps"
	"strings"
	"testing"

	git "github.com/YoanWai/agent-manager/internal/git/value"
	"github.com/YoanWai/agent-manager/internal/keybind"
	"github.com/YoanWai/agent-manager/internal/ui/presentation"
	tea "github.com/charmbracelet/bubbletea"
)

func TestEveryReviewActionIsHandledAndAdvertised(t *testing.T) {
	m := New(false)
	mode := presentation.DefaultGlyphMode
	shown := map[string]string{}
	for _, scope := range []git.Scope{git.ScopeUncommitted, git.ScopeCommit} {
		m.scope = scope
		for _, section := range m.Legend(mode) {
			for i, id := range section.Actions {
				if id != "" {
					shown[id] = section.Pairs[i][0]
				}
			}
		}
	}
	shown[keybind.ReviewMoreActions] = m.Pager(mode, false)[0]
	help := maps.Collect(func(yield func(string, string) bool) {
		for _, row := range m.HelpRows(mode) {
			if !yield(row[1], row[0]) {
				return
			}
		}
	})
	for _, action := range m.KeyBindings().Actions() {
		t.Run(action.Name, func(t *testing.T) {
			m := New(false)
			if !m.RunAction(action.Name, KeyContext{}).Consumed {
				t.Fatal("action has no dispatcher")
			}
			if want := m.keyLabel(action.Name, "/", mode); shown[action.Name] != want {
				t.Errorf("footer = %q, want %q", shown[action.Name], want)
			}
			if want := m.keyLabel(action.Name, " / ", mode); help[action.Does] != want {
				t.Errorf("help = %q, want %q", help[action.Does], want)
			}
		})
	}
}

func TestReviewRemapDispatchAndHints(t *testing.T) {
	m := New(false)
	var layout keybind.Binding
	if err := layout.UnmarshalTOML([]any{"shift+x", "pgdown"}); err != nil {
		t.Fatal(err)
	}
	keys, err := keybind.ReviewTable(map[string]keybind.Binding{
		keybind.ReviewLayout: layout,
		keybind.ReviewClose:  {},
	})
	if err != nil {
		t.Fatal(err)
	}
	m.SetKeyBindings(keys)
	ctx := KeyContext{CodeHeight: 10}
	for _, msg := range []tea.KeyMsg{{Type: tea.KeyRunes, Runes: []rune{'X'}}, {Type: tea.KeyPgDown}} {
		before := m.Snapshot().SideBySide
		if got := m.Key(msg, ctx); !got.Consumed || before == m.Snapshot().SideBySide {
			t.Errorf("%s did not toggle layout: %+v", msg, got)
		}
	}
	for _, r := range "uqz" {
		if result := m.Key(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}}, ctx); result.Consumed {
			t.Errorf("unbound %c consumed: %+v", r, result)
		}
	}
	if result := m.Key(tea.KeyMsg{Type: tea.KeyEsc}, ctx); result.Navigation != NavigationExit {
		t.Errorf("escape = %+v, want exit", result)
	}
	for _, row := range m.HelpRows(presentation.DefaultGlyphMode) {
		if strings.Contains(row[1], "layout") && row[0] != "X / pgdn" {
			t.Errorf("layout help = %v", row)
		}
		if row[1] == "move a page down" && row[0] != "off" {
			t.Errorf("displaced key help = %v", row)
		}
	}
}

func TestPagerHelpUsesItsActiveBinding(t *testing.T) {
	m := New(false)
	base := m.KeyBindings()
	mode := presentation.DefaultGlyphMode
	var remapped keybind.Binding
	if err := remapped.UnmarshalTOML([]any{"f9", "p"}); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		binding      keybind.Binding
		footer, help string
	}{
		{base.Binding(keybind.ReviewMoreActions), "alt+right", "alt+right"},
		{remapped, "f9", "f9 / p"},
		{keybind.Binding{}, "", "off"},
	} {
		m.SetKeyBindings(base.With(keybind.ReviewMoreActions, tt.binding))
		if got := m.Pager(mode, false); got != [2]string{tt.footer, "more actions"} {
			t.Fatalf("pager = %v, want %q", got, tt.footer)
		}
		found := false
		for _, row := range m.HelpRows(mode) {
			if strings.HasPrefix(row[1], "show the next page of footer actions") {
				found = true
				if row[0] != tt.help {
					t.Errorf("help = %q, want %q", row[0], tt.help)
				}
			}
		}
		if !found {
			t.Fatal("missing pager in Help")
		}
	}
}
