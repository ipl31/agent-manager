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

func (m *Model) helpOpen() bool {
	_, ok := surfaceOf[*uihelp.Surface](m)
	return ok
}
