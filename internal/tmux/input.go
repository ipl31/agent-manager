package tmux

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/charmbracelet/x/ansi"
)

// SendText delivers text into the session's pane and presses Enter, so the
// agent inside receives it as a user message.
func (d *Driver) SendText(id, text string) error {
	_, err := d.SendTextResult(id, text)
	return err
}

// SendTextResult has SendText's default deadline while preserving which
// transport phase began. Callers that own retry policy use the phase to avoid
// resending text that may already have reached the pane.
func (d *Driver) SendTextResult(id, text string) (SendResult, error) {
	ctx, cancel := context.WithTimeout(context.Background(), CommandTimeout)
	defer cancel()
	return d.SendTextContext(ctx, id, text)
}

type SendPhase uint8

const (
	SendPhaseNotStarted SendPhase = iota
	SendPhaseLoadStarted
	SendPhaseLoaded
	SendPhasePasteStarted
	SendPhasePasted
	SendPhaseSubmitStarted
	SendPhaseSubmitted
)

type SendResult struct {
	Phase          SendPhase
	PasteStillHeld bool
}

func (result SendResult) PasteMayHaveStarted() bool {
	return result.Phase >= SendPhasePasteStarted
}

func (d *Driver) SendTextContext(ctx context.Context, id, text string) (SendResult, error) {
	return d.SubmitTextContext(ctx, id, text, nil)
}

// ErrUnsubmitted reports a paste still sitting in the composer after every
// Enter SubmitTextContext pressed for it.
var ErrUnsubmitted = errors.New("the pasted text is still in the composer after Enter")

// ErrComposerOccupied protects a draft already in the pane, including a
// paste from an earlier delivery that Enter did not submit.
var ErrComposerOccupied = errors.New("the composer already holds text; send or clear it in the pane first")

// ErrPaneDialog reports an editor that is showing a selection dialog.
var ErrPaneDialog = errors.New("the pane is showing a dialog; answer it in the pane first")

// ErrPasteUnobserved reports a paste whose receipt could not be confirmed.
var ErrPasteUnobserved = errors.New("could not see the paste reach the composer")

// ObserveComposer reads the input rows, draft and dialog from one pane capture.
type ObserveComposer func(styled string, caretY int) (input string, drafted, dialog bool)

// SubmitTextContext observes receipt and submission when the caller can
// read the composer. A collapsed paste may fill it without echoing its text.
func (d *Driver) SubmitTextContext(ctx context.Context, id, text string, observe ObserveComposer) (SendResult, error) {
	target := PaneTarget(id)
	release, err := enterPaneSendGate(ctx, d.socket, target)
	if err != nil {
		return SendResult{}, err
	}
	defer release()
	return d.pasteAndEnterContext(ctx, id, text, observe)
}

// A human send from the effect lane and the poller's automatic delivery can
// reach one pane at once. Interleaved, the second paste lands before the
// first Enter and both texts submit as one prompt, so each pane takes one
// whole send at a time while other panes do not wait. The gates are keyed by
// socket and pane, so every Driver in the process shares them, and each
// holds a lock file too for a send from another process, such as
// `agent-manager type` beside a host's manager.
var paneSendGates = struct {
	sync.Mutex
	gates map[string]*paneSendGate
}{gates: map[string]*paneSendGate{}}

type paneSendGate struct {
	slot  chan struct{}
	users int
}

func enterPaneSendGate(ctx context.Context, socket, target string) (release func(), err error) {
	key := socket + "\x00" + target
	paneSendGates.Lock()
	gate := paneSendGates.gates[key]
	if gate == nil {
		gate = &paneSendGate{slot: make(chan struct{}, 1)}
		paneSendGates.gates[key] = gate
	}
	gate.users++
	paneSendGates.Unlock()
	leave := func() {
		paneSendGates.Lock()
		if gate.users--; gate.users == 0 {
			delete(paneSendGates.gates, key)
		}
		paneSendGates.Unlock()
	}
	select {
	case gate.slot <- struct{}{}:
	case <-ctx.Done():
		leave()
		return nil, ctx.Err()
	}
	unlock, err := lockPaneSend(ctx, socket, target)
	if err != nil {
		<-gate.slot
		leave()
		return nil, err
	}
	return func() { unlock(); <-gate.slot; leave() }, nil
}

// SendKeys delivers exact tmux key names to a session. Keeping each key as
// its own argv entry avoids routing agent-supplied input through a shell.
func (d *Driver) SendKeys(id string, keys ...string) error {
	args := []string{"send-keys", "-t", PaneTarget(id), "--"}
	_, err := d.run(append(args, keys...)...)
	return err
}

// Paste delivers text into the session's pane without submitting it. The
// focus path uses this for clipboard pastes: sending the bytes as raw
// keystrokes would turn every newline into an Enter press and submit the
// agent's prompt mid-paste.
func (d *Driver) Paste(id, text string) error {
	ctx, cancel := context.WithTimeout(context.Background(), CommandTimeout)
	defer cancel()
	return d.PasteContext(ctx, id, text)
}

func (d *Driver) PasteContext(ctx context.Context, id, text string) error {
	_, err := d.pasteContext(ctx, id, text)
	return err
}

var pasteSeq atomic.Uint64

// Only a pane that never echoes what it reads waits out echoWait; an agent
// redraws a paste in tens of milliseconds, even mid-launch.
const (
	echoWait = time.Second
	echoPoll = 25 * time.Millisecond
)

// gemini and hermes read an Enter within 40 and 50 ms of a paste as a line break in it.
const pasteSettle = 100 * time.Millisecond

func pause(ctx context.Context, wait time.Duration) error {
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// An agent clears its composer within a frame of reading the Enter; one that
// still holds the paste after a second of a still pane dropped it, and gets
// it again. A pane that keeps redrawing is still taking the Enter, so it is
// waited on up to submitCap before the next one.
const (
	submitWait  = time.Second
	submitCap   = 5 * time.Second
	submitTries = 3
)

// pasteAndEnter holds the Enter until the pane has drawn the paste. Both
// writes reach one pty, and a pane too busy to read between them takes the
// carriage return as part of the bracketed paste rather than as a submit,
// stranding the message in the composer.
func (d *Driver) pasteAndEnterContext(ctx context.Context, id, text string, observe ObserveComposer) (SendResult, error) {
	target := PaneTarget(id)
	read := func() (composerFrame, error) {
		if observe == nil {
			pane, err := d.capturePlainContext(ctx, target)
			return composerFrame{pane: pane}, err
		}
		format, styled, err := d.displayAndCaptureContext(ctx, id, pasteFrameFormat)
		if err != nil {
			return composerFrame{}, err
		}
		cursor, metadata, _ := strings.Cut(format, "|")
		identity, stranded, _ := strings.Cut(metadata, "|")
		_, caretY, err := parseCursor(id, cursor)
		if err != nil {
			return composerFrame{}, err
		}
		input, drafted, dialog := observe(styled, caretY)
		pane := ansi.Strip(styled)
		if input == "" {
			// A plain terminal can echo a paste without drawing a marker.
			rows := strings.Split(pane, "\n")
			if caretY >= 0 && caretY < len(rows) {
				input = rows[caretY]
			}
		}
		return composerFrame{pane: pane, input: strings.TrimSpace(input), drafted: drafted, dialog: dialog, caretY: caretY, identity: identity, stranded: stranded}, nil
	}

	before, baseline := read()
	if observe != nil && baseline != nil {
		return SendResult{}, baseline
	}
	if before.dialog {
		return SendResult{}, ErrPaneDialog
	}
	if before.drafted || before.stranded != "" && before.stranded == before.fingerprint() {
		return SendResult{}, ErrComposerOccupied
	}
	if err := ctx.Err(); err != nil {
		return SendResult{}, err
	}
	result, err := d.pasteContext(ctx, id, text)
	if err != nil {
		return result, err
	}
	echo := newPasteEcho(before, text)
	var received composerFrame
	if baseline != nil {
		// Without a baseline, old text reads as the new paste.
		err = pause(ctx, echoWait)
	} else {
		received, err = awaitPasteEcho(ctx, read, echo, observe != nil)
		if err == nil {
			err = pause(ctx, pasteSettle)
		}
	}
	if err != nil {
		return result, err
	}
	_, err = d.runContextStarted(ctx, func() { result.Phase = SendPhaseSubmitStarted }, "send-keys", "-t", target, "Enter")
	if err != nil {
		return result, err
	}
	if observe != nil {
		retained, err := d.confirmSubmit(ctx, target, read, echo, received)
		if err != nil {
			if retained.input != "" {
				result.PasteStillHeld = true
				// Save only a fingerprint in the session's runtime options.
				// Another process typing there takes the same pane gate.
				rememberCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
				defer cancel()
				_, rememberErr := d.runInContext(rememberCtx, nil, id, "set-option", "-t", sessionName(id), strandedPasteOption, retained.fingerprint())
				if rememberErr != nil {
					err = fmt.Errorf("%w: remember retained paste: %v", err, rememberErr)
				}
			}
			return result, err
		}
	}
	result.Phase = SendPhaseSubmitted
	return result, nil
}

const strandedPasteOption = "@am_stranded_paste"
const pasteFrameFormat = cursorFormat + "|#{pane_id}:#{pane_pid}|#{" + strandedPasteOption + "}"

type composerFrame struct {
	pane, input        string
	identity, stranded string
	drafted, dialog    bool
	caretY             int
}

func (f composerFrame) fingerprint() string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(f.identity+"\x00"+strings.Join(strings.Fields(f.input), ""))))
}

type readComposer func() (composerFrame, error)

var errSubmitUnconfirmed = errors.New("could not confirm that the paste left the composer")

// confirmSubmit retries only while capture still shows the same draft in
// the same editor. A different UI can make Enter choose a menu option.
func (d *Driver) confirmSubmit(ctx context.Context, target string, read readComposer, echo pasteEcho, received composerFrame) (composerFrame, error) {
	for try := 1; ; try++ {
		retained, err := composerCleared(ctx, read, echo, received)
		if err != nil || retained.input == "" {
			return retained, err
		}
		if try == submitTries {
			return retained, ErrUnsubmitted
		}
		if _, err := d.runContext(ctx, "send-keys", "-t", target, "Enter"); err != nil {
			return retained, err
		}
	}
}

// Require two clear reads because psmux can report the caret on a row still
// being painted. Nonblank changes may mean the first Enter opened another
// surface, so they disqualify a retry even if the draft reappears later.
func composerCleared(ctx context.Context, read readComposer, echo pasteEcho, received composerFrame) (composerFrame, error) {
	now := time.Now()
	deadline, last := now.Add(submitWait), now.Add(submitCap)
	previous := received.pane
	receivedInInput := received.input != "" && (received.drafted || echo.inInput(received.input))
	sameEditor, emptied := receivedInInput, false
	var retained composerFrame
	for {
		frame, err := read()
		if err != nil {
			if ctx.Err() != nil {
				return retained, err
			}
			return composerFrame{}, err
		}
		if frame.dialog || frame.identity != received.identity {
			return composerFrame{}, errSubmitUnconfirmed
		}
		samePaste := receivedInInput && frame.input == received.input
		if frame.pane != previous {
			if !samePaneText(frame.pane, previous) {
				sameEditor = false
			}
			previous, deadline = frame.pane, time.Now().Add(submitWait)
		}
		retained = composerFrame{}
		if samePaste && sameEditor {
			retained = frame
		}
		// A different empty hint can contain some of the submitted words.
		// Only the original input frame identifies the retained paste.
		// For a line-oriented terminal, Enter can instead advance past
		// the echo after the pane read the paste line by line.
		clear := !frame.drafted && !samePaste &&
			(receivedInInput || !echo.onPane(frame.pane) || echo.advancedPrompt(received, frame))
		if clear && emptied {
			return composerFrame{}, nil
		}
		emptied = clear
		now = time.Now()
		if !clear && (now.After(deadline) || now.After(last)) {
			if retained.input == "" {
				return composerFrame{}, errSubmitUnconfirmed
			}
			return retained, nil
		}
		if err := pause(ctx, echoPoll); err != nil {
			return retained, err
		}
	}
}

// Some editors take the first Enter as a trailing blank input row. Allow
// blank rows to move without treating the resulting frame as a new surface.
func samePaneText(a, b string) bool {
	nonblank := func(pane string) []string {
		rows := strings.Split(pane, "\n")
		return slices.DeleteFunc(rows, func(row string) bool { return strings.TrimSpace(row) == "" })
	}
	return slices.Equal(nonblank(a), nonblank(b))
}

type pasteEcho struct {
	before   composerFrame
	openings []string
	counts   []int
}

func newPasteEcho(before composerFrame, text string) pasteEcho {
	openings := pasteEchoOpenings(text)
	counts := make([]int, len(openings))
	for i, opening := range openings {
		counts[i] = strings.Count(before.pane, opening)
	}
	return pasteEcho{before: before, openings: openings, counts: counts}
}

func (e pasteEcho) onPane(pane string) bool {
	for i, opening := range e.openings {
		if strings.Count(pane, opening) > e.counts[i] {
			return true
		}
	}
	return false
}

func (e pasteEcho) inInput(input string) bool {
	return input != e.before.input && e.matchesInput(input)
}

func (e pasteEcho) matchesInput(input string) bool {
	for _, opening := range e.openings {
		if strings.Contains(input, opening) {
			return true
		}
	}
	return false
}

func (e pasteEcho) advancedPrompt(received, after composerFrame) bool {
	if received.input != after.input || e.matchesInput(after.input) {
		return false
	}
	for i, opening := range e.openings {
		if strings.Count(received.pane, opening) <= e.counts[i] {
			continue
		}
		from, to := strings.LastIndex(received.pane, opening), strings.LastIndex(after.pane, opening)
		if to < 0 {
			continue
		}
		beforeGap := received.caretY - strings.Count(received.pane[:from], "\n")
		afterGap := after.caretY - strings.Count(after.pane[:to], "\n")
		if beforeGap > 0 && afterGap > beforeGap {
			return true
		}
	}
	return false
}

func awaitPasteEcho(ctx context.Context, read readComposer, echo pasteEcho, observed bool) (composerFrame, error) {
	if len(echo.openings) == 0 && !observed {
		return composerFrame{}, nil
	}
	if !observed {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, echoWait)
		defer cancel()
	}
	for {
		frame, err := read()
		switch {
		case err == nil && frame.dialog:
			return composerFrame{}, ErrPaneDialog
		case err == nil && (frame.drafted || echo.inInput(frame.input) || echo.onPane(frame.pane)):
			return frame, nil
		case observed && err != nil && ctx.Err() == nil:
			return composerFrame{}, err
		}
		if err := pause(ctx, echoPoll); err != nil {
			if observed {
				return composerFrame{}, fmt.Errorf("%w: %w", ErrPasteUnobserved, err)
			}
			return composerFrame{}, nil
		}
	}
}

// A multiline paste can scroll its opening away before the first capture.
func pasteEchoOpenings(text string) []string {
	var openings []string
	if opening := MessageOpening(text); opening != "" {
		openings = append(openings, opening)
	}
	lines := strings.Split(text, "\n")
	for i := len(lines) - 1; i > 0 && len(openings) < 4; i-- {
		opening := MessageOpening(lines[i])
		if opening != "" && !slices.Contains(openings, opening) {
			openings = append(openings, opening)
		}
	}
	return openings
}

// MessageOpening is the slice of a message to look for in a pane: its first
// line with anything on it, cut short because a composer wraps a long line
// and would split any longer match. A message that opens on a blank line
// still has to be waited for, so the blank lines are skipped rather than
// answered with nothing to match.
func MessageOpening(text string) string {
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if runes := []rune(line); len(runes) > 16 {
			line = strings.TrimSpace(string(runes[:16]))
		}
		return line
	}
	return ""
}

// paste loads text into a tmux buffer and pastes it into the session's pane.
// tmux send-keys silently stops around 1024 bytes; load-buffer does not.
func (d *Driver) pasteContext(ctx context.Context, id, text string) (SendResult, error) {
	target := PaneTarget(id)
	result := SendResult{}
	file, err := os.CreateTemp("", "am-paste-*")
	if err != nil {
		return result, fmt.Errorf("paste temp file: %w", err)
	}
	path := file.Name()
	defer os.Remove(path)
	if _, err := file.WriteString(text); err != nil {
		file.Close()
		return result, fmt.Errorf("paste temp write: %w", err)
	}
	if err := file.Close(); err != nil {
		return result, fmt.Errorf("paste temp close: %w", err)
	}
	// tmux buffers are server-wide, and every agent's MCP process pastes too.
	// psmux keeps them per session server, so each step goes to this one's.
	buf := fmt.Sprintf("am_paste_%d_%d", os.Getpid(), pasteSeq.Add(1))
	if _, err := d.runInContext(ctx, func() { result.Phase = SendPhaseLoadStarted }, id, "load-buffer", "-b", buf, path); err != nil {
		return result, err
	}
	result.Phase = SendPhaseLoaded
	// Preserve bracketed-paste boundaries when the pane application requests
	// them. Codex uses paste-burst detection without these markers and can
	// consume the immediately following Enter as part of the paste, leaving
	// the prompt in its composer instead of submitting it.
	//
	// -r keeps the buffer's own linefeeds instead of rewriting them to
	// carriage returns. Inside the markers both are payload, but an agent's
	// paste detection reads a CR as a typed Enter: without -r, pasting into
	// a working session can submit partway through and leave the rest to
	// queue as follow-up prompts. tmux 3.1, the oldest supported, has -r.
	if _, err := d.runInContext(ctx, func() { result.Phase = SendPhasePasteStarted }, id, "paste-buffer", "-p", "-r", "-d", "-b", buf, "-t", target); err != nil {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
		_, _ = d.runInContext(cleanupCtx, nil, id, "delete-buffer", "-b", buf)
		cancel()
		return result, err
	}
	result.Phase = SendPhasePasted
	return result, nil
}

// SendRaw runs one pre-assembled tmux command line. The focus path builds
// send-keys commands from fixed tokens and hex codes, so whitespace
// splitting is exact; nothing quoted ever rides through here.
func (d *Driver) SendRaw(command string) error {
	ctx, cancel := context.WithTimeout(context.Background(), CommandTimeout)
	defer cancel()
	return d.SendRawContext(ctx, command)
}

func (d *Driver) SendRawContext(ctx context.Context, command string) error {
	_, err := d.runContext(ctx, strings.Fields(command)...)
	return err
}
