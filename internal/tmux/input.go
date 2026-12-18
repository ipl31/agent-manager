package tmux

import (
	"context"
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
	Phase SendPhase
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

// ErrPasteUnobserved reports a paste whose receipt could not be confirmed.
var ErrPasteUnobserved = errors.New("could not see the paste reach the composer")

// Drafted reads a composer from one capture and its caret row.
type Drafted func(styled string, caretY int) bool

// SubmitTextContext observes receipt and submission when the caller can
// read the composer. A collapsed paste may fill it without echoing its text.
func (d *Driver) SubmitTextContext(ctx context.Context, id, text string, drafted Drafted) (SendResult, error) {
	target := PaneTarget(id)
	release, err := enterPaneSendGate(ctx, d.socket, target)
	if err != nil {
		return SendResult{}, err
	}
	defer release()
	return d.pasteAndEnterContext(ctx, id, text, drafted)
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
func (d *Driver) pasteAndEnterContext(ctx context.Context, id, text string, drafted Drafted) (SendResult, error) {
	target := PaneTarget(id)
	read := func() (string, bool, error) {
		if drafted == nil {
			pane, err := d.capturePlainContext(ctx, target)
			return pane, false, err
		}
		pane, _, caretY, err := d.caretFrameContext(ctx, id)
		if err != nil {
			return "", false, err
		}
		return ansi.Strip(pane), drafted(pane, caretY), nil
	}
	before, occupied, baseline := read()
	if drafted != nil && baseline != nil {
		return SendResult{}, baseline
	}
	if occupied {
		return SendResult{}, ErrComposerOccupied
	}
	if err := ctx.Err(); err != nil {
		return SendResult{}, err
	}
	result, err := d.pasteContext(ctx, id, text)
	if err != nil {
		return result, err
	}
	if baseline != nil {
		// Without a baseline, old text reads as the new paste.
		err = pause(ctx, echoWait)
	} else {
		err = awaitPasteEcho(ctx, read, before, text, drafted != nil)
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
	if drafted != nil {
		if err := d.confirmSubmit(ctx, target, read); err != nil {
			return result, err
		}
	}
	result.Phase = SendPhaseSubmitted
	return result, nil
}

type composerFrame func() (pane string, occupied bool, err error)

// confirmSubmit presses Enter again while the composer still holds the
// paste, a bounded number of times, and reports a paste no Enter submitted.
func (d *Driver) confirmSubmit(ctx context.Context, target string, read composerFrame) error {
	for try := 1; ; try++ {
		cleared, err := composerCleared(ctx, read)
		if err != nil || cleared {
			return err
		}
		if try == submitTries {
			return ErrUnsubmitted
		}
		if _, err := d.runContext(ctx, "send-keys", "-t", target, "Enter"); err != nil {
			return err
		}
	}
}

// A redraw restarts the wait, since a tool can draw its turn starting
// before it clears the composer. psmux can report an empty composer for
// one frame while the tool paints, so require two empty reads.
func composerCleared(ctx context.Context, read composerFrame) (bool, error) {
	now := time.Now()
	deadline, last := now.Add(submitWait), now.Add(submitCap)
	var previous string
	emptied := false
	for {
		pane, typed, err := read()
		if err != nil {
			return false, err
		}
		if !typed && emptied {
			return true, nil
		}
		emptied = !typed
		now = time.Now()
		if pane != previous {
			previous, deadline = pane, now.Add(submitWait)
		}
		if typed && (now.After(deadline) || now.After(last)) {
			return false, nil
		}
		if err := pause(ctx, echoPoll); err != nil {
			return false, err
		}
	}
}

func awaitPasteEcho(ctx context.Context, read composerFrame, before, text string, observed bool) error {
	openings := pasteEchoOpenings(text)
	if len(openings) == 0 && !observed {
		return nil
	}
	counts := make([]int, len(openings))
	for i, opening := range openings {
		counts[i] = strings.Count(before, opening)
	}
	echoed := func(pane string) bool {
		for i, opening := range openings {
			if strings.Count(pane, opening) > counts[i] {
				return true
			}
		}
		return false
	}
	deadline := time.Now().Add(echoWait)
	for {
		pane, drafted, err := read()
		switch {
		case err == nil && (drafted || echoed(pane)):
			return nil
		case err != nil && observed:
			return err
		case time.Now().After(deadline):
			if observed {
				return ErrPasteUnobserved
			}
			return ctx.Err()
		}
		if err := pause(ctx, echoPoll); err != nil {
			return err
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
