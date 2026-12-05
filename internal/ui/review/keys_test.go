package review_test

import (
	"testing"

	"github.com/YoanWai/agent-manager/internal/keybind"
	"github.com/YoanWai/agent-manager/internal/ui/review"
	tea "github.com/charmbracelet/bubbletea"
)

func TestConfiguredHelpKeepsDraftAndConfirmationPriority(t *testing.T) {
	model, _ := loadedReview(t)
	parsedKey, err := keybind.Parse("H")
	binding := keybind.Keys(parsedKey)
	if err != nil {
		t.Fatal(err)
	}
	model.SetKeyBindings(keybind.DefaultReview().With(keybind.Help, binding))
	ctx := review.KeyContext{CodeHeight: 10}
	if !model.OpenAnnotation() {
		t.Fatal("annotation did not open")
	}
	key := tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("H")}
	if result := model.Key(key, ctx); result.Navigation != review.NavigationNone || model.AnnotationValue() != "H" {
		t.Fatalf("draft result=%+v text=%q", result, model.AnnotationValue())
	}
	model.Key(tea.KeyMsg{Type: tea.KeyEsc}, ctx)
	model.SetSendConfirm(true)
	if result := model.Key(key, ctx); result.Navigation != review.NavigationNone {
		t.Fatalf("confirm opened Help: %+v", result)
	}
	model.SetSendConfirm(false)
	if result := model.Key(key, ctx); result.Navigation != review.NavigationHelp {
		t.Fatalf("Help=%+v", result)
	}
}

func TestNonconflictingHelpAliasesAndIdleEnter(t *testing.T) {
	for _, test := range []struct {
		spec string
		msg  tea.KeyMsg
	}{
		{"H", tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'H'}}},
		{"f2", tea.KeyMsg{Type: tea.KeyF2}},
		{"enter", tea.KeyMsg{Type: tea.KeyEnter}},
	} {
		t.Run(test.spec, func(t *testing.T) {
			model, _ := loadedReview(t)
			parsed, err := keybind.Parse(test.spec)
			if err != nil {
				t.Fatal(err)
			}
			model.SetKeyBindings(keybind.DefaultReview().With(keybind.Help, keybind.Keys(parsed)))
			if result := model.Key(test.msg, review.KeyContext{}); result.Navigation != review.NavigationHelp {
				t.Fatalf("Help: %+v", result)
			}
			model.SetSendConfirm(true)
			if result := model.Key(test.msg, review.KeyContext{}); result.Navigation == review.NavigationHelp {
				t.Fatal("Help stole send confirmation")
			}
		})
	}
}

// The spellings a terminal has for one key reach the action its table
// name holds.
func TestTerminalSpellingsReachTheirActions(t *testing.T) {
	for _, test := range []struct {
		name string
		msg  tea.KeyMsg
	}{
		{"space", tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}}},
		{"pgdown", tea.KeyMsg{Type: tea.KeyPgDown}},
		{"shift+n", tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'N'}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			model, _ := loadedReview(t)
			if result := model.Key(test.msg, review.KeyContext{CodeHeight: 10, PersistenceAvailable: true}); !result.Consumed {
				t.Fatalf("%s was not consumed: %+v", test.name, result)
			}
		})
	}
}
