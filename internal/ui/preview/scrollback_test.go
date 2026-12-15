package preview

import (
	"slices"
	"testing"
)

func TestScrollbackAnchorsToTheDisplayedRows(t *testing.T) {
	var view Scrollback
	gen, read := view.Move(1, 2, "one\ntwo\nthree\nfour\n\n")
	if !read || !view.Accepts(gen) {
		t.Fatal("first scroll did not request a snapshot")
	}
	view.Apply("old\none\ntwo\nthree\nfour\nfive\n\n", 2)
	if got := view.View(2); !slices.Equal(got, []string{"two", "three"}) {
		t.Fatalf("first step = %q, want rows two and three", got)
	}
	if _, read := view.Move(10, 2, ""); read || view.Offset() != 3 {
		t.Fatalf("scroll at oldest row: offset %d, read %t", view.Offset(), read)
	}
	if _, read := view.Move(-10, 2, ""); read || view.View(2) != nil {
		t.Fatal("scrolling down did not restore the live preview")
	}
}
