package help

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// A click on a Review key row names that row's action, through the head and
// the scrolled window; the notes, the rule and the overflow markers name
// none.
func TestReviewRowsNameTheirActionsWherePainted(t *testing.T) {
	ctx := testContext(80)
	ctx.ReviewRows = [][2]string{{"n", "next change"}, {"off", "previous change"}, {"u", "unified / split layout"}}
	ctx.ReviewActions = []string{"next_change", "prev_change", "layout"}
	state := New(Review)
	content := state.Content(ctx)
	if len(content.Actions) != len(content.Lines) {
		t.Fatalf("%d actions for %d lines", len(content.Actions), len(content.Lines))
	}
	card := Card{Content: content, Rows: len(content.Lines)}
	for line, text := range content.Lines {
		want := ""
		for i, row := range ctx.ReviewRows {
			if strings.Contains(ansi.Strip(text), row[1]) {
				want = ctx.ReviewActions[i]
			}
		}
		if got := card.actionAt(line); got != want {
			t.Errorf("line %d %q runs %q, want %q", line, ansi.Strip(text), got, want)
		}
	}
	// Scrolled one row on a window one row short, the first painted row
	// marks more above and the last more below.
	card.Content.Offset, card.Rows = 1, len(content.Lines)-2
	if got := card.actionAt(0); got != "" {
		t.Errorf("the more-above marker runs %q", got)
	}
	if got := card.actionAt(card.Rows - 1); got != "" {
		t.Errorf("the more-below marker runs %q", got)
	}
	if got := card.actionAt(card.Rows - 2); got != "next_change" {
		t.Errorf("the row above the marker runs %q, want next_change", got)
	}
	// The global map lists Review's rows to read, not to run.
	if global := New(Global).Content(ctx); strings.Join(global.Actions, "") != "" {
		t.Errorf("the global map runs %v", global.Actions)
	}
}
