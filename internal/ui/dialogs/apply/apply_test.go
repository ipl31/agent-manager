package apply

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/YoanWai/agent-manager/internal/store"

	"github.com/YoanWai/agent-manager/internal/testenv"
)

func openStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func TestRenameCommitsGroupStagesInOrder(t *testing.T) {
	st := openStore(t)
	if err := st.CreateGroup("old/inner", ""); err != nil {
		t.Fatalf("create group: %v", err)
	}
	dir := t.TempDir()
	id := "kid"
	if err := st.CreateSession(store.Session{ID: id, Name: "kid", Tool: "claude", Cwd: dir, Group: "old/inner"}); err != nil {
		t.Fatalf("create session: %v", err)
	}

	sources := Sources{Store: st, Panes: noPanes{}}
	outcome, err := Rename(sources, fixedProbe{dir: dir, ok: true}, Request{
		Kind:     Group,
		OldGroup: "old",
		NewGroup: "fresh",
		Dir:      dir,
		Worktree: "on",
		Name:     "fresh",
	})
	if err != nil {
		t.Fatalf("rename: %v", err)
	}
	if !outcome.GroupRenamed || !outcome.PathSet || !outcome.WorktreeSet {
		t.Fatalf("stages not all committed: %+v", outcome)
	}
	if len(outcome.Sessions) != 1 || outcome.Sessions[0].Group != "fresh/inner" {
		t.Fatalf("relabel set wrong: %+v", outcome.Sessions)
	}
	groups, _ := st.Groups()
	seen := map[string]bool{}
	for _, group := range groups {
		seen[group.Name] = true
	}
	if !seen["fresh"] || !seen["fresh/inner"] {
		t.Fatalf("store not renamed: %v", groups)
	}
}

func TestRenameRefusesAReplacedRow(t *testing.T) {
	st := openStore(t)
	id := "kept"
	if err := st.CreateSession(store.Session{ID: id, Name: "before", Tool: "claude", Cwd: t.TempDir()}); err != nil {
		t.Fatalf("create session: %v", err)
	}
	captured, err := st.Get(id)
	testenv.Must(t, err)
	captured.TmuxSocket = "elsewhere"

	_, err = Rename(Sources{Store: st, Panes: noPanes{}}, fixedProbe{}, Request{
		Kind:   Session,
		SessID: id,
		Sess:   captured,
		Name:   "after",
	})
	if err == nil || !strings.Contains(err.Error(), "was replaced") {
		t.Fatalf("replaced target error = %v", err)
	}
	stored, err := st.Get(id)
	if err != nil || stored.Name != "before" {
		t.Fatalf("replaced target renamed to %q, %v", stored.Name, err)
	}
}

func TestForkMintsTheChildItFrozenRequestNames(t *testing.T) {
	request := ForkRequest{Source: store.Session{ID: "source", PendingInputs: []string{"first"}}}
	request.MintChildID()
	if request.ChildID == "" {
		t.Fatal("minted fork has no child id")
	}
	copied := request.Copy()
	request.Source.PendingInputs[0] = "changed"
	if copied.Source.PendingInputs[0] != "first" {
		t.Fatal("copy retained mutable source aliases")
	}
}

// noPanes stands for a manager whose panes are gone.
type noPanes struct{}

func (noPanes) Exists(string) bool            { return false }
func (noPanes) SetLabel(string, string) error { return errors.New("no pane") }

// fixedProbe answers the directory questions with one known path.
type fixedProbe struct {
	dir string
	ok  bool
}

func (p fixedProbe) Resolve(string, []string) (string, bool) { return p.dir, p.ok }
