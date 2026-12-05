package settings

import (
	"strings"
	"testing"

	"github.com/YoanWai/agent-manager/internal/keybind"
)

// keyWindow always fits the room it is given and always shows the cursor's
// row, at any cursor position. It can fall short of the room when the next
// row would open a new table, since that costs a blank line and a heading
// before the row itself; the ui package's picker test states that cost.
func TestKeyWindowFitsAndShowsTheCursor(t *testing.T) {
	rows := KeyRows([]keybind.Table{keybind.DefaultSession(), keybind.DefaultList(), keybind.DefaultReview()})
	for room := 2; room <= 20; room++ {
		for cursor := 0; cursor < len(rows); cursor++ {
			s := &State{KeyCursor: cursor}
			first, last := s.keyWindow(rows, room)
			if first > cursor || cursor >= last {
				t.Fatalf("room %d cursor %d: the cursor's row is outside [%d,%d)", room, cursor, first, last)
			}
			if last-first == 1 {
				// The cursor's row shows even when the heading and the counter
				// around it do not fit; the card clips rather than lose it.
				continue
			}
			if lines := keyLineCount(rows, first, last); lines > room {
				t.Fatalf("room %d cursor %d: the window paints %d lines", room, cursor, lines)
			}
		}
	}
}

// Review's keys are a section of the picker of their own: a key another
// review action holds is refused, aliases and remaps land, and reset names
// the review action it moves back.
func TestReviewKeyPickerEditsAndResetsItsOwnScope(t *testing.T) {
	ctx := testContext()
	s := openState(ctx)
	s.openKeyPicker(ctx)
	for i, row := range KeyRows(s.Tables) {
		if row.Table == 2 && row.Action.Name == keybind.ReviewLayout {
			s.KeyCursor = i
			break
		}
	}
	if frame := s.View(viewContext()); !strings.Contains(frame.Body, "in diff review") || !strings.Contains(frame.Body, "layout") {
		t.Fatalf("review rows missing: %s", frame.Body)
	}
	if notice := press(&s, ctx, "enter", "c").Notice; !strings.Contains(notice.Text, "bound to both") {
		t.Fatalf("conflict accepted: %+v", notice)
	}
	press(&s, ctx, "a", "H")
	if got := s.Tables[2].Binding(keybind.ReviewLayout).Label(); got != "u / H" {
		t.Fatalf("alias = %q, want u / H", got)
	}
	press(&s, ctx, "enter", "z")
	if got := s.Tables[2].Binding(keybind.ReviewLayout).Label(); got != "z" {
		t.Fatalf("remap = %q", got)
	}
	press(&s, ctx, "d", "r")
	if frame := s.View(viewContext()); !strings.Contains(frame.Consequence, "review.layout: off back to u") {
		t.Fatalf("reset consequence = %q", frame.Consequence)
	}
	press(&s, ctx, "enter")
	if !sameTable(s.Tables[2], ctx.Review) || !sameTable(s.Tables[1], ctx.List) || !sameTable(s.Tables[0], ctx.Session) {
		t.Fatal("reset did not restore the shipped tables")
	}
}
