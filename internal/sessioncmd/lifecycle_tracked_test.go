package sessioncmd

import (
	"strings"
	"testing"

	"github.com/YoanWai/agent-manager/internal/testenv"
)

// A terminal opened from inside a session while that session is archived
// queues behind the archive and is refused under the archived parent,
// instead of landing between archive's read of the parent's terminals and
// its write of the parent, where it would stay live under an archived row.
func TestTerminalCreateQueuesBehindArchiveOfItsParent(t *testing.T) {
	h := newSessionHarness(t)
	target, err := h.sessions.Create("", CreateSessionOptions{Name: "worker"})
	testenv.Must(t, err)
	runtime := harnessRuntime(t, h)
	var created <-chan error
	runtime.Snapshot = func(id, pane string) error {
		if id == target.ID && created == nil {
			// The command opens its own store and cannot share the lifecycle's handle.
			created = waitsForLifecycle(t, func() error {
				_, err := h.terminals.Create(target.ID, CreateTerminalOptions{Name: "race"})
				return err
			})
		}
		return h.store.SetSnapshot(id, pane)
	}
	lifecycle, err := NewLifecycle(runtime)
	testenv.Must(t, err)
	_, err = lifecycle.SetArchivedForSession("", target.ID, true, CLIVocabulary())
	testenv.Must(t, err)
	if created == nil {
		t.Fatal("did not open a terminal before archive finished")
	}
	if err := <-created; err == nil || !strings.Contains(err.Error(), "is archived") {
		t.Fatalf("terminal queued behind archive = %v, want it refused under the archived parent", err)
	}
	children, err := h.store.Children(target.ID)
	testenv.Must(t, err)
	if len(children) != 0 {
		t.Fatalf("archived parent gained terminals %+v", children)
	}
	panes, err := h.driver.Panes()
	testenv.Must(t, err)
	for id := range panes {
		row, err := h.store.Get(id)
		if err != nil {
			t.Fatalf("pane %s runs with no row: %v", id, err)
		}
		if row.Archived {
			t.Fatalf("archived row %s kept its pane", row.Name)
		}
	}
}
