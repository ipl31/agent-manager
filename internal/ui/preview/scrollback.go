package preview

import (
	"slices"
	"strings"
)

// Scrollback holds a snapshot while the reader is away from the live preview.
type Scrollback struct {
	lines   []string
	anchor  []string
	offset  int
	pending bool
	gen     uint64
}

func (s *Scrollback) Reset() { *s = Scrollback{gen: s.gen + 1} }

func (s Scrollback) Offset() int {
	if s.pending {
		return 0
	}
	return s.offset
}

func (s Scrollback) Accepts(gen uint64) bool { return s.pending && s.gen == gen }

// Move returns a generation to capture once when scrolling away from live.
// Further input can change the requested offset while that capture is out.
func (s *Scrollback) Move(lines, rows int, live string) (uint64, bool) {
	s.offset = max(s.offset+lines, 0)
	if s.lines != nil {
		s.offset = min(s.offset, max(len(s.lines)-rows, 0))
	}
	if s.offset == 0 {
		s.Reset()
		return 0, false
	}
	if s.lines != nil || s.pending {
		return 0, false
	}
	s.anchor, _ = Window(live, rows, -1)
	s.pending = true
	return s.gen, true
}

func (s *Scrollback) Apply(pane string, rows int) {
	visible, start := Window(pane, rows, -1)
	lines := strings.Split(strings.TrimSuffix(pane, "\n"), "\n")
	end := start + len(visible)
	// Prefer the frame the reader saw when output kept arriving during the read.
	if len(s.anchor) > 0 {
		last := s.anchor[len(s.anchor)-1]
		for i := end; i >= len(s.anchor); i-- {
			if lines[i-1] == last && slices.Equal(lines[i-len(s.anchor):i], s.anchor) {
				end = i
				break
			}
		}
	}
	s.anchor = nil
	s.offset = min(s.offset, max(end-rows, 0))
	s.pending = false
	if s.offset == 0 {
		s.Reset()
		return
	}
	// Use the live preview's bottom edge, including its blank-tail crop.
	s.lines = lines[:end]
}

func (s Scrollback) View(rows int) []string {
	if s.lines == nil || rows <= 0 {
		return nil
	}
	end := len(s.lines) - min(s.offset, max(len(s.lines)-rows, 0))
	return s.lines[max(end-rows, 0):end]
}
