package rail

import (
	"testing"

	"github.com/YoanWai/agent-manager/internal/keybind"
	tea "github.com/charmbracelet/bubbletea"
)

func keyCtx() KeyContext { return KeyContext{ListKeys: keybind.DefaultList(), EnterFocuses: true} }

// A list key the root acts on reaches it: dropping a consumed decision lost
// help, settings and new session.
func TestListKeyIntentReachesTheRoot(t *testing.T) {
	model := New(nil)
	model.Reconcile(Snapshot{Sessions: []Session{{ID: "a", Name: "a"}}})

	decision, consumed := model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("?")}, Frame{}, keyCtx())
	if !consumed || decision.Intent.Kind == NoAction {
		t.Fatalf("help key = %+v, consumed %v", decision.Intent, consumed)
	}
}

// A row action names what the root should open, and the key was consumed.
func TestRowActionLeavesAnIntent(t *testing.T) {
	model := New(nil)
	model.Reconcile(Snapshot{Groups: []string{"work"}, Sessions: []Session{{ID: "a", Name: "a", Group: "work"}}})

	decision, consumed := model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("r")}, Frame{}, keyCtx())
	if !consumed || decision.Intent.Kind != RenameAction {
		t.Fatalf("rename key = %+v, consumed %v", decision.Intent, consumed)
	}
}

func TestPreviewKeysRequestScrollWithoutMovingTheRail(t *testing.T) {
	model := New(nil)
	model.Reconcile(Snapshot{Sessions: []Session{{ID: "a", Name: "a"}}})
	start, _ := model.Selected()
	for key, step := range map[tea.KeyType]int{tea.KeyCtrlU: -1, tea.KeyCtrlD: 1} {
		decision, consumed := model.Update(tea.KeyMsg{Type: key}, Frame{}, keyCtx())
		if !consumed || decision.PreviewStep != step || decision.SelectionChanged {
			t.Fatalf("%v produced %+v, consumed %v", key, decision, consumed)
		}
		if selected, _ := model.Selected(); selected != start {
			t.Fatalf("%v moved selection from %+v to %+v", key, start, selected)
		}
	}
}
