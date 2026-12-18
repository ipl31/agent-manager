package status

import (
	"strings"
	"unicode"

	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/cellbuf"
)

func HasTextBeforeCaret(engine *Engine, tool, row string, caretX int) bool {
	prefix, ok := engine.InputPrefix(tool, row)
	if !ok {
		return false
	}
	return textBetween(row, ansi.StringWidth(prefix), caretX)
}

// ComposerHoldsDraft reports whether the composer under the caret holds a
// draft, wherever the caret sits in it. Text on the composer's marker row
// is a draft unless it is the hint a tool draws into an empty composer:
// wording input_placeholder matches, or text in a faint, italic or
// bright-black pen, which no tool draws typed text in. A pane that shows
// no composer marker row at or above the caret holds no draft, even when
// the tool draws typed text there without its marker, so a message goes
// in. A caret below the captured rows, which a pane and a caret read in
// two calls allow, sits on rows the capture left blank. styled is the pane
// as captured, escapes included.
func ComposerHoldsDraft(engine *Engine, tool, styled string, caretY int) bool {
	_, held := observeComposer(engine, tool, styled, caretY)
	return held
}

// observeComposer also returns the raw input rows. A paste can match the
// wording or styling of a hint, so the transport needs those rows even when
// the draft detector reads them as empty.
func observeComposer(engine *Engine, tool, styled string, caretY int) (string, bool) {
	_, ok := engine.tools[tool]
	if !ok || caretY < 0 {
		return "", false
	}
	pane := composerPane{engine: engine, tool: tool, styled: styled, rows: strings.Split(engine.Plain(tool, styled), "\n")}
	for caretY >= len(pane.rows) {
		pane.rows = append(pane.rows, "")
	}
	rows := pane.rows
	if prefix, ok := engine.InputPrefix(tool, rows[caretY]); ok && prefix == "" {
		return pane.markerlessEditor(caretY)
	}
	// Some tools park the caret below their footer.
	parked, footer := blankRows(rows[caretY:]), false
	drafted := false
	for y := caretY; y >= 0; y-- {
		row := rows[y]
		if _, ok := engine.InputPrefix(tool, row); ok {
			if parked && !footer {
				return "", false
			}
			end := caretY + 1
			repeated := engine.tools[tool].inputPrefix != nil
			if parked {
				end = y + 1
				for engine.ParksItsCaret(tool) && end < len(rows) && !pane.boundary(end) && strings.TrimSpace(rows[end]) != "" {
					drafted = drafted || pane.holdsDraft(end)
					end++
				}
			}
			// A visible lower border bounds the editor even when the caret
			// is above the last line. Without it, later pane output may be
			// transcript, so retain the caret or parked-caret bound.
			if !parked {
				for i := end; i < len(rows); i++ {
					if strings.TrimSpace(rows[i]) == "" {
						continue
					}
					if _, anotherPrompt := engine.InputPrefix(tool, rows[i]); anotherPrompt {
						if !repeated {
							break
						}
						if !pane.editorFooter(i) {
							continue
						}
					}
					if pane.editorFooter(i) || pane.lowerEditorBorder(i) {
						for ; end < i; end++ {
							drafted = drafted || pane.holdsDraft(end)
						}
						break
					}
				}
			}
			return strings.Join(rows[y:end], "\n"), drafted || pane.holdsDraft(y) ||
				(y == caretY && pane.continuesADraft(y))
		}
		if strings.TrimSpace(row) == "" {
			continue
		}
		if parked {
			footer = true
			continue
		}
		if pane.boundary(y) {
			return "", false
		}
		drafted = drafted || pane.holdsDraft(y)
	}
	return "", false
}

// Observe reads the input and whether a waiting dialog owns the screen.
func (r PromptRules) Observe(styled string, caretY int) (string, bool, bool) {
	text, drafted := observeComposer(r.Engine, r.Tool, styled, caretY)
	plain := r.Engine.Plain(r.Tool, styled)
	state, _ := r.Engine.RuleMatch(r.Tool, plain)
	footer := r.Engine.tools[r.Tool].dialogFooter
	return text, drafted, state == Waiting && footer != nil && footer.MatchString(plain)
}

// composerPane is one captured pane, read for its composer.
type composerPane struct {
	engine *Engine
	tool   string
	styled string
	rows   []string
	// pens is the styled pane as cells, drawn on the first row whose pens
	// have to be read.
	pens *cellbuf.Buffer
}

// Markerless editors use their borders, not the caret row, to bound a
// draft. The caret can sit on either side of several empty editing rows.
func (p *composerPane) markerlessEditor(caretY int) (string, bool) {
	first, end := caretY, caretY+1
	for first > 0 && !p.boundary(first-1) {
		first--
	}
	for end < len(p.rows) && !p.boundary(end) {
		end++
	}
	input := strings.Join(p.rows[first:end], "\n")
	for y := first; y < end; y++ {
		if p.holdsDraft(y) {
			return input, true
		}
	}
	return input, false
}

func (p *composerPane) boundary(y int) bool {
	row := p.rows[y]
	tr := p.engine.tools[p.tool]
	return tr.inputRow(row) || (tr.chromeLine != nil && tr.chromeLine.MatchString(strings.TrimRight(row, " \t")))
}

// A chrome footer need not bound the editor. Match the structural part of
// its border, which can carry text such as Grok's model name further along.
func (p *composerPane) lowerEditorBorder(y int) bool {
	row := strings.TrimSpace(p.rows[y])
	tr := p.engine.tools[p.tool]
	if tr.inputRow(row) {
		return true
	}
	if tr.chromeLine == nil {
		return false
	}
	rest := strings.TrimLeft(row, "╰─━▀▄█")
	border := row[:len(row)-len(rest)]
	return len([]rune(border)) >= 3 && tr.chromeLine.MatchString(border)
}

// In a gutter editor, the model footer can share the input marker. Its
// blank gutter above and closing border below sit outside the draft.
func (p *composerPane) editorFooter(y int) bool {
	if y == 0 || y+1 >= len(p.rows) || !p.engine.MatchesActivityCutoff(p.tool, p.rows[y+1]) {
		return false
	}
	above, blankGutter := p.engine.InputPrefix(p.tool, p.rows[y-1])
	marker, marked := p.engine.InputPrefix(p.tool, p.rows[y])
	return blankGutter && strings.TrimSpace(p.rows[y-1][len(above):]) == "" &&
		marked && strings.Contains(p.rows[y][len(marker):], " · ")
}

// holdsDraft reports text on row y, past its prompt marker when it has one,
// that is not the tool's hint.
func (p *composerPane) holdsDraft(y int) bool {
	prefix, _ := p.engine.InputPrefix(p.tool, p.rows[y])
	start := ansi.StringWidth(prefix)
	row := strings.TrimRightFunc(p.rows[y], unicode.IsSpace)
	// grok closes its composer row with the side of the box around it.
	if boxed := strings.TrimSuffix(row, "│"); boxed != row && strings.TrimRightFunc(boxed, unicode.IsSpace) != boxed {
		row = boxed
	}
	line := []rune(row)
	text := strings.TrimSpace(string(line[RuneAtColumn(line, start):]))
	if text == "" {
		return false
	}
	if placeholder := p.engine.tools[p.tool].placeholder; placeholder != nil && placeholder.MatchString(text) {
		return false
	}
	return !p.mutedBetween(y, start, ansi.StringWidth(row))
}

// continuesADraft reports a draft that runs onto marker row y from the row
// above, for a composer that draws its marker on every row: a blank last
// line of that draft reads as an empty composer on its own. The row that
// bounds the composer (pi's rule) is not draft text.
func (p *composerPane) continuesADraft(y int) bool {
	if y == 0 {
		return false
	}
	above := p.rows[y-1]
	if _, ok := p.engine.InputPrefix(p.tool, above); !ok || p.engine.MatchesActivityCutoff(p.tool, above) {
		return false
	}
	return p.holdsDraft(y - 1)
}

// mutedBetween reports whether every visible cell of row y from column
// start up to end is drawn faint, italic or bright black. A reverse-video
// cell is the caret a tool paints itself, on the first cell of a hint as
// of a draft, so it tells nothing and the cells after it decide.
func (p *composerPane) mutedBetween(y, start, end int) bool {
	if p.pens == nil {
		// tmux writes a pen only where it changes, across rows too, so
		// the rows above are what set the pen this row starts in.
		lines := strings.Split(p.styled, "\n")
		width := 0
		for _, line := range lines {
			width = max(width, ansi.StringWidth(line))
		}
		p.pens = cellbuf.NewBuffer(width, len(lines))
		cellbuf.SetContent(p.pens, p.styled)
	}
	muted := false
	for x := start; x < end; x++ {
		cell := p.pens.Cell(x, y)
		// A wide rune's second cell carries no rune of its own.
		if cell.Rune == 0 || unicode.IsSpace(cell.Rune) || cell.Style.Attrs&cellbuf.ReverseAttr != 0 {
			continue
		}
		if cell.Style.Attrs&(cellbuf.FaintAttr|cellbuf.ItalicAttr) == 0 && cell.Style.Fg != ansi.BrightBlack && cell.Style.Fg != ansi.IndexedColor(8) {
			return false
		}
		muted = true
	}
	return muted
}

func blankRows(rows []string) bool {
	for _, row := range rows {
		if strings.TrimSpace(row) != "" {
			return false
		}
	}
	return true
}

func textBetween(row string, from, caretX int) bool {
	line := []rune(row)
	for cell := from; cell < caretX; {
		index := RuneAtColumn(line, cell)
		if index >= len(line) {
			return false
		}
		if !unicode.IsSpace(line[index]) {
			return true
		}
		cell += ansi.StringWidth(string(line[index]))
	}
	return false
}

func RuneAtColumn(line []rune, column int) int {
	cell := 0
	for i, r := range line {
		next := cell + ansi.StringWidth(string(r))
		if column < next {
			return i
		}
		cell = next
	}
	return len(line)
}

// PromptRules binds the engine's prompt rules to one tool.
type PromptRules struct {
	Engine *Engine
	Tool   string
}

func (r PromptRules) InputPrefix(row string) (string, bool) {
	return r.Engine.InputPrefix(r.Tool, row)
}

func (r PromptRules) TextBeforeCaret(row string, caretX int) bool {
	return HasTextBeforeCaret(r.Engine, r.Tool, row, caretX)
}

func (r PromptRules) ComposerIsEmpty(row string) bool {
	return r.Engine.ComposerIsEmpty(r.Tool, row)
}

func (r PromptRules) MatchesActivityCutoff(row string) bool {
	return r.Engine.MatchesActivityCutoff(r.Tool, row)
}

func (r PromptRules) ParksItsCaret() bool { return r.Engine.ParksItsCaret(r.Tool) }
