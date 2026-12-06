package persist

import (
	"errors"
	"fmt"
	"slices"

	"github.com/YoanWai/agent-manager/internal/keybind"
	"github.com/YoanWai/agent-manager/internal/store"
	uisettings "github.com/YoanWai/agent-manager/internal/ui/settings"
	tea "github.com/charmbracelet/bubbletea"
)

// KeySaver writes the moved actions of one table over what the store holds
// and returns the table the store holds once the write commits. A refusal
// is a *store.KeysRefused carrying the table as it stands; any other error
// leaves nothing to adopt. Tests script a failing write through it.
type KeySaver func(change uisettings.KeyChange) (keybind.Table, error)

// KeysRequest is the actions the picker moved, per table, in the order they
// commit.
type KeysRequest struct {
	Changes []uisettings.KeyChange
}

// KeysResult is the tables as the store holds them after each write it
// reached: those that landed, in request order, then the one it refused,
// unchanged. A failure stops the save.
type KeysResult struct {
	Tables []keybind.Table
}

type KeysRoot interface {
	ReportErr(text string)
	SaveKeys(tables []keybind.Table) tea.Cmd
	AdoptKeys(scopes []string)
}

// Scopes is the tables the request writes, in the order they commit.
func (r KeysRequest) Scopes() []string {
	scopes := make([]string, 0, len(r.Changes))
	for _, change := range r.Changes {
		scopes = append(scopes, change.Table.Scope())
	}
	return scopes
}

func RunKeys(request KeysRequest, save KeySaver) (KeysResult, error) {
	result := KeysResult{}
	for _, change := range request.Changes {
		stored, err := save(change)
		if err != nil {
			saved := len(result.Tables)
			var refused *store.KeysRefused
			if errors.As(err, &refused) {
				result.Tables = append(result.Tables, refused.Stored)
			}
			return result, keySaveError(change, err, saved, len(request.Changes))
		}
		result.Tables = append(result.Tables, stored)
	}
	return result, nil
}

// keySaveError leads with both actions and the key, so a refusal still
// names them in an 80-column error bar. The count follows only when part
// of the save landed.
func keySaveError(change uisettings.KeyChange, err error, saved, total int) error {
	text := err.Error()
	var conflict *keybind.ConflictError
	if errors.As(err, &conflict) {
		if held, refused, ok := conflictSides(conflict, change.Actions); ok {
			where := conflict.Scope + " keys"
			if saved > 0 {
				where += fmt.Sprintf("; %d of %d tables saved", saved, total)
			}
			return fmt.Errorf("%s has %s; %s not saved (%s)", held, conflict.Key, refused, where)
		}
	}
	if saved > 0 {
		return fmt.Errorf("%s; %d of %d tables saved", text, saved, total)
	}
	return err
}

// conflictSides tells the action that holds the key from the one the save
// moved onto it. A clash inside the stored row itself names neither.
func conflictSides(conflict *keybind.ConflictError, moved []string) (held, refused string, ok bool) {
	ownerMoved, actionMoved := slices.Contains(moved, conflict.Owner), slices.Contains(moved, conflict.Action)
	switch {
	case actionMoved && !ownerMoved:
		return conflict.Owner, conflict.Action, true
	case ownerMoved && !actionMoved:
		return conflict.Action, conflict.Owner, true
	}
	return "", "", false
}

// ApplyKeys puts the tables to work as the store holds them, so the
// runtime picks up another writer's change to an action the picker left
// alone, and a partial or refused save still leaves the runtime on the
// store. Every table the request wrote then becomes the picker's base as
// the store will hold it once the key saves still queued land: one the
// save failed on, or never reached, goes back to the keys that last
// committed plus those queued saves, so a retry of the same key writes it
// rather than matching the save that never landed.
func ApplyKeys(root KeysRoot, request KeysRequest, result KeysResult, err error) tea.Cmd {
	cmd := root.SaveKeys(result.Tables)
	root.AdoptKeys(request.Scopes())
	if err != nil {
		root.ReportErr(err.Error())
	}
	return cmd
}

// Expected is the tables once the queued key saves land, running first,
// so a picker opens on what the store will hold. Each queued change moves
// its actions in the table of its scope, as the store's write does: a
// change that would leave its table invalid is one the store will refuse,
// so it moves nothing and the rest of its request never runs.
func Expected(tables []keybind.Table, queued []KeysRequest) []keybind.Table {
	expected := make([]keybind.Table, len(tables))
	copy(expected, tables)
	for _, request := range queued {
		for _, pending := range request.Changes {
			if !project(expected, pending) {
				break
			}
		}
	}
	return expected
}

// project moves the change's actions in the table of its scope, and
// reports whether the store would accept the result.
func project(tables []keybind.Table, change uisettings.KeyChange) bool {
	for i, keys := range tables {
		if keys.Scope() != change.Table.Scope() {
			continue
		}
		for _, name := range change.Actions {
			keys = keys.With(name, change.Table.Binding(name))
		}
		if keys.Validate() != nil {
			return false
		}
		tables[i] = keys
	}
	return true
}
