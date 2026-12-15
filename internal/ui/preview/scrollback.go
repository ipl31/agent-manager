package preview

import (
	"context"
	"slices"
	"strings"
)

// Scrollback holds the rows already read while away from the live preview.
type Scrollback struct {
	lines  []string
	anchor []string
	offset int
	before int
	gen    uint64
	cancel context.CancelFunc
}

type ScrollbackRead struct {
	Gen    uint64
	Before int
	Ctx    context.Context
}

func (s *Scrollback) stopRead() {
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
		s.gen++
	}
}

func (s *Scrollback) Reset() {
	s.stopRead()
	*s = Scrollback{gen: s.gen}
}

func (s Scrollback) Offset(rows int) int {
	return min(s.offset, max(len(s.lines)-rows, 0))
}

func (s Scrollback) ScrolledBack() bool { return s.offset > 0 && len(s.lines) > 0 }

func (s Scrollback) Accepts(gen uint64) bool { return s.cancel != nil && s.gen == gen }

// Move first clamps to the current viewport, except when accumulating steps
// for a page already in flight.
func (s *Scrollback) Move(lines, rows int, live string, canRead bool) *ScrollbackRead {
	if s.cancel == nil {
		s.offset = s.Offset(rows)
	}
	s.offset = max(s.offset+lines, 0)
	if s.lines == nil && s.cancel == nil && s.offset > 0 && canRead {
		s.anchor, _ = Window(live, rows, -1)
	}
	return s.readIfNeeded(rows, canRead)
}

func (s *Scrollback) readIfNeeded(rows int, canRead bool) *ScrollbackRead {
	if s.offset == 0 {
		s.Reset()
		return nil
	}
	if !canRead || s.lines != nil && s.before == 0 {
		s.offset = s.Offset(rows)
	}
	if s.offset == 0 {
		s.Reset()
		return nil
	}
	if s.offset == s.Offset(rows) {
		s.stopRead()
		return nil
	}
	if s.cancel != nil {
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	return &ScrollbackRead{Gen: s.gen, Before: s.before, Ctx: ctx}
}

func (s *Scrollback) ReadFailed(rows int) {
	s.stopRead()
	s.offset = s.Offset(rows)
	if s.offset == 0 {
		s.Reset()
	}
}

func (s *Scrollback) Apply(pane string, before, rows int, canRead bool) *ScrollbackRead {
	s.stopRead()
	if s.lines == nil {
		visible, start := Window(pane, rows, -1)
		lines := splitScrollback(pane)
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
		s.lines = lines[:end]
	} else {
		s.lines = append(splitScrollback(pane), s.lines...)
	}
	s.before = before
	return s.readIfNeeded(rows, canRead)
}

func splitScrollback(pane string) []string {
	if pane == "" {
		return []string{}
	}
	return strings.Split(strings.TrimSuffix(pane, "\n"), "\n")
}

func (s Scrollback) View(rows int) []string {
	offset := s.Offset(rows)
	if offset == 0 || rows <= 0 {
		return nil
	}
	end := len(s.lines) - offset
	return s.lines[max(end-rows, 0):end]
}
