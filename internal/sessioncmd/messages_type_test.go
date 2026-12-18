package sessioncmd

import (
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/YoanWai/agent-manager/internal/config"
	"github.com/YoanWai/agent-manager/internal/testenv"
	"github.com/YoanWai/agent-manager/internal/tmux"
)

// The user's quick bar on another machine types into the pane at once, as
// the local one does: nothing is queued, and a repeat goes in again.
func TestTypeSubmitsThePromptInThePaneAtOnce(t *testing.T) {
	h := newSessionHarness(t)
	if err := h.store.SetAcked(h.caller.ID, true); err != nil {
		t.Fatalf("SetAcked: %v", err)
	}
	typed, err := h.sessions.Type("", h.caller.ID, "echo typed-$((40+2))")
	if err != nil {
		t.Fatalf("Type: %v", err)
	}
	if typed.ID != h.caller.ID || !typed.Running {
		t.Fatalf("typed row = %+v", typed)
	}
	waitForSessionOutput(t, h.sessions, "", h.caller.ID, "typed-42")
	if queued, err := h.store.QueuedCount(h.caller.ID); err != nil || queued != 0 {
		t.Fatalf("Type queued %d messages (%v)", queued, err)
	}
	row, err := h.store.Get(h.caller.ID)
	if err != nil || row.Acked || row.LastPrompt != "echo typed-$((40+2))" {
		t.Fatalf("row after Type = acked %v prompt %q (%v)", row.Acked, row.LastPrompt, err)
	}
	if _, err := h.sessions.Type("", h.caller.ID, "echo typed-$((40+2))"); err != nil {
		t.Fatalf("the same prompt again: %v", err)
	}
}

func TestTypeRefusesACallingSessionAndAnUnreachableTarget(t *testing.T) {
	h := newSessionHarness(t)
	worker := h.addSessionRow(t, "worker")
	if _, err := h.sessions.Type(worker, h.caller.ID, "hi"); err == nil || !strings.Contains(err.Error(), "send_session") {
		t.Fatalf("Type from a session = %v, want it pointed at send", err)
	}
	if _, err := h.sessions.Type("", h.caller.ID, "  "); err == nil || err.Error() != "prompt cannot be empty" {
		t.Fatalf("an empty prompt = %v", err)
	}
	if _, err := h.sessions.Type("", worker, "hi"); err == nil || !strings.Contains(err.Error(), "is not running") {
		t.Fatalf("a session with no pane = %v", err)
	}
	terminal, err := h.terminals.Create("", CreateTerminalOptions{})
	if err != nil {
		t.Fatalf("Create terminal: %v", err)
	}
	if _, err := h.sessions.Type("", terminal.ID, "ls"); err == nil || !strings.Contains(err.Error(), "is a terminal, not an agent") {
		t.Fatalf("Type at a terminal = %v", err)
	}
}

func TestTypeReportsAStrandedPasteAndKeepsLaterPromptsSeparate(t *testing.T) {
	testenv.SkipPOSIXShell(t)
	h := newSessionHarness(t)
	id := h.addSessionRow(t, "stranded")
	h.sessions.loadConfig = config.Default
	testenv.Must(t, h.store.UpdateTool(id, "claude"))
	fixture, err := filepath.Abs("../execution/testdata/claude/2.1.332")
	testenv.Must(t, err)
	command := "sh " + tmux.ShellQuote(filepath.Join(fixture, "fake-claude.sh")) + " " + tmux.ShellQuote(fixture) + " plain 0"
	testenv.Must(t, h.driver.Create(id, h.caller.Cwd, command, nil, 200, 50))
	waitForSessionOutput(t, h.sessions, "", id, "Try ")

	_, err = h.sessions.Type("", id, "first prompt\nsecond line")
	var ambiguous *MayHaveReachedError
	if !errors.As(err, &ambiguous) || !errors.Is(err, tmux.ErrUnsubmitted) {
		t.Fatalf("stranded paste = %v", err)
	}
	before, err := h.driver.CapturePane(id)
	testenv.Must(t, err)
	if !strings.Contains(before, "[Pasted text") {
		t.Fatalf("paste vanished from the pane: %q", before)
	}
	if _, err := h.sessions.Type("", id, "another prompt"); !errors.Is(err, tmux.ErrComposerOccupied) || errors.As(err, &ambiguous) {
		t.Fatalf("next prompt = %v, want refusal before paste", err)
	}
	after, err := h.driver.CapturePane(id)
	testenv.Must(t, err)
	if before != after {
		t.Fatalf("the next prompt altered the occupied pane: %q", after)
	}
	row, err := h.store.Get(id)
	testenv.Must(t, err)
	if row.LastPrompt != "" {
		t.Fatalf("recorded an unsubmitted prompt: %q", row.LastPrompt)
	}
}

func TestTypeKeepsAConfirmedPromptOffTheBarWhenRecordingFails(t *testing.T) {
	h := newSessionHarness(t)
	db, err := sql.Open("sqlite", filepath.Join(h.sessions.configDir, "state.db"))
	testenv.Must(t, err)
	t.Cleanup(func() { db.Close() })
	_, err = db.Exec(`CREATE TRIGGER reject_quick_receipt BEFORE UPDATE OF last_prompt ON sessions
		BEGIN SELECT RAISE(ABORT, 'receipt rejected'); END`)
	testenv.Must(t, err)

	_, err = h.sessions.Type("", h.caller.ID, "echo receipt-$((4+2))")
	var sent *MayHaveReachedError
	if !errors.As(err, &sent) || !strings.Contains(err.Error(), "receipt rejected") {
		t.Fatalf("confirmed prompt with failed metadata = %v", err)
	}
	waitForSessionOutput(t, h.sessions, "", h.caller.ID, "receipt-6")
}
