package ui

import (
	"strings"
	"testing"

	"github.com/YoanWai/agent-manager/internal/keybind"
	uihelp "github.com/YoanWai/agent-manager/internal/ui/help"
	"github.com/YoanWai/agent-manager/internal/ui/presentation"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// Review's Help is its own: the list's Help key does nothing there, and a
// Help turned off leaves the footer pair as a click.
func TestReviewUsesConfiguredHelpBinding(t *testing.T) {
	m := reviewModel(t)
	m.services.listKeys = m.services.listKeys.With(keybind.Help, bindingOf(t, "z"))
	m.review.SetKeyBindings(m.review.KeyBindings().With(keybind.Help, bindingOf(t, "H")))
	for _, key := range []string{"?", "z"} {
		m.handleDiffKey(runeKey(key))
		if m.helpOpen() || m.base != baseReview {
			t.Fatalf("%s opened Review's Help", key)
		}
	}
	m.handleDiffKey(runeKey("H"))
	if !m.helpOpen() {
		t.Fatal("configured Help key does not open Help")
	}
	m.handleKey(runeKey("H"))
	if m.helpOpen() || m.base != baseReview {
		t.Fatal("configured Help key does not return to Review")
	}
	footer := strings.Join(strings.Fields(ansi.Strip(m.viewDiffFooter())), " ")
	if !strings.Contains(footer, "H keys") || strings.Contains(footer, "? keys") {
		t.Fatalf("footer=%q", footer)
	}
	m.review.SetKeyBindings(m.review.KeyBindings().With(keybind.Help, keybind.Binding{}))
	for _, key := range []string{"?", "H", "z"} {
		m.handleDiffKey(runeKey(key))
		if m.helpOpen() || m.base != baseReview {
			t.Fatalf("disabled Help opens via %s", key)
		}
	}
	footer = strings.Join(strings.Fields(ansi.Strip(m.viewDiffFooter())), " ")
	if strings.Contains(footer, "H keys") || strings.Contains(footer, "? keys") || !strings.Contains(footer, "keys") {
		t.Fatalf("disabled Help footer=%q", footer)
	}
	m = clickLabel(t, m, "keys")
	if !m.helpOpen() {
		t.Fatal("a click on the unbound keys pair did not open Help")
	}
}

// The Review key map lists Review's keys and closes on Review's Help keys.
func TestReviewHelpCardFollowsTheReviewTable(t *testing.T) {
	m := reviewModel(t)
	m.review.SetKeyBindings(m.review.KeyBindings().With(keybind.Help, bindingOf(t, "H", "f2")).With(keybind.ReviewBranch, bindingOf(t, "x")))
	m.handleDiffKey(runeKey("H"))
	if !m.helpOpen() {
		t.Fatal("H did not open Help")
	}
	content := helpSurfaceOf(m).State().Content(uihelp.ContextFor(helpHost{m}, 100))
	body := strings.Join(strings.Fields(ansi.Strip(strings.Join(content.Lines, "\n"))), " ")
	if !strings.Contains(body, "H / f2 this key map") || !strings.Contains(body, "x switch to another worktree") {
		t.Fatalf("Review catalog: %s", body)
	}
	closeHint := ""
	for _, pair := range content.Hints {
		if pair[1] == "close" {
			closeHint = pair[0]
		}
	}
	if !strings.Contains(closeHint, "H") || !strings.Contains(closeHint, "f2") {
		t.Fatalf("modal close keys = %q", closeHint)
	}
	m.handleKey(namedKey(tea.KeyF2))
	if m.helpOpen() || m.base != baseReview {
		t.Fatal("f2 did not close Help")
	}
}

// A remapped key and its header pill run the same action, and the old key
// is free.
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
		t.Fatalf("header has no layout keys: %s", header)
	}
	m = leftClick(m, ansi.StringWidth(header[:col]), 0)
	if m.review.Snapshot().SideBySide != before {
		t.Fatal("click did not switch layout back")
	}
}

// A key bound to the literal ↵ character is named ↵ in the footer and the
// key map in both glyph modes, and that character runs it, not Enter.
func TestReviewNamesALiteralGlyphKeyAsTheKeyThatRunsIt(t *testing.T) {
	for _, mode := range []presentation.GlyphMode{presentation.GlyphModeBasic, presentation.GlyphModeAdvanced} {
		t.Run(string(mode), func(t *testing.T) {
			m := reviewModel(t)
			m.prefs.glyphMode = mode
			m.review.SetKeyBindings(m.review.KeyBindings().With(keybind.ReviewComment, bindingOf(t, "↵")))
			footer := strings.Join(strings.Fields(ansi.Strip(m.viewDiffFooter())), " ")
			if !strings.Contains(footer, "↵ comment") || strings.Contains(footer, "enter comment") {
				t.Fatalf("footer = %q", footer)
			}
			m.handleDiffKey(runeKey("?"))
			content := helpSurfaceOf(m).State().Content(uihelp.ContextFor(helpHost{m}, 100))
			body := strings.Join(strings.Fields(ansi.Strip(strings.Join(content.Lines, "\n"))), " ")
			if !strings.Contains(body, "↵ comment on the line") || strings.Contains(body, "enter comment") {
				t.Fatalf("Review catalog: %s", body)
			}
			m.handleKey(runeKey("?"))
			m.handleDiffKey(namedKey(tea.KeyEnter))
			if footer := ansi.Strip(m.viewDiffFooter()); strings.Contains(footer, "save") {
				t.Fatalf("Enter opened the comment: %q", footer)
			}
			m.handleDiffKey(runeKey("↵"))
			if footer := ansi.Strip(m.viewDiffFooter()); !strings.Contains(footer, "save") {
				t.Fatalf("↵ did not open the comment: %q", footer)
			}
		})
	}
}

// The key map's close hint names Review's Help keys once spelled: a literal
// ↵ stays ↵ in both glyph modes, Enter leaves the card open, and the hint
// still closes it on a click.
func TestReviewHelpCloseHintNamesALiteralGlyphKey(t *testing.T) {
	for _, tc := range []struct {
		mode presentation.GlyphMode
		hint string
	}{
		{presentation.GlyphModeBasic, "esc/q/↵/backspace close"},
		{presentation.GlyphModeAdvanced, "esc/q/↵/⌫ close"},
	} {
		t.Run(string(tc.mode), func(t *testing.T) {
			m := reviewModel(t)
			m.prefs.glyphMode = tc.mode
			m.review.SetKeyBindings(m.review.KeyBindings().With(keybind.Help, bindingOf(t, "↵", "backspace")))
			m.handleDiffKey(runeKey("↵"))
			if !m.helpOpen() {
				t.Fatal("↵ did not open Help")
			}
			view := ansi.Strip(preparedView(m))
			if !strings.Contains(view, tc.hint) || strings.Contains(view, "enter") {
				t.Fatalf("close hint should read %q:\n%s", tc.hint, view)
			}
			m.handleKey(namedKey(tea.KeyEnter))
			if !m.helpOpen() {
				t.Fatal("Enter closed Help, which only a literal ↵ is bound to")
			}
			m = clickLabel(t, m, "close")
			if m.helpOpen() || m.base != baseReview {
				t.Fatal("a click on the close hint did not return to Review")
			}
			m.handleDiffKey(runeKey("↵"))
			m.handleKey(runeKey("↵"))
			if m.helpOpen() || m.base != baseReview {
				t.Fatal("a literal ↵ did not close Help")
			}
		})
	}
}

func (m *Model) helpOpen() bool {
	_, ok := surfaceOf[*uihelp.Surface](m)
	return ok
}

// Help bound to a literal arrow names it in the close hint, and the hint
// still closes the card on a click: the arrow is the user's key, not
// navigation, so it does not turn the hint into a scroll control.
func TestReviewHelpCloseHintClicksWithALiteralArrowKey(t *testing.T) {
	for _, arrow := range []string{"↑", "↓"} {
		for _, mode := range []presentation.GlyphMode{presentation.GlyphModeBasic, presentation.GlyphModeAdvanced} {
			t.Run(arrow+"/"+string(mode), func(t *testing.T) {
				m := reviewModel(t)
				m.layout.width, m.layout.height = 80, 24
				m.prefs.glyphMode = mode
				m.review.SetKeyBindings(m.review.KeyBindings().With(keybind.Help, bindingOf(t, arrow)))
				m.handleDiffKey(runeKey(arrow))
				if !m.helpOpen() {
					t.Fatalf("a literal %s did not open Help", arrow)
				}
				if hint := "esc/q/" + arrow + " close"; !strings.Contains(ansi.Strip(preparedView(m)), hint) {
					t.Fatalf("close hint should read %q:\n%s", hint, ansi.Strip(preparedView(m)))
				}
				m = clickLabel(t, m, "close")
				if m.helpOpen() || m.base != baseReview {
					t.Fatal("a click on the close hint did not return to Review")
				}
				m.handleDiffKey(runeKey(arrow))
				m.handleKey(runeKey(arrow))
				if m.helpOpen() || m.base != baseReview {
					t.Fatalf("a literal %s did not close Help", arrow)
				}
			})
		}
	}
}
