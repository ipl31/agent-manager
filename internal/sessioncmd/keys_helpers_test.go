package sessioncmd

import (
	"github.com/YoanWai/agent-manager/internal/keybind"
	"github.com/YoanWai/agent-manager/internal/store"
)

// saveTable stores every action of keys, as a picker that moved them all.
func saveTable(st *store.Store, keys keybind.Table) error {
	names := make([]string, 0, len(keys.Actions()))
	for _, action := range keys.Actions() {
		names = append(names, action.Name)
	}
	_, err := st.SaveKeyActions(keys, names)
	return err
}
