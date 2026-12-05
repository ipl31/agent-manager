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

func TestCompactReviewPagesReachDisabledActions(t *testing.T) {
	m := reviewModel(t)
	m.layout.width, m.layout.height = 40, 8
	keys := m.review.KeyBindings().
		With(keybind.Help, keybind.Binding{}).
		With(keybind.ReviewOpenFile, keybind.Binding{}).
		With(keybind.ReviewClose, keybind.Binding{}).
		With(keybind.ReviewMoreActions, bindingOf(t, "f9"))
	m.review.SetKeyBindings(keys)
	unseen := map[string]bool{keybind.Help: true, keybind.ReviewOpenFile: true, keybind.ReviewClose: true}
	openedHelp := false
	for page := 0; page < 32; page++ {
		frame := preparedView(m)
		var pager, help keyHit
		for _, hit := range m.layout.keyHits {
			if hit.Y == 0 {
				continue
			}
			delete(unseen, hit.Action)
			if hit.Action == keybind.Help {
				help = hit
			}
			if hit.Action == keybind.ReviewMoreActions {
				pager = hit
			}
		}
		if pager.Action == "" {
			t.Fatalf("no pager target in page %d:\n%s", page, frame)
		}
		if help.Action != "" && !openedHelp {
			m = leftClick(m, help.X0, help.Y)
			if !m.helpOpen() {
				t.Fatal("disabled Help did not open from the footer page")
			}
			openedHelp = true
			m.handleKey(namedKey(tea.KeyEsc))
			preparedView(m)
		}
		if openedHelp && len(unseen) == 0 {
			return
		}
		if page == 0 {
			start := m.layout.reviewFooterStart
			if !strings.Contains(ansi.Strip(frame), "f9 more actions") {
				t.Fatal("footer did not name the remapped key")
			}
			m.handleDiffKey(tea.KeyMsg{Type: tea.KeyRight, Alt: true})
			if m.layout.reviewFooterStart != start {
				t.Fatal("old pager key still advances the footer")
			}
			m.handleDiffKey(namedKey(tea.KeyF9))
			if m.layout.reviewFooterStart == start {
				t.Fatal("remapped pager key did not advance the footer")
			}
			m.review.SetKeyBindings(keys.With(keybind.ReviewMoreActions, keybind.Binding{}))
			disabled := m.layout.reviewFooterStart
			m.handleDiffKey(namedKey(tea.KeyF9))
			if m.layout.reviewFooterStart != disabled {
				t.Fatal("disabled pager key still advances the footer")
			}
		} else {
			m = leftClick(m, pager.X0, pager.Y)
		}
	}
	t.Fatalf("unreachable review actions: %v", unseen)
}
