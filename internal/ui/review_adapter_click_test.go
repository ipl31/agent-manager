package ui

import (
	"testing"

	"github.com/YoanWai/agent-manager/internal/keybind"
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
