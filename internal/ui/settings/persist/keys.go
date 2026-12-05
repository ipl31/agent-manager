package persist

import (
	"fmt"

	"github.com/YoanWai/agent-manager/internal/keybind"
	uisettings "github.com/YoanWai/agent-manager/internal/ui/settings"
	tea "github.com/charmbracelet/bubbletea"
)

// KeySaver writes the moved actions of one table over what the store holds
// and returns the table the store holds after; tests script a failing
// write through it.
type KeySaver func(change uisettings.KeyChange) (keybind.Table, error)

// KeysRequest is the actions the picker moved, per table, in the order they
// commit.
type KeysRequest struct {
	Changes []uisettings.KeyChange
}

// KeysResult is the tables as the store holds them after each write that
// landed; a failure stops the save, so they follow the request's first
// changes.
type KeysResult struct {
	Tables []keybind.Table
}

type KeysRoot interface {
	ReportErr(text string)
	SaveKeys(tables []keybind.Table) tea.Cmd
}

func RunKeys(request KeysRequest, save KeySaver) (KeysResult, error) {
	result := KeysResult{}
	for _, change := range request.Changes {
		stored, err := save(change)
		if err != nil {
			return result, fmt.Errorf("key save committed %d of %d writes: %w", len(result.Tables), len(request.Changes), err)
		}
		result.Tables = append(result.Tables, stored)
	}
	return result, nil
}

// ApplyKeys puts the committed tables to work as the store holds them, so
// the runtime picks up another writer's change to an action the picker
// left alone, and a partial save still leaves the runtime on the store.
func ApplyKeys(root KeysRoot, result KeysResult, err error) tea.Cmd {
	cmd := root.SaveKeys(result.Tables)
	if err != nil {
		root.ReportErr(err.Error())
	}
	return cmd
}

// Expected is the tables once the queued key saves land, running first,
// so a picker opens on what the store will hold. Each queued change moves
// its actions in the table of its scope.
func Expected(tables []keybind.Table, queued []KeysRequest) []keybind.Table {
	expected := make([]keybind.Table, len(tables))
	copy(expected, tables)
	for _, request := range queued {
		for _, pending := range request.Changes {
			for i, keys := range expected {
				if keys.Scope() != pending.Table.Scope() {
					continue
				}
				for _, name := range pending.Actions {
					keys = keys.With(name, pending.Table.Binding(name))
				}
				expected[i] = keys
			}
		}
	}
	return expected
}
