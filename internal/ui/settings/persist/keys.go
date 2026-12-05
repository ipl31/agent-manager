package persist

import (
	"fmt"

	"github.com/YoanWai/agent-manager/internal/keybind"
	tea "github.com/charmbracelet/bubbletea"
)

type KeySaver func(table keybind.Table) error

type KeysRequest struct {
	Tables []keybind.Table
}

type KeysResult struct {
	Committed int
}

type KeysRoot interface {
	ReportErr(text string)
	SaveKeys(tables []keybind.Table) tea.Cmd
}

func RunKeys(request KeysRequest, save KeySaver) (KeysResult, error) {
	result := KeysResult{}
	for _, table := range request.Tables {
		if err := save(table); err != nil {
			return result, fmt.Errorf("key save committed %d of %d writes: %w", result.Committed, len(request.Tables), err)
		}
		result.Committed++
	}
	return result, nil
}

func ApplyKeys(root KeysRoot, request KeysRequest, result KeysResult, err error) tea.Cmd {
	cmd := root.SaveKeys(request.Tables[:result.Committed])
	if err != nil {
		root.ReportErr(err.Error())
	}
	return cmd
}

// Expected updates the tables with pending writes in lane order.
func Expected(tables []keybind.Table, queued []KeysRequest) {
	for _, request := range queued {
		for _, pending := range request.Tables {
			for i, keys := range tables {
				if pending.Scope() == keys.Scope() {
					tables[i] = pending
					break
				}
			}
		}
	}
}
