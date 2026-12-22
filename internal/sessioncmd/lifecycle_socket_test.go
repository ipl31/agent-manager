package sessioncmd

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/YoanWai/agent-manager/internal/tmux"

	"github.com/YoanWai/agent-manager/internal/testenv"
)

func TestCommandArchiveStampsUnstampedTerminalSoItArchivesAgain(t *testing.T) {
	h := newSessionHarness(t)
	target, err := h.sessions.Create("", CreateSessionOptions{Name: "parent"})
	testenv.Must(t, err)
	child, err := h.terminals.Create(target.ID, CreateTerminalOptions{})
	testenv.Must(t, err)
	testenv.Must(t, h.store.SetTmuxSocket(child.ID, ""))

	_, err = h.sessions.Archive("", target.ID, true)
	testenv.Must(t, err)
	row, err := h.store.Get(child.ID)
	testenv.Must(t, err)
	if !row.Archived || row.TmuxSocket != h.driver.SocketPath() || h.driver.Exists(child.ID) {
		t.Fatalf("archived terminal = %+v, running=%v; want it stamped with %s", row, h.driver.Exists(child.ID), h.driver.SocketPath())
	}

	_, err = h.sessions.Archive("", target.ID, false)
	testenv.Must(t, err)
	_, err = h.sessions.Revive("", target.ID)
	testenv.Must(t, err)
	_, err = h.sessions.Archive("", target.ID, true)
	testenv.Must(t, err)
	for _, id := range []string{target.ID, child.ID} {
		row, err := h.store.Get(id)
		testenv.Must(t, err)
		if !row.Archived || h.driver.Exists(id) {
			t.Errorf("second archive left %s archived=%v running=%v", row.Name, row.Archived, h.driver.Exists(id))
		}
	}
}

func TestCommandArchiveStopsNothingWhenItCannotStampATerminal(t *testing.T) {
	h := newSessionHarness(t)
	target, err := h.sessions.Create("", CreateSessionOptions{Name: "parent"})
	testenv.Must(t, err)
	child, err := h.terminals.Create(target.ID, CreateTerminalOptions{})
	testenv.Must(t, err)
	testenv.Must(t, h.store.SetTmuxSocket(child.ID, ""))
	db, err := sql.Open("sqlite", filepath.Join(h.sessions.configDir, "state.db"))
	testenv.Must(t, err)
	defer db.Close()
	_, err = db.Exec(fmt.Sprintf(`CREATE TRIGGER refuse_stamp BEFORE UPDATE OF tmux_socket ON sessions
		WHEN NEW.id = '%s' BEGIN SELECT RAISE(ABORT, 'stamp refused'); END`, child.ID))
	testenv.Must(t, err)

	if _, err := h.sessions.Archive("", target.ID, true); err == nil || !strings.Contains(err.Error(), "stamp refused") {
		t.Fatalf("archive with a refused stamp: %v", err)
	}
	for _, id := range []string{target.ID, child.ID} {
		row, err := h.store.Get(id)
		testenv.Must(t, err)
		if row.Archived || !h.driver.Exists(id) {
			t.Errorf("refused stamp changed %s: archived=%v running=%v", row.Name, row.Archived, h.driver.Exists(id))
		}
	}
}

func TestCommandArchiveOfParentRevivedOnAnotherSocket(t *testing.T) {
	h := newSessionHarness(t)
	target, err := h.sessions.Create("", CreateSessionOptions{Name: "parent"})
	testenv.Must(t, err)
	child, err := h.terminals.Create(target.ID, CreateTerminalOptions{})
	testenv.Must(t, err)
	_, err = h.sessions.Archive("", target.ID, true)
	testenv.Must(t, err)
	_, err = h.sessions.Archive("", target.ID, false)
	testenv.Must(t, err)

	other, err := tmux.NewWithSocket(h.driver.SocketName() + "-other")
	testenv.Must(t, err)
	t.Cleanup(func() { _ = other.Kill(target.ID) })
	runtime := harnessRuntime(t, h)
	runtime.Driver = other
	elsewhere, err := NewLifecycle(runtime)
	testenv.Must(t, err)
	row, err := h.store.Get(target.ID)
	testenv.Must(t, err)
	_, err = elsewhere.Revive(row, PaneSize{80, 24})
	testenv.Must(t, err)
	for id, socket := range map[string]string{target.ID: other.SocketPath(), child.ID: h.driver.SocketPath()} {
		row, err := h.store.Get(id)
		testenv.Must(t, err)
		if row.TmuxSocket != socket {
			t.Fatalf("%s stamped %q, want %q", row.Name, row.TmuxSocket, socket)
		}
	}

	if _, err := h.sessions.Archive("", target.ID, true); err == nil ||
		!strings.Contains(err.Error(), target.Name+" belongs to another tmux socket") {
		t.Fatalf("archive from the old socket of a parent live on another: %v", err)
	}
	if !other.Exists(target.ID) {
		t.Fatal("refused archive stopped the parent")
	}

	_, err = elsewhere.SetArchivedForSession("", target.ID, true, CLIVocabulary())
	testenv.Must(t, err)
	for _, id := range []string{target.ID, child.ID} {
		row, err := h.store.Get(id)
		testenv.Must(t, err)
		if !row.Archived || other.Exists(id) || h.driver.Exists(id) {
			t.Errorf("archive on the reviving socket left %s archived=%v", row.Name, row.Archived)
		}
	}
}
