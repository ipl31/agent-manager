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
