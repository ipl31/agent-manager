package geometry

const Gutter = 2

// Layout is the terminal box and what its chrome costs, as the body's height,
// the preview's box and a pane's pin read them.
type Layout struct {
	Width, Height int
	// FullLayout paints the list full screen instead of the split.
	FullLayout bool
	// FullFocus is a session owning the whole body, which takes the split's
	// preview out of the picture.
	FullFocus  bool
	HeaderRows int
	// FooterRows measures the painted footer; QuickFooterRows the one the
	// quick bar paints, read only while QuickBar says a bar is up. They are
	// read only for a body height: the quick footer sizes itself from
	// ChromeRows, so measuring them eagerly would recurse.
	FooterRows, QuickFooterRows func() int
	QuickBar                    bool
	// Detail is the height of the detail head painted over a column inner
	// cells wide, which the preview gives way to.
	Detail func(inner int) int
}

// ChromeRows is the rows above the body: the header band and the rule that
// closes it, plus the line a full screen session names itself on.
func (l Layout) ChromeRows() int {
	if l.FullFocus {
		return l.HeaderRows + 3
	}
	return l.HeaderRows + 1
}

func (l Layout) BodyHeight() int {
	return l.bodyRows(l.FooterRows())
}

// RestingBodyHeight is the same budget with the footer the screen actually
// paints: a growing footer crops previews instead of resizing running panes.
func (l Layout) RestingBodyHeight() int {
	if !l.QuickBar {
		return l.BodyHeight()
	}
	return l.bodyRows(l.QuickFooterRows())
}

func (l Layout) bodyRows(footer int) int {
	return max(l.Height-l.ChromeRows()-1-footer, 3)
}

// SplitWidths is the body's horizontal split: the sessions panel takes the
// ratio of the width, floored so both sides stay usable.
func (l Layout) SplitWidths(ratio float64) (int, int) {
	return Widths(ratio, l.Width)
}

// PaneContentWidth leaves the last column for the focus frame's right edge.
func PaneContentWidth(width int) int { return max(width-1, 0) }

// PreviewWidth reserves the edge even outside focus so entering focus does
// not reflow the running pane.
func (l Layout) PreviewWidth(ratio float64) int {
	return max(PaneContentWidth(l.previewColumnWidth(ratio)), 1)
}

// PreviewHeight is the rows of session pane content the preview shows with
// nothing transient over it, which is what tmux is pinned to.
func (l Layout) PreviewHeight(ratio float64) int {
	inner := max(l.previewColumnWidth(ratio)-2*Gutter, 1)
	if l.Height < 1 {
		return 1
	}
	avail := max(l.RestingBodyHeight(), 1)
	rest := avail - l.detailRows(inner) - 1
	if rest < 3 {
		// The preview section is hidden; keep a tiny pane for the create and
		// attach paths.
		return 3
	}
	return rest
}

func (l Layout) previewColumnWidth(ratio float64) int {
	_, right := l.SplitWidths(ratio)
	return right - 2
}

// PaneSize is the tmux window size sessions are pinned to: the preview panel's
// box in the split or the body inside the full screen focus frame.
func (l Layout) PaneSize(ratio float64) (int, int) {
	if l.FullLayout {
		return max(PaneContentWidth(l.Width), 1), l.RestingBodyHeight()
	}
	return l.PreviewWidth(ratio), l.PreviewHeight(ratio)
}

// BodyRange is the inclusive-start, exclusive-end row range of the main
// sessions and sidebar body.
func (l Layout) BodyRange() (start, end int) {
	start = l.ChromeRows()
	return start, start + l.BodyHeight()
}

func (l Layout) detailRows(inner int) int {
	if l.Detail == nil {
		return 0
	}
	return l.Detail(inner)
}
