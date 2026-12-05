package ui

import (
	"strings"
	"testing"

	"github.com/YoanWai/agent-manager/internal/keybind"
	uihelp "github.com/YoanWai/agent-manager/internal/ui/help"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func TestReviewUsesConfiguredHelpBinding(t *testing.T) {
	m := reviewModel(t)
	m.services.listKeys = m.services.listKeys.With(keybind.Help, bindingOf(t, "z"))
	m.review.SetKeyBindings(m.review.KeyBindings().With(keybind.Help, bindingOf(t, "H")))
	m.handleDiffKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("?")})
	if m.helpOpen() || m.base != baseReview {
		t.Fatal("old Help alias still opens Help")
	}
	m.handleDiffKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("H")})
	if !m.helpOpen() {
		t.Fatal("configured Help key does not open Help")
	}
	m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("H")})
	if m.helpOpen() || m.base != baseReview {
		t.Fatal("configured Help key does not return to Review")
	}
	footer := strings.Join(strings.Fields(ansi.Strip(m.viewDiffFooter())), " ")
	if !strings.Contains(footer, "H keys") || strings.Contains(footer, "? keys") {
		t.Fatalf("footer=%q", footer)
	}
	m.review.SetKeyBindings(m.review.KeyBindings().With(keybind.Help, keybind.Binding{}))
	for _, key := range []string{"?", "H", "z"} {
		m.handleDiffKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(key)})
		if m.helpOpen() || m.base != baseReview {
			t.Fatalf("disabled Help opens via %s", key)
		}
	}
	if footer = strings.Join(strings.Fields(ansi.Strip(m.viewDiffFooter())), " "); strings.Contains(footer, "H keys") || strings.Contains(footer, "? keys") {
		t.Fatalf("disabled Help footer=%q", footer)
	}
}

func TestReviewHelpClickWhenKeyboardBindingIsOff(t *testing.T) {
	m := reviewModel(t)
	m.review.SetKeyBindings(m.review.KeyBindings().With(keybind.Help, keybind.Binding{}))
	preparedView(m)
	for _, painted := range m.layout.keyHits {
		if painted.Action == keybind.Help {
			m = leftClick(m, painted.X0, painted.Y)
			if !m.helpOpen() {
				t.Fatal("click did not open Help")
			}
			return
		}
	}
	t.Fatal("disabled Help is missing its mouse control")
}

func (m *Model) helpOpen() bool {
	_, ok := surfaceOf[*uihelp.Surface](m)
	return ok
}

func TestRemappedReviewLayoutUsesTheSameKeyboardAndMouseAction(t *testing.T) {
	m := reviewModel(t)
	m.review.SetKeyBindings(m.review.KeyBindings().With(keybind.ReviewLayout, bindingOf(t, "f8", "alt+l")))
	before := m.review.Snapshot().SideBySide
	m.handleDiffKey(runeKey("u"))
	if m.review.Snapshot().SideBySide != before {
		t.Fatal("old layout key still works")
	}
	m.handleDiffKey(namedKey(tea.KeyF8))
	if m.review.Snapshot().SideBySide == before {
		t.Fatal("F8 did not switch layout")
	}
	header := ansi.Strip(strings.Split(preparedView(m), "\n")[0])
	col := strings.Index(header, "f8/alt+l")
	if col < 0 {
		t.Fatalf("header has no layout aliases: %s", header)
	}
	m = leftClick(m, ansi.StringWidth(header[:col]), 0)
	if m.review.Snapshot().SideBySide != before {
		t.Fatal("click did not switch layout back")
	}
}
