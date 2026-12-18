package tmux

import (
	"context"
	"errors"
	"github.com/YoanWai/agent-manager/internal/testenv"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestSendText(t *testing.T) {
	testenv.SkipPOSIXShell(t)
	driver := requireTmux(t)
	id := "send" + strings.ReplaceAll(time.Now().Format("150405.000000"), ".", "")
	if err := driver.Create(id, paneDir(), "cat", nil, 0, 0); err != nil {
		t.Fatalf("Create: %v", err)
	}
	t.Cleanup(func() { driver.Kill(id) })

	if err := driver.SendText(id, "hello world"); err != nil {
		t.Fatalf("SendText: %v", err)
	}

	var pane string
	if !testenv.WaitFor(2*time.Second, func() bool {
		var err error
		pane, err = driver.CapturePane(id)
		if err != nil {
			t.Fatalf("CapturePane: %v", err)
		}
		return strings.Contains(pane, "hello world")
	}) {
		t.Fatalf("cat should echo the sent line, pane: %q", pane)
	}
}

// A failed capture after Enter cannot confirm submission or justify retrying it.
func TestSubmitTextReturnsAPaneItCouldNotCapture(t *testing.T) {
	testenv.SkipPOSIXShell(t)
	driver := requireTmux(t)
	id := "uncaptured" + strings.ReplaceAll(time.Now().Format("150405.000000"), ".", "")
	if err := driver.Create(id, paneDir(), "cat", nil, 0, 0); err != nil {
		t.Fatalf("Create: %v", err)
	}
	t.Cleanup(func() { driver.Kill(id) })

	calls := 0
	result, err := driver.SubmitTextContext(context.Background(), id, "hello world", func(string, int) (string, bool, bool) {
		calls++
		if calls == 2 {
			// The paste is visible; remove the pane on the first post-Enter read.
			return "draft", true, false
		}
		if calls == 3 {
			if err := driver.Kill(id); err != nil {
				t.Errorf("Kill: %v", err)
			}
		}
		return "", false, false
	})
	if err == nil || errors.Is(err, ErrUnsubmitted) || result.Phase != SendPhaseSubmitStarted || calls != 3 {
		t.Fatalf("capture failure: phase %v, reads %d, err %v", result.Phase, calls, err)
	}
}

// pasteReady follows the paste-mode request, so a pane showing it has bracketed paste on.
const pasteReady = "paste-ready"

func TestSendTextKeepsEnterOutsideBracketedPaste(t *testing.T) {
	testenv.SkipPOSIXShell(t)
	driver := requireTmux(t)
	id := "bracket" + strings.ReplaceAll(time.Now().Format("150405.000000"), ".", "")
	marker := "/tmp/am-bracket-" + id
	t.Cleanup(func() { os.Remove(marker) })

	text := "hello world"
	want := "\x1b[200~" + text + "\x1b[201~\r"
	command := "stty raw -echo; printf '\\033[?2004h" + pasteReady + "'; dd bs=1 count=" +
		strconv.Itoa(len(want)) + " of=" + ShellQuote(marker) + " 2>/dev/null"
	if err := driver.Create(id, paneDir(), command, nil, 0, 0); err != nil {
		t.Fatalf("Create: %v", err)
	}
	t.Cleanup(func() { driver.Kill(id) })

	waitForPane(t, driver, id, pasteReady)
	if err := driver.SendText(id, text); err != nil {
		t.Fatalf("SendText: %v", err)
	}

	if testenv.WaitFor(2*time.Second, func() bool {
		got, err := os.ReadFile(marker)
		return err == nil && string(got) == want
	}) {
		return
	}
	got, _ := os.ReadFile(marker)
	t.Fatalf("pane input = %q, want bracketed paste followed by Enter %q", got, want)
}

// A pane too busy to read between the two writes takes the carriage return
// as part of the bracketed paste, so the Enter has to reach it as a read of
// its own, however late the pane gets around to reading.
func TestSendTextSubmitsIntoAPaneThatReadsLate(t *testing.T) {
	testenv.SkipPOSIXShell(t)
	driver := requireTmux(t)
	id := "late" + strings.ReplaceAll(time.Now().Format("150405.000000"), ".", "")
	reads := "/tmp/am-late-" + id
	t.Cleanup(func() { os.Remove(reads) })

	// Opens on a blank line, which still has to be waited for.
	text := "\nhello world"
	// Stalls before its first read, then logs each read between pipes and
	// echoes it back so the pane shows what it took.
	command := "stty raw -echo; printf '\\033[?2004h" + pasteReady + "'; sleep 0.4; " +
		"while :; do dd bs=4096 count=1 2>/dev/null | tee -a " + ShellQuote(reads) +
		"; printf '|' >> " + ShellQuote(reads) + "; done"
	if err := driver.Create(id, paneDir(), command, nil, 0, 0); err != nil {
		t.Fatalf("Create: %v", err)
	}
	t.Cleanup(func() { driver.Kill(id) })

	waitForPane(t, driver, id, pasteReady)
	if err := driver.SendText(id, text); err != nil {
		t.Fatalf("SendText: %v", err)
	}

	want := "\x1b[201~|\r"
	if testenv.WaitFor(3*time.Second, func() bool {
		got, err := os.ReadFile(reads)
		return err == nil && strings.Contains(string(got), want)
	}) {
		return
	}
	got, _ := os.ReadFile(reads)
	t.Fatalf("pane reads = %q, want the paste to end a read (%q) before the Enter", got, want)
}

// A capture that fails leaves no baseline to measure the paste against, and
// text already on screen would pass for it, so the Enter waits the window out
// rather than matching against nothing.
func TestSendTextWaitsOutTheWindowWhenTheBaselineCaptureFails(t *testing.T) {
	testenv.SkipPOSIXShell(t)
	dir := t.TempDir()
	callLog := dir + "/calls"
	stub := dir + "/tmux"
	// Fails the first capture, then answers every later one with a pane that
	// already holds the message.
	script := "#!/bin/sh\necho \"$@\" >> " + callLog + "\n" +
		"case \"$*\" in *capture-pane*)\n" +
		"  [ \"$(grep -c capture-pane " + callLog + ")\" = 1 ] && exit 1\n" +
		"  echo 'hello world';;\nesac\nexit 0\n"
	if err := os.WriteFile(stub, []byte(script), 0o700); err != nil {
		t.Fatalf("stub: %v", err)
	}
	driver := &Driver{bin: stub, socket: testSocket}

	start := time.Now()
	if err := driver.SendText("x1", "hello world"); err != nil {
		t.Fatalf("SendText: %v", err)
	}
	if elapsed := time.Since(start); elapsed < echoWait {
		t.Fatalf("Enter went out after %v, want the pane to get its full %v", elapsed, echoWait)
	}
	logged, err := os.ReadFile(callLog)
	if err != nil {
		t.Fatalf("read call log: %v", err)
	}
	if !strings.Contains(string(logged), "send-keys -t "+PaneTarget("x1")+" Enter") {
		t.Fatalf("Enter never sent, calls:\n%s", logged)
	}
}

// gemini and hermes read an Enter right after a paste as a line break in it.
func TestSubmitTextLeavesAGapBetweenThePasteAndTheEnter(t *testing.T) {
	testenv.SkipPOSIXShell(t)
	stub := t.TempDir() + "/tmux"
	if err := os.WriteFile(stub, []byte("#!/bin/sh\nprintf '0,0\\n'\n"), 0o700); err != nil {
		t.Fatalf("stub: %v", err)
	}
	driver := &Driver{bin: stub, socket: testSocket}

	var reads []time.Time
	_, err := driver.SubmitTextContext(context.Background(), "x1", "hello world", func(string, int) (string, bool, bool) {
		reads = append(reads, time.Now())
		if len(reads) == 2 {
			return "draft", true, false
		}
		return "", false, false
	})
	if err != nil {
		t.Fatalf("SubmitTextContext: %v", err)
	}
	if len(reads) < 3 {
		t.Fatalf("the composer was read %d times, want once for the paste and once after the Enter", len(reads))
	}
	if gap := reads[2].Sub(reads[1]); gap < pasteSettle {
		t.Fatalf("the Enter followed the drawn paste within %v, want at least %v", gap, pasteSettle)
	}
}

// psmux can report the caret on a row the tool is painting for one frame.
func TestSubmitTextTakesNoSingleEmptyReadForASubmit(t *testing.T) {
	testenv.SkipPOSIXShell(t)
	stub := t.TempDir() + "/tmux"
	if err := os.WriteFile(stub, []byte("#!/bin/sh\nprintf '0,0\\n'\n"), 0o700); err != nil {
		t.Fatalf("stub: %v", err)
	}
	driver := &Driver{bin: stub, socket: testSocket}

	reads := 0
	_, err := driver.SubmitTextContext(context.Background(), "x1", "hello world", func(string, int) (string, bool, bool) {
		reads++
		if reads != 1 && reads != 3 {
			return "draft", true, false
		}
		return "", false, false
	})
	if !errors.Is(err, ErrUnsubmitted) {
		t.Fatalf("SubmitTextContext = %v, want a composer that read empty once and then held the paste to stay unsubmitted", err)
	}
}

// A clipboard paste forwarded into a focused pane must arrive inside the
// pane's bracketed-paste markers with no Enter after it, so agent composers
// keep multi-line text instead of submitting on the first newline.
func TestPasteDeliversWithoutSubmitting(t *testing.T) {
	testenv.SkipPOSIXShell(t)
	driver := requireTmux(t)
	id := "paste" + strings.ReplaceAll(time.Now().Format("150405.000000"), ".", "")
	marker := "/tmp/am-paste-nosubmit-" + id
	t.Cleanup(func() { os.Remove(marker) })

	text := "first line\nsecond line\n"
	// -r keeps the buffer's own linefeeds, so the pane reads the paste exactly
	// as it was written. A carriage return here would arrive as a typed Enter
	// inside the markers, which an agent's paste detection can take as a submit.
	want := "\x1b[200~first line\nsecond line\n\x1b[201~"
	command := "stty raw -echo; printf '\\033[?2004h" + pasteReady + "'; dd bs=1 count=" +
		strconv.Itoa(len(want)+1) + " of=" + ShellQuote(marker) + " 2>/dev/null"
	if err := driver.Create(id, paneDir(), command, nil, 0, 0); err != nil {
		t.Fatalf("Create: %v", err)
	}
	t.Cleanup(func() { driver.Kill(id) })

	waitForPane(t, driver, id, pasteReady)
	if err := driver.Paste(id, text); err != nil {
		t.Fatalf("Paste: %v", err)
	}

	testenv.WaitFor(2*time.Second, func() bool {
		got, err := os.ReadFile(marker)
		return err == nil && string(got) == want
	})
	if got, _ := os.ReadFile(marker); string(got) != want {
		t.Fatalf("pane input = %q, want bracketed paste %q", got, want)
	}
	// dd is still waiting for one more byte; a stray Enter would land now.
	time.Sleep(300 * time.Millisecond)
	if got, _ := os.ReadFile(marker); string(got) != want {
		t.Fatalf("pane received extra input after the paste: %q", got)
	}
}

// tmux keeps paste buffers per server, where the manager and every agent's MCP
// process paste side by side.
func TestPasteBufferNamesDifferAcrossProcesses(t *testing.T) {
	testenv.SkipPOSIXShell(t)
	dir := t.TempDir()
	callLog := dir + "/calls"
	stub := dir + "/tmux"
	script := "#!/bin/sh\ncase \"$3\" in load-buffer) echo \"$5\" >> " + callLog + ";; esac\n"
	if err := os.WriteFile(stub, []byte(script), 0o700); err != nil {
		t.Fatalf("stub: %v", err)
	}
	driver := &Driver{bin: stub, socket: testSocket}
	for range 2 {
		if err := <-startOtherProcess(t, driver, "paste", "x1"); err != nil {
			t.Fatalf("other process: %v", err)
		}
	}
	loaded := map[string]bool{}
	for _, name := range readCalls(t, callLog) {
		if loaded[name] {
			t.Fatalf("two pastes loaded buffer %s", name)
		}
		loaded[name] = true
	}
}

// A human send and an automatic delivery to one pane each paste and then
// press Enter. Interleaved, the second paste lands before the first Enter and
// both texts submit as one prompt.
func TestSendTextHoldsASecondSendToThePaneUntilTheFirstSubmits(t *testing.T) {
	testenv.SkipPOSIXShell(t)
	dir := t.TempDir()
	callLog := dir + "/calls"
	held := dir + "/held"
	release := dir + "/release"
	stub := dir + "/tmux"
	// The first paste blocks inside its send until the test releases it.
	script := "#!/bin/sh\necho \"$*\" >> " + callLog + "\n" +
		"case \"$*\" in *paste-buffer*)\n" +
		"  [ -e " + held + " ] && exit 0\n" +
		"  : > " + held + "\n" +
		"  while [ ! -e " + release + " ]; do sleep 0.01; done;;\nesac\nexit 0\n"
	if err := os.WriteFile(stub, []byte(script), 0o700); err != nil {
		t.Fatalf("stub: %v", err)
	}
	unblock := func() { _ = os.WriteFile(release, nil, 0o600) }
	t.Cleanup(unblock)
	automatic := &Driver{bin: stub, socket: testSocket}
	human := &Driver{bin: stub, socket: testSocket}

	automaticDone := make(chan error, 1)
	go func() {
		_, err := automatic.SendTextContext(context.Background(), "x1", "automatic delivery")
		automaticDone <- err
	}()
	if !testenv.WaitFor(2*time.Second, func() bool {
		_, err := os.Stat(held)
		return err == nil
	}) {
		t.Fatal("the automatic paste never started")
	}
	humanDone := make(chan error, 1)
	go func() {
		_, err := human.SendTextResult("x1", "human quick send")
		humanDone <- err
	}()
	// Long enough for a send that does not wait to reach the pane.
	for deadline := time.Now().Add(300 * time.Millisecond); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if logged, _ := os.ReadFile(callLog); strings.Count(string(logged), "load-buffer") > 1 {
			break
		}
	}
	unblock()
	if err := <-automaticDone; err != nil {
		t.Fatalf("automatic send: %v", err)
	}
	if err := <-humanDone; err != nil {
		t.Fatalf("human send: %v", err)
	}

	logged, err := os.ReadFile(callLog)
	if err != nil {
		t.Fatalf("read call log: %v", err)
	}
	calls := strings.Split(string(logged), "\n")
	firstEnter := slices.IndexFunc(calls, func(call string) bool { return strings.HasSuffix(call, " Enter") })
	if firstEnter < 0 {
		t.Fatalf("no Enter sent, calls:\n%s", logged)
	}
	if loads := strings.Count(strings.Join(calls[:firstEnter], "\n"), "load-buffer"); loads != 1 {
		t.Fatalf("%d pastes reached the pane before the first Enter, calls:\n%s", loads, logged)
	}
}

func TestSubmitTextDoesNotConfirmEchoInAChangedFrame(t *testing.T) {
	testenv.SkipPOSIXShell(t)
	dir := t.TempDir()
	pasted := ShellQuote(dir + "/pasted")
	submit := ShellQuote(dir + "/submit")
	stub := dir + "/tmux"
	script := "#!/bin/sh\ncase \"$*\" in\n" +
		"*capture-pane*) printf '0,0\\n'; " +
		"if [ -f " + pasted + " ]; then printf '❯ Ask your question about ordering\\n'; else printf '❯\\n'; fi; " +
		"if [ -f " + submit + " ]; then printf 'footer redrew\\n'; fi;;\n" +
		"*paste-buffer*) touch " + pasted + ";;\n" +
		"*send-keys*) touch " + submit + ";;\nesac\n"
	testenv.Must(t, os.WriteFile(stub, []byte(script), 0o700))
	driver := &Driver{bin: stub, socket: testSocket}

	ctx, cancel := context.WithTimeout(context.Background(), CommandTimeout)
	defer cancel()
	result, err := driver.SubmitTextContext(ctx, "x1", "Ask your question about ordering", func(styled string, _ int) (string, bool, bool) {
		row, _, _ := strings.Cut(styled, "\n")
		return row, false, false
	})
	if !errors.Is(err, errSubmitUnconfirmed) || result.Phase != SendPhaseSubmitStarted {
		t.Fatalf("held echo: phase %v, error %v", result.Phase, err)
	}
}

func TestSubmitTextWaitsForAPasteDrawnAfterOneSecond(t *testing.T) {
	testenv.SkipPOSIXShell(t)
	dir := t.TempDir()
	submit := dir + "/submit"
	stub := dir + "/tmux"
	script := "#!/bin/sh\ncase \"$*\" in\n" +
		"*capture-pane*) printf '0,0\\n';;\n" +
		"*send-keys*) touch " + ShellQuote(submit) + ";;\nesac\n"
	testenv.Must(t, os.WriteFile(stub, []byte(script), 0o700))
	driver := &Driver{bin: stub, socket: testSocket}
	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), CommandTimeout)
	defer cancel()
	result, err := driver.SubmitTextContext(ctx, "x1", "delayed draft", func(string, int) (string, bool, bool) {
		if _, err := os.Stat(submit); err == nil {
			return "", false, false
		}
		if time.Since(start) >= 1250*time.Millisecond {
			return "delayed draft", true, false
		}
		return "", false, false
	})
	if err != nil || result.Phase != SendPhaseSubmitted {
		t.Fatalf("late echo: phase %v, error %v", result.Phase, err)
	}
}

func TestSubmitTextDoesNotPressEnterIntoANewSurface(t *testing.T) {
	testenv.SkipPOSIXShell(t)
	for _, tc := range []struct {
		name, draft, next string
		drafted, waiting  bool
		confirmed         bool
	}{
		{"settings menu", "/settings", "Auto-compact (true)", true, false, false},
		{"confirmation", "open tool menu", "❯ 1. Yes", true, true, false},
		{"new hint containing the prompt", "follow-up", "Add a follow-up", false, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			pasted, entered := ShellQuote(dir+"/pasted"), ShellQuote(dir+"/entered")
			stub := dir + "/tmux"
			script := "#!/bin/sh\ncase \"$*\" in\n" +
				"*capture-pane*) printf '0,0\\n'; " +
				"if [ -f " + entered + " ]; then printf '%s\\n' " + ShellQuote(tc.next) +
				"; elif [ -f " + pasted + " ]; then printf '%s\\n' " + ShellQuote(tc.draft) +
				"; else printf 'empty composer\\n'; fi;;\n" +
				"*paste-buffer*) touch " + pasted + ";;\n" +
				"*send-keys*) echo Enter >> " + entered + ";;\nesac\n"
			testenv.Must(t, os.WriteFile(stub, []byte(script), 0o700))
			driver := &Driver{bin: stub, socket: testSocket}
			ctx, cancel := context.WithTimeout(context.Background(), CommandTimeout)
			defer cancel()
			observe := func(styled string, _ int) (string, bool, bool) {
				row := strings.TrimSpace(styled)
				if row == tc.next {
					return row, tc.drafted, tc.waiting
				}
				return row, row == tc.draft, false
			}
			result, err := driver.SubmitTextContext(ctx, "x1", tc.draft, observe)
			if tc.confirmed {
				if err != nil || result.Phase != SendPhaseSubmitted {
					t.Fatalf("new hint: phase %v, err %v", result.Phase, err)
				}
			} else if !errors.Is(err, errSubmitUnconfirmed) || result.Phase != SendPhaseSubmitStarted {
				t.Fatalf("changed surface: phase %v, err %v", result.Phase, err)
			}
			if tc.waiting {
				second, err := driver.SubmitTextContext(ctx, "x1", "unrelated paste", observe)
				if !errors.Is(err, ErrPaneDialog) || second.PasteMayHaveStarted() {
					t.Fatalf("send into open dialog: phase %v, err %v", second.Phase, err)
				}
			}
			enters, err := os.ReadFile(dir + "/entered")
			testenv.Must(t, err)
			if string(enters) != "Enter\n" {
				t.Fatalf("the new surface received more than one Enter: %q", enters)
			}
		})
	}
}

func TestStrandedPasteSurvivesASecondDriver(t *testing.T) {
	testenv.SkipPOSIXShell(t)
	driver := requireTmux(t)
	id := "remember-paste"
	command := `sh -c 'stty raw -echo; printf "\033[?2004hready\r\n"; ` +
		`start=$(printf "\033[200~"); end=$(printf "\033[201~"); paste=""; ` +
		`while :; do chunk=$(dd bs=65536 count=1 2>/dev/null); ` +
		`[ "$chunk" = "$(printf "\r")" ] && continue; paste=$paste$chunk; ` +
		`case "$paste" in *"$end") paste=${paste#"$start"}; printf "%s" "${paste%"$end"}"; paste="";; esac; done'`
	testenv.Must(t, driver.Create(id, paneDir(), command, nil, 80, 24))
	t.Cleanup(func() { _ = driver.Kill(id) })
	if !testenv.WaitFor(time.Second, func() bool {
		pane, _ := driver.CapturePane(id)
		return strings.Contains(pane, "ready")
	}) {
		t.Fatal("pane did not start")
	}

	// Treat the line as a placeholder on purpose. The only evidence it
	// remains is the exact input captured before Enter and its pane option.
	observe := func(styled string, y int) (string, bool, bool) {
		rows := strings.Split(styled, "\n")
		return rows[y], false, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), CommandTimeout)
	defer cancel()
	sent, err := driver.SubmitTextContext(ctx, id, "Ask Codex to do anything about ordering", observe)
	if !errors.Is(err, ErrUnsubmitted) || !sent.PasteStillHeld {
		t.Fatalf("stranded paste = %+v, %v", sent, err)
	}
	other, err := NewWithSocket(driver.SocketName())
	testenv.Must(t, err)
	sent, err = other.SubmitTextContext(context.Background(), id, "independent second", observe)
	if !errors.Is(err, ErrComposerOccupied) || sent.PasteMayHaveStarted() {
		t.Fatalf("send over retained paste = %+v, %v", sent, err)
	}
	pane, err := driver.CapturePane(id)
	testenv.Must(t, err)
	if strings.Contains(pane, "independent second") {
		t.Fatalf("second paste reached the pane: %q", pane)
	}
}
