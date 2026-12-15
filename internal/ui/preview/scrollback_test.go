package preview

import (
	"slices"
	"testing"
)

func TestScrollbackAnchorsToTheDisplayedRows(t *testing.T) {
	var view Scrollback
	read := view.Move(1, 2, "one\ntwo\nthree\nfour\n\n", true)
	if read == nil || !view.Accepts(read.Gen) {
		t.Fatal("first scroll did not request a snapshot")
	}
	view.Apply("old\none\ntwo\nthree\nfour\nfive\n\n", 0, 2, true)
	if got := view.View(2); !slices.Equal(got, []string{"two", "three"}) {
		t.Fatalf("first step = %q, want rows two and three", got)
	}
	if read := view.Move(10, 2, "", true); read != nil || view.Offset(2) != 3 {
		t.Fatalf("scroll at oldest row: offset %d, read %v", view.Offset(2), read)
	}
	if read := view.Move(-10, 2, "", true); read != nil || view.View(2) != nil {
		t.Fatal("scrolling down did not restore the live preview")
	}
}

func TestScrollbackLoadsOlderPagesOnDemand(t *testing.T) {
	var view Scrollback
	first := view.Move(1, 2, "five\nsix\n", true)
	if first == nil || first.Before != 0 {
		t.Fatalf("first page = %v", first)
	}
	if next := view.Apply("three\nfour\nfive\nsix\n", 2, 2, true); next != nil {
		t.Fatalf("first step should fit in the first page: %v", next)
	}
	older := view.Move(2, 2, "", true)
	if older == nil || older.Before != 2 || view.Offset(2) != 2 {
		t.Fatalf("older page = %v, visible offset = %d", older, view.Offset(2))
	}
	view.Apply("one\ntwo\n", 0, 2, true)
	if got := view.View(2); !slices.Equal(got, []string{"two", "three"}) {
		t.Fatalf("older viewport = %q", got)
	}
	// A taller view fits one more row. Start the downward step at the
	// effective offset even when the pane has since stopped.
	view.Move(10, 2, "", true)
	if view.Offset(3) != 3 {
		t.Fatalf("offset after resizing = %d", view.Offset(3))
	}
	if next := view.Move(-1, 3, "", false); next != nil || view.Offset(3) != 2 {
		t.Fatalf("step down after resizing = %d, read %v", view.Offset(3), next)
	}
}

func TestScrollbackCancelsAbandonedReads(t *testing.T) {
	var view Scrollback
	read := view.Move(3, 2, "", true)
	view.Move(-3, 2, "", true)
	if view.Accepts(read.Gen) || read.Ctx.Err() == nil {
		t.Fatal("returning to the live viewport left a read running")
	}
	read = view.Move(3, 2, "", true)
	view.Reset()
	if view.Accepts(read.Gen) || read.Ctx.Err() == nil {
		t.Fatal("reset left a read running")
	}
}
