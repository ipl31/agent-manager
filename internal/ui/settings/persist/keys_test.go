package persist

import (
	"errors"
	"testing"

	"github.com/YoanWai/agent-manager/internal/keybind"
	uisettings "github.com/YoanWai/agent-manager/internal/ui/settings"
	tea "github.com/charmbracelet/bubbletea"
)

type keysRoot struct {
	saved []keybind.Table
	err   string
}

func (r *keysRoot) ReportErr(text string) { r.err = text }

func (r *keysRoot) SaveKeys(tables []keybind.Table) tea.Cmd {
	r.saved = tables
	return nil
}

// A queued save moves only its own actions in its own scope, and the last
// one queued for an action wins.
func TestExpectedMovesTheQueuedActionsOfEachScope(t *testing.T) {
	session, list := keybind.DefaultSession(), keybind.DefaultList()
	off := keybind.Binding{}
	first := uisettings.KeyChange{Table: list.With(keybind.Help, off).With(keybind.Quit, off), Actions: []string{keybind.Help, keybind.Quit}}
	last := uisettings.KeyChange{Table: list, Actions: []string{keybind.Quit}}
	got := Expected([]keybind.Table{session, list}, []KeysRequest{{Changes: []uisettings.KeyChange{first}}, {Changes: []uisettings.KeyChange{last}}})
	if !sameTable(got[0], session) || !sameTable(got[1], list.With(keybind.Help, off)) {
		t.Fatalf("expected help off and quit back on q, got help %q quit %q", got[1].Binding(keybind.Help).Label(), got[1].Binding(keybind.Quit).Label())
	}
}

// A failed write still puts the tables that landed to work, as the store
// returned them.
func TestApplyKeysAppliesTheCommittedTables(t *testing.T) {
	root := &keysRoot{}
	ApplyKeys(root, KeysResult{Tables: []keybind.Table{keybind.DefaultList()}}, errors.New("scripted"))
	if len(root.saved) != 1 || root.saved[0].Scope() != keybind.ScopeList || root.err != "scripted" {
		t.Fatalf("saved %v, err %q", root.saved, root.err)
	}
}

// A key save writes its tables in request order and stops on the first
// failure.
func TestRunKeysCommitsInRequestOrder(t *testing.T) {
	var order []string
	save := func(change uisettings.KeyChange) (keybind.Table, error) {
		order = append(order, change.Table.Scope())
		if change.Table.Scope() == keybind.ScopeList {
			return keybind.Table{}, errors.New("scripted list failure")
		}
		return change.Table, nil
	}
	result, err := RunKeys(KeysRequest{Changes: []uisettings.KeyChange{
		{Table: keybind.DefaultSession(), Actions: []string{keybind.Detach}},
		{Table: keybind.DefaultList(), Actions: []string{keybind.Help}},
		{Table: keybind.DefaultSession(), Actions: []string{keybind.Review}},
	}}, save)
	if err == nil {
		t.Fatal("expected the list write to fail")
	}
	if len(result.Tables) != 1 {
		t.Fatalf("committed %d tables, want only the session", len(result.Tables))
	}
	if len(order) != 2 || order[0] != keybind.ScopeSession || order[1] != keybind.ScopeList {
		t.Fatalf("write order %v, want session then list, then stop", order)
	}
}

func sameTable(a, b keybind.Table) bool {
	if a.Scope() != b.Scope() {
		return false
	}
	for _, action := range a.Actions() {
		if a.Binding(action.Name).Label() != b.Binding(action.Name).Label() {
			return false
		}
	}
	return true
}
