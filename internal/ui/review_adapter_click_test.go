package ui

import (
	"strings"
	"testing"

	"github.com/YoanWai/agent-manager/internal/keybind"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func headerHit(t *testing.T, m *Model, action string) keyHit {
	t.Helper()
	preparedView(m)
	for _, hit := range m.layout.keyHits {
		if hit.Y == 0 && hit.Action == action {
			return hit
		}
	}
	t.Fatalf("header paints no %s control: %+v", action, m.layout.keyHits)
	return keyHit{}
}

// A header pill runs its action, as its key does.
func TestReviewHeaderPillRunsItsAction(t *testing.T) {
	m := reviewModel(t)
	before := m.review.Snapshot().SideBySide
	hit := headerHit(t, m, keybind.ReviewLayout)
	m = leftClick(m, hit.X0, hit.Y)
	if m.review.Snapshot().SideBySide == before {
		t.Fatal("a click on the layout pill did not switch the layout")
	}
	scope := m.review.Scope()
	hit = headerHit(t, m, keybind.ReviewScope)
	m = leftClick(m, hit.X0, hit.Y)
	m.drainEffects(t)
	if m.review.Scope() == scope {
		t.Fatal("a click on the scope pill did not cycle the scope")
	}
}

// A draft keeps the input: a pill clicked while a comment is open neither
// runs its action nor types its key into the draft.
func TestReviewHeaderPillWaitsForAnOpenDraft(t *testing.T) {
	m := reviewModel(t)
	hit := headerHit(t, m, keybind.ReviewLayout)
	m.handleDiffKey(runeKey("c"))
	if !m.review.Snapshot().Annotating {
		t.Fatal("test setup: c did not open a draft")
	}
	before := m.review.Snapshot().SideBySide
	m = leftClick(m, hit.X0, hit.Y)
	if state := m.review.Snapshot(); state.SideBySide != before || !state.Annotating || m.review.AnnotationValue() != "" {
		t.Fatalf("click reached Review under the draft: side=%v annotating=%v draft=%q", state.SideBySide, state.Annotating, m.review.AnnotationValue())
	}
}

// footerHit is the footer target that runs action.
func footerHit(t *testing.T, m *Model, action string) (keyHit, bool) {
	t.Helper()
	preparedView(m)
	for _, hit := range m.layout.keyHits {
		if hit.Y > 0 && hit.Action == action {
			return hit, true
		}
	}
	return keyHit{}, false
}

// On a wide footer each key of a folded pair is a click of its own, and an
// action turned off keeps a click as a word of its own.
func TestReviewFooterGivesEachActionAClick(t *testing.T) {
	m := reviewModel(t)
	for _, action := range []string{keybind.ReviewNextChange, keybind.ReviewPrevChange, keybind.ReviewLineUp, keybind.ReviewPageDown, keybind.Help} {
		if _, ok := footerHit(t, m, action); !ok {
			t.Errorf("the footer has no click for %s: %+v", action, m.layout.keyHits)
		}
	}
	m.review.SetKeyBindings(keybind.DefaultReview().With(keybind.ReviewPrevChange, keybind.Binding{}))
	hit, ok := footerHit(t, m, keybind.ReviewPrevChange)
	if !ok {
		t.Fatal("prev_change off lost its footer click")
	}
	if got := ansi.Strip(ansi.Cut(strings.Split(preparedView(m), "\n")[hit.Y], hit.X0, hit.X1)); got != "prev change" {
		t.Fatalf("the prev_change click covers %q", got)
	}
}

// A narrow footer cuts the Move tier but keeps the keys pair, and a click on
// a row of the ? map closes the map and runs the row's action, so an action
// with no key and no room in the footer still runs by mouse.
func TestReviewKeyMapRowsRunTheirActions(t *testing.T) {
	m := reviewModel(t)
	m.layout.width, m.layout.height = 80, 24
	m.review.SetKeyBindings(keybind.DefaultReview().With(keybind.ReviewLayout, keybind.Binding{}))
	if _, ok := footerHit(t, m, keybind.ReviewLayout); ok {
		t.Fatal("test setup: an 80 column footer still paints layout")
	}
	keys, ok := footerHit(t, m, keybind.Help)
	if !ok {
		t.Fatal("the narrow footer cut the keys pair")
	}
	m = leftClick(m, keys.X0, keys.Y)
	if !m.helpOpen() {
		t.Fatal("a click on keys did not open the key map")
	}
	before := m.review.Snapshot().SideBySide
	for range 40 {
		view := preparedView(m)
		for y, line := range strings.Split(view, "\n") {
			plain := ansi.Strip(line)
			if x := strings.Index(plain, "unified / split layout"); x >= 0 {
				m = leftClick(m, ansi.StringWidth(plain[:x]), y)
				if m.helpOpen() || m.review.Snapshot().SideBySide == before {
					t.Fatalf("the layout row: map open=%v, layout switched=%v", m.helpOpen(), m.review.Snapshot().SideBySide != before)
				}
				return
			}
		}
		m = wheelOnCard(m, tea.MouseButtonWheelDown)
	}
	t.Fatalf("the key map never showed the layout row:\n%s", ansi.Strip(preparedView(m)))
}
