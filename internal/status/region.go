package status

import (
	"regexp"
	"slices"
	"strings"

	"github.com/charmbracelet/x/ansi"
)

// ActivityRegion returns the pane content above the tool's input box
// (the last activity_cutoff match). Streaming output changes this region
// between polls even when no status rule matches. ok is false when the
// tool has no cutoff configured or it does not appear in the pane.
func (e *Engine) ActivityRegion(tool, pane string) (string, bool) {
	tr, ok := e.tools[tool]
	if !ok {
		return "", false
	}
	return tr.activityRegion(pane)
}

// RegionContent is an activity region without the rows chrome_line marks as
// the tool's own frame. A frame redrawing is not the agent at work: agy fills
// its header in a second after its composer is already up.
func (e *Engine) RegionContent(tool, region string) string {
	tr, ok := e.tools[tool]
	if !ok || tr.chromeLine == nil {
		return region
	}
	lines := strings.Split(region, "\n")
	kept := make([]string, 0, len(lines))
	for _, line := range lines {
		if !tr.chromeLine.MatchString(strings.TrimRight(line, " \t")) {
			kept = append(kept, line)
		}
	}
	return strings.Join(kept, "\n")
}

// LastMessage is the tool's newest message, flattened to one line: the
// content lines above the input box, from the last message_start marker
// on, joined in order — so a caller quoting the reply starts at its
// beginning and fits as much of it as the row can hold. Chrome, busy
// spinners and turn_end markers are stepped over, and a tool without a
// marker yields its newest content line alone. An open question dialog
// draws its question in place of a message, so the question is the quote.
// A framed prompt bounds the reply to its own turn.
// anchored reports that the quote has a message marker, a dialog question,
// a framed prompt bounding its turn, or a bounded chrome block. A marker
// tool's unanchored quote means the message start scrolled out of view.
// ok is false when the tool has no activity_cutoff or it is absent from the pane.
func (e *Engine) LastMessage(tool, pane string) (line string, anchored, ok bool) {
	return e.LastCapturedMessage(tool, pane, "")
}

// LastCapturedMessage uses the original capture's styling to distinguish
// unstyled notices from styled reply text within a streaming frame.
func (e *Engine) LastCapturedMessage(tool, pane, capture string) (line string, anchored, ok bool) {
	tr, ok := e.tools[tool]
	if !ok {
		return "", false, false
	}
	region, ok := tr.activityRegion(pane)
	if !ok {
		// A dialog drawn before the first composer, such as a trust
		// prompt, leaves no cutoff at all; its question is still the
		// newest thing said.
		if q := tr.askedQuestion(pane); q != "" {
			return q, true, true
		}
		return "", false, false
	}
	if q := tr.askedQuestion(pane[len(region):]); q != "" {
		return q, true, true
	}
	lines := strings.Split(region, "\n")
	var capturedRows []string
	if tr.chromeBlockContentStart != nil && capture != "" {
		rows := strings.Split(capture, "\n")
		if len(rows) >= len(lines) {
			capturedRows = rows[:len(lines)]
		}
	}
	if tr.userEchoDivider != "" {
		if i := tr.lastEchoIndex(lines); i >= 0 {
			end := tr.echoEnd(lines, i)
			lines = lines[end:]
			if capturedRows != nil {
				capturedRows = capturedRows[end:]
			}
			anchored = true
		}
	}
	inBlock := tr.chromeBlockRows(lines, capturedRows)
	if tr.chromeBlockEnd != nil && slices.Contains(inBlock, true) {
		anchored = true
	}
	if tr.dialogOpen(pane[len(region):]) {
		if question := tr.dialogQuestion(lines, inBlock); question != "" {
			return question, true, true
		}
	}
	start, lastContent := -1, -1
	for i, raw := range lines {
		line := strings.TrimRight(raw, " \t")
		if strings.TrimSpace(line) == "" || inBlock[i] || tr.isStructural(line) {
			continue
		}
		lastContent = i
		if tr.messageStart != nil && tr.messageStart.MatchString(line) {
			start = i
		}
	}
	if lastContent == -1 {
		return "", anchored, true
	}
	if start == -1 {
		return strings.TrimSpace(lines[lastContent]), anchored, true
	}
	// The message runs from its marker until the next structural line: a
	// turn summary or a rule closes it, so a notice printed after the
	// turn (a plugin banner, a warning) is not glued onto the reply.
	first := strings.TrimRight(lines[start], " \t")
	marker := tr.messageStart.FindStringIndex(first)
	first = first[marker[1]:]
	parts := []string{strings.TrimSpace(first)}
	for i := start + 1; i < len(lines); i++ {
		line := strings.TrimRight(lines[i], " \t")
		if strings.TrimSpace(line) == "" {
			continue
		}
		if inBlock[i] || tr.isStructural(line) {
			break
		}
		parts = append(parts, strings.TrimSpace(line))
	}
	return strings.TrimSpace(strings.Join(parts, " ")), true, true
}

// askedQuestion is the dialog_question row nearest above the selected option,
// since a tool may draw its own prompt, which can end in "?" too, above the
// question. A question wider than the pane wraps. A boxed question continues
// on the rows above it that the next row's first word would not have fitted
// on. An unboxed question, Claude's permission ask, continues on the rows
// below its opening until the question mark.
func (tr toolRules) askedQuestion(tail string) string {
	if tr.dialogAsks == nil {
		return ""
	}
	rows := strings.Split(tail, "\n")
	end := len(rows)
	for i, row := range rows {
		if selectedOption.MatchString(row) {
			end = i
			break
		}
	}
	q := -1
	question := ""
	for i := 0; i < end; i++ {
		line, last := tr.questionRow(rows, i, end)
		if line == "" {
			continue
		}
		text := strings.TrimSpace(tr.dialogAsks.FindStringSubmatch(line)[1])
		if radioOption.MatchString(text) {
			i = last
			continue
		}
		question = text
		q = last
		i = last
	}
	if q == -1 {
		return ""
	}
	for i := q - 1; i >= 0; i-- {
		above := boxedRowText(rows[i])
		if above == "" || strings.HasPrefix(above, "- ") || strings.ContainsAny(string([]rune(above)[:1]), "╭╰│─") {
			break
		}
		first, _, _ := strings.Cut(question, " ")
		if ansi.StringWidth(above)+1+ansi.StringWidth(first) <= ansi.StringWidth(rows[i])-4 {
			break
		}
		question = above + " " + question
	}
	return question
}

// questionRow is the dialog_question match at rows[i], or the unboxed rows
// from there joined through the one that completes it. last is the last row
// consumed. An empty line means rows[i] is not a question.
func (tr toolRules) questionRow(rows []string, i, end int) (line string, last int) {
	if tr.dialogAsks.MatchString(rows[i]) {
		return rows[i], i
	}
	if boxedRowText(rows[i]) != "" {
		return "", i
	}
	joined := rows[i]
	last = i
	for j := i + 1; j < end; j++ {
		if tr.dialogAsks.MatchString(joined) {
			return joined, last
		}
		if !unboxedContinuation(rows[j]) {
			return "", i
		}
		joined += " " + strings.TrimSpace(rows[j])
		last = j
	}
	if tr.dialogAsks.MatchString(joined) {
		return joined, last
	}
	return "", i
}

func unboxedContinuation(row string) bool {
	if strings.TrimSpace(row) == "" || boxedRowText(row) != "" || optionRow.MatchString(row) {
		return false
	}
	if strings.ContainsAny(string([]rune(strings.TrimSpace(row))[:1]), "╭╰╮╯│┃─╌━") {
		return false
	}
	return true
}

var (
	selectedOption = regexp.MustCompile(`^[\s│]*[●❯]\s*\d+\.|^[\s┃│]*\d+\s+\([●❯]\)`)
	radioOption    = regexp.MustCompile(`^\d+\s+\([●○]\)`)
	optionRow      = regexp.MustCompile(`^[\s│┃]*[●❯]?\s*\d+\.|^\s*\d+\s+\([●○]\)`)
	boxedText      = regexp.MustCompile(`^│ ([^│]*?)\s*│\s*$`)
)

// boxedRowText is the text of a row drawn inside a dialog box, where a
// wrapped question continues over the rows above it.
func boxedRowText(row string) string {
	m := boxedText.FindStringSubmatch(row)
	if m == nil {
		return ""
	}
	return strings.TrimSpace(m[1])
}

func (tr toolRules) dialogOpen(cutoffTail string) bool {
	footer, ok := footerBelow(cutoffTail)
	return ok && tr.dialogFooter != nil && tr.dialogFooter.MatchString(footer)
}

// dialogQuestion is the newest left-edge row of the dialog. Rows under the
// question, once the selection moves down, are the options above it, their
// descriptions and the rule some options sit under; a message above the
// dialog means it asks nothing at the left edge.
func (tr toolRules) dialogQuestion(lines []string, inBlock []bool) string {
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimRight(lines[i], " \t")
		if strings.TrimSpace(line) == "" || inBlock[i] || wrapsAbove(line) || tr.isStructural(line) {
			continue
		}
		if tr.messageStart != nil && tr.messageStart.MatchString(line) {
			return ""
		}
		return line
	}
	return ""
}

// blankedMarker is a row opening on one styled cell captured as a space,
// the shape a blinking marker's off frame takes under capture-pane -e.
var blankedMarker = regexp.MustCompile(`^((?:\x1b\[[0-9;:]*m)+) (\x1b\[39m )`)

// Plain is a captured pane without its escape sequences or its scrollbar.
// A tool whose message marker blinks gets the marker written back into the
// cell its off frame left blank, so a running step reads the same in both
// frames.
func (e *Engine) Plain(tool, pane string) string {
	tr, ok := e.tools[tool]
	if !ok {
		return ansi.Strip(pane)
	}
	if tr.blinkingMarker != "" {
		lines := strings.Split(pane, "\n")
		for i, line := range lines {
			lines[i] = blankedMarker.ReplaceAllString(line, "${1}"+tr.blinkingMarker+"${2}")
		}
		pane = strings.Join(lines, "\n")
	}
	plain := ansi.Strip(pane)
	if tr.scrollbar != nil {
		plain = withoutScrollbar(plain, tr.scrollbar)
	}
	return plain
}

// withoutScrollbar strips the scrollbar from the rows that reach the pane's
// right edge, the widest rows: a shorter row ending in the same glyph is text.
func withoutScrollbar(plain string, scrollbar *regexp.Regexp) string {
	lines := strings.Split(plain, "\n")
	width := 0
	for _, line := range lines {
		width = max(width, ansi.StringWidth(line))
	}
	for i, line := range lines {
		if ansi.StringWidth(line) == width {
			lines[i] = scrollbar.ReplaceAllString(line, "")
		}
	}
	return strings.Join(lines, "\n")
}

// chromeBlockRows marks each block up to its boundary. Without an explicit
// boundary, the next blank row ends the block. Composer blocks also own
// deeper-indented continuation rows across blank paragraphs.
func (tr toolRules) chromeBlockRows(lines, capture []string) []bool {
	inBlock := make([]bool, len(lines))
	if tr.chromeBlock == nil {
		return inBlock
	}
	contentEnd := 0
	for i := 0; i < len(lines); {
		line := strings.TrimRight(lines[i], " \t")
		if strings.TrimSpace(line) == "" {
			i++
			continue
		}
		if tr.chromeBlockEnd != nil && tr.chromeBlockContentStart != nil && tr.chromeBlockContentStart.MatchString(line) {
			contentEnd = tr.chromeBlockBoundary(lines, i+1)
			if !styledRow(capture, i) {
				i = contentEnd
			} else {
				i++
			}
			continue
		}
		if i < contentEnd && styledRow(capture, i) {
			i++
			continue
		}
		matchText := line
		// A heading wraps over up to four rows on the narrowest pane.
		for j := i + 1; j < len(lines) && j <= i+3; j++ {
			next := strings.TrimRight(lines[j], " \t")
			if strings.TrimSpace(next) == "" || (tr.chromeBlockEnd != nil && tr.chromeBlockEnd.MatchString(next)) {
				break
			}
			matchText += "\n" + next
		}
		if !tr.chromeBlock.MatchString(matchText) {
			i++
			continue
		}
		end := tr.chromeBlockEndIndex(lines, i)
		if i < contentEnd {
			for j := i + 1; j < end; j++ {
				if styledRow(capture, j) {
					end = j
					break
				}
			}
		}
		for ; i < end; i++ {
			inBlock[i] = true
		}
	}
	return inBlock
}

func styledRow(capture []string, i int) bool {
	return capture != nil && strings.Contains(capture[i], "\x1b[")
}

func (tr toolRules) chromeBlockEndIndex(lines []string, i int) int {
	if tr.chromeBlockEnd != nil {
		return tr.chromeBlockBoundary(lines, i+1)
	}
	for i < len(lines) {
		line := strings.TrimRight(lines[i], " \t")
		if strings.TrimSpace(line) == "" {
			return i
		}
		text := strings.TrimLeft(line, " \t")
		i++
		if !tr.inputRow(text) {
			continue
		}
		promptIndent := len(line) - len(text)
		for i < len(lines) {
			line := lines[i]
			indent := len(line) - len(strings.TrimLeft(line, " \t"))
			if strings.TrimSpace(line) != "" && indent <= promptIndent {
				return i
			}
			i++
		}
	}
	return i
}

func (tr toolRules) chromeBlockBoundary(lines []string, i int) int {
	for ; i < len(lines); i++ {
		if tr.chromeBlockEnd.MatchString(strings.TrimRight(lines[i], " \t")) || tr.echoDividerAt(lines[i:]) {
			break
		}
	}
	return i
}

// isStructural reports whether line is the tool's own frame - chrome, a
// spinner, a turn summary, a trailing note - rather than message content.
// LastMessage and FullTurnText share it so a rule added to one is never
// missed by the other.
func (tr toolRules) isStructural(line string) bool {
	if tr.chromeLine != nil && tr.chromeLine.MatchString(line) {
		return true
	}
	if tr.busyLine != nil && tr.busyLine.MatchString(line) {
		return true
	}
	if tr.turnEnd != nil && tr.turnEnd.MatchString(line) {
		return true
	}
	if tr.trailingNote != nil && tr.trailingNote.MatchString(strings.TrimLeft(line, " \t")) {
		return true
	}
	return tr.matchesWorkingRule(line)
}
