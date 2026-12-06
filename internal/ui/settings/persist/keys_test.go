package persist

import (
	"errors"
	"slices"
	"testing"

	"github.com/YoanWai/agent-manager/internal/keybind"
	"github.com/YoanWai/agent-manager/internal/store"
	uisettings "github.com/YoanWai/agent-manager/internal/ui/settings"
	tea "github.com/charmbracelet/bubbletea"
)

type keysRoot struct {
	saved   []keybind.Table
	adopted []string
	err     string
}

func (r *keysRoot) AdoptKeys(scopes []string) { r.adopted = scopes }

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

// A queued change the store will refuse moves nothing, and the rest of
// its request never runs, so the projection stays a valid table.
func TestExpectedSkipsAChangeTheStoreWillRefuse(t *testing.T) {
	session, list := keybind.DefaultSession(), keybind.DefaultList()
	clash := session.With(keybind.Detach, session.Binding(keybind.Review))
	refused := uisettings.KeyChange{Table: clash, Actions: []string{keybind.Detach}}
	after := uisettings.KeyChange{Table: list.With(keybind.Help, keybind.Binding{}), Actions: []string{keybind.Help}}
	got := Expected([]keybind.Table{session, list}, []KeysRequest{{Changes: []uisettings.KeyChange{refused, after}}})
	if !sameTable(got[0], session) || !sameTable(got[1], list) {
		t.Fatalf("expected both tables unmoved, got detach %q help %q", got[0].Binding(keybind.Detach).Label(), got[1].Binding(keybind.Help).Label())
	}
}

// A failed write still puts the tables that landed to work, as the store
// returned them, and re-bases the picker on every table the request wrote,
// the one that failed included.
func TestApplyKeysAppliesTheCommittedTables(t *testing.T) {
	root := &keysRoot{}
	request := KeysRequest{Changes: []uisettings.KeyChange{{Table: keybind.DefaultList()}, {Table: keybind.DefaultSession()}}}
	ApplyKeys(root, request, KeysResult{Tables: []keybind.Table{keybind.DefaultList()}}, errors.New("scripted"))
	if len(root.saved) != 1 || root.saved[0].Scope() != keybind.ScopeList || root.err != "scripted" {
		t.Fatalf("saved %v, err %q", root.saved, root.err)
	}
	if !slices.Equal(root.adopted, []string{keybind.ScopeList, keybind.ScopeSession}) {
		t.Fatalf("adopted %v, want both scopes the request wrote", root.adopted)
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

// A refusal leads with both actions and the key, keeps the table the store
// read, and counts the tables only when some of the save landed.
func TestRunKeysNamesARefusalByItsKeyAndActions(t *testing.T) {
	list := keybind.DefaultList()
	stored := list.With(keybind.Quit, keybind.Keys(mustKey(t, "Q")))
	clash := list.With(keybind.NewSession, keybind.Keys(mustKey(t, "Q")))
	refuse := func(change uisettings.KeyChange) (keybind.Table, error) {
		if change.Table.Scope() == keybind.ScopeSession {
			return keybind.DefaultSession(), nil
		}
		return keybind.Table{}, &store.KeysRefused{Stored: stored, Err: stored.With(keybind.NewSession, change.Table.Binding(keybind.NewSession)).Validate()}
	}
	listChange := uisettings.KeyChange{Table: clash, Actions: []string{keybind.NewSession}}
	sessionChange := uisettings.KeyChange{Table: keybind.DefaultSession(), Actions: []string{keybind.Detach}}
	for _, tc := range []struct {
		name    string
		changes []uisettings.KeyChange
		want    string
		tables  int
	}{
		{"alone", []uisettings.KeyChange{listChange}, "quit has Q; new_session not saved (list keys)", 1},
		{"after a landed table", []uisettings.KeyChange{sessionChange, listChange}, "quit has Q; new_session not saved (list keys; 1 of 2 tables saved)", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result, err := RunKeys(KeysRequest{Changes: tc.changes}, refuse)
			if err == nil || err.Error() != tc.want {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
			if len(result.Tables) != tc.tables || !sameTable(result.Tables[len(result.Tables)-1], stored) {
				t.Fatalf("tables = %d, want %d ending on the stored list", len(result.Tables), tc.tables)
			}
		})
	}
}

// A failure that is not a refusal adopts nothing, even with a table beside
// it: the store kept none of the write.
func TestRunKeysAdoptsNothingFromAFailedWrite(t *testing.T) {
	failed := func(change uisettings.KeyChange) (keybind.Table, error) {
		return change.Table, errors.New("commit failed")
	}
	moved := keybind.DefaultList().With(keybind.Quit, keybind.Keys(mustKey(t, "f12")))
	result, err := RunKeys(KeysRequest{Changes: []uisettings.KeyChange{{Table: moved, Actions: []string{keybind.Quit}}}}, failed)
	if err == nil || len(result.Tables) != 0 {
		t.Fatalf("tables = %d, err = %v; want none adopted and the error", len(result.Tables), err)
	}
}

// A refusal of one table fits an 80-column error bar, after its mark and
// a space, for the longest action names and default key each table holds.
func TestKeyRefusalFitsEightyColumns(t *testing.T) {
	for _, table := range []keybind.Table{keybind.DefaultSession(), keybind.DefaultList(), keybind.DefaultReview()} {
		var names []string
		var key keybind.Key
		for _, action := range table.Actions() {
			names = append(names, action.Name)
			for _, bound := range table.Binding(action.Name).Keys() {
				if len(bound.String()) > len(key.String()) {
					key = bound
				}
			}
		}
		slices.SortFunc(names, func(a, b string) int { return len(b) - len(a) })
		conflict := &keybind.ConflictError{Scope: table.Scope(), Key: key, Owner: names[0], Action: names[1]}
		text := keySaveError(uisettings.KeyChange{Actions: names[1:2]}, conflict, 0, 1).Error()
		if len(text) > 78 {
			t.Fatalf("%q is %d columns", text, len(text))
		}
	}
}

func mustKey(t *testing.T, spec string) keybind.Key {
	t.Helper()
	key, err := keybind.Parse(spec)
	if err != nil {
		t.Fatal(err)
	}
	return key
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
