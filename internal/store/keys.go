package store

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/YoanWai/agent-manager/internal/config"
	"github.com/YoanWai/agent-manager/internal/keybind"
)

const (
	EditorSetting = "editor"
	// configImportSetting marks that dir's config.toml was looked at, so
	// the file is read once and a key changed since is never overwritten.
	configImportSetting      = "config_import"
	configImportErrorSetting = "config_import_error"
)

func keysSetting(scope string) string {
	return "keybindings." + scope
}

// SessionKeys is the table the manager, the CLI and the MCP server all
// install on the tmux server, so they read it from the one place.
func (s *Store) SessionKeys() (keybind.Table, error) {
	written, err := s.writtenKeys(keybind.DefaultSession())
	if err != nil {
		return keybind.Table{}, err
	}
	return keybind.SessionTable(written)
}

func (s *Store) ListKeys() (keybind.Table, error) {
	written, err := s.writtenKeys(keybind.DefaultList())
	if err != nil {
		return keybind.Table{}, err
	}
	return keybind.ListTable(written)
}

// SaveKeyActions writes the named actions of keys over the row the store
// holds now, in one transaction, and returns the table the row loads as.
// An action left out keeps what the row holds, so a picker that opened
// before another writer changed the row puts back only what it moved. An
// action on its shipped default is dropped from the row, so it follows the
// default a later release gives it. A name the table does not hold was
// stored by a release with more actions, and stays for that release. The
// table comes back only once the write commits. A write the row refuses
// fails with a *KeysRefused carrying the table the row loads as, so the
// caller can show the keys that stand; any other failure carries no table.
func (s *Store) SaveKeyActions(keys keybind.Table, names []string) (keybind.Table, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return keybind.Table{}, err
	}
	defer tx.Rollback()
	var raw string
	if err := tx.QueryRow(`SELECT COALESCE((SELECT value FROM settings WHERE key = ?), '')`, keysSetting(keys.Scope())).Scan(&raw); err != nil {
		return keybind.Table{}, err
	}
	stored, err := decodeStoredKeys(keys.Scope(), raw)
	if err != nil {
		return keybind.Table{}, err
	}
	current, err := knownKeys(keys, stored)
	if err != nil {
		return keybind.Table{}, fmt.Errorf("stored %w", err)
	}
	now, err := keys.Over(current)
	if err != nil {
		return keybind.Table{}, fmt.Errorf("stored %w", err)
	}
	if err := requestedOver(now, keys, names); err != nil {
		return keybind.Table{}, &KeysRefused{Stored: now, Err: err}
	}
	defaults := keys.Defaults()
	for _, name := range names {
		binding := keys.Binding(name)
		if sameKeys(binding, defaults.Binding(name)) {
			delete(stored, name)
			continue
		}
		encoded, err := json.Marshal(keySpecs(binding))
		if err != nil {
			return keybind.Table{}, err
		}
		stored[name] = encoded
	}
	written, err := knownKeys(keys, stored)
	if err != nil {
		return keybind.Table{}, fmt.Errorf("stored %w", err)
	}
	merged, err := keys.Over(written)
	if err != nil {
		return keybind.Table{}, err
	}
	encoded, err := json.Marshal(stored)
	if err != nil {
		return keybind.Table{}, err
	}
	if _, err := tx.Exec(
		`INSERT INTO settings (key, value) VALUES (?, ?)
		 ON CONFLICT(key) DO UPDATE SET value = excluded.value`, keysSetting(keys.Scope()), string(encoded)); err != nil {
		return keybind.Table{}, err
	}
	if err := tx.Commit(); err != nil {
		return keybind.Table{}, err
	}
	return merged, nil
}

// KeysRefused is a key save the stored row refused. Stored is the table
// the row loads as, read in the refused write, so it is what stands.
type KeysRefused struct {
	Stored keybind.Table
	Err    error
}

func (r *KeysRefused) Error() string { return r.Err.Error() }

func (r *KeysRefused) Unwrap() error { return r.Err }

// requestedOver refuses the named actions on the keys they asked for when
// the row as it is now gives one of those keys to another action. It runs
// before an action on its default is dropped from the row: once dropped,
// that default would give way to the other action's key, and the action
// the user just put back would be left with none.
func requestedOver(now, keys keybind.Table, names []string) error {
	proposed := now
	for _, name := range names {
		proposed = proposed.With(name, keys.Binding(name))
	}
	return proposed.Validate()
}

// writtenKeys is what the store names for the table's actions. An action
// it leaves out keeps its default, the way one left out of a file did.
func (s *Store) writtenKeys(table keybind.Table) (map[string]keybind.Binding, error) {
	stored, err := s.storedKeys(table.Scope())
	if err != nil {
		return nil, err
	}
	written, err := knownKeys(table, stored)
	if err != nil {
		return nil, fmt.Errorf("stored %w", err)
	}
	return written, nil
}

// knownKeys parses the stored keys of the table's actions. A name the
// table does not hold belongs to a newer release and is skipped unparsed,
// whatever shape that release gave its value.
func knownKeys(table keybind.Table, stored map[string]json.RawMessage) (map[string]keybind.Binding, error) {
	written := make(map[string]keybind.Binding, len(stored))
	for _, action := range table.Actions() {
		raw, named := stored[action.Name]
		if !named {
			continue
		}
		var specs []string
		if err := json.Unmarshal(raw, &specs); err != nil {
			return nil, fmt.Errorf("%s key for %s: %w", table.Scope(), action.Name, err)
		}
		keys := make([]keybind.Key, 0, len(specs))
		for _, spec := range specs {
			key, err := keybind.Parse(spec)
			if err != nil {
				return nil, fmt.Errorf("%s key for %s: %w", table.Scope(), action.Name, err)
			}
			keys = append(keys, key)
		}
		written[action.Name] = keybind.Keys(keys...)
	}
	return written, nil
}

func (s *Store) storedKeys(scope string) (map[string]json.RawMessage, error) {
	raw, err := s.Setting(keysSetting(scope))
	if err != nil {
		return nil, err
	}
	return decodeStoredKeys(scope, raw)
}

func decodeStoredKeys(scope, raw string) (map[string]json.RawMessage, error) {
	stored := map[string]json.RawMessage{}
	if raw == "" {
		return stored, nil
	}
	if err := json.Unmarshal([]byte(raw), &stored); err != nil {
		return nil, fmt.Errorf("stored %s keys: %w", scope, err)
	}
	if stored == nil {
		stored = map[string]json.RawMessage{}
	}
	return stored, nil
}

func sameKeys(binding, other keybind.Binding) bool {
	return slices.Equal(keySpecs(binding), keySpecs(other))
}

func keySpecs(binding keybind.Binding) []string {
	specs := make([]string, 0, len(binding.Keys()))
	for _, key := range binding.Keys() {
		specs = append(specs, key.Tea())
	}
	return specs
}

// Editor is the command the editor key opens a directory in. Empty leaves
// the choice to the environment and what is on PATH.
func (s *Store) Editor() (string, error) {
	return s.Setting(EditorSetting)
}

func (s *Store) SetEditor(line string) error {
	return s.SetSetting(EditorSetting, line)
}

// ConfigImportError is why the config.toml beside the store could not be
// imported, empty when it was or when there was none.
func (s *Store) ConfigImportError() (string, error) {
	return s.Setting(configImportErrorSetting)
}

// importConfigFile carries the editor and the keys of the config.toml
// earlier releases read into the store. The file is left as it was.
func (s *Store) importConfigFile(dir string) error {
	imported, err := s.Setting(configImportSetting)
	if err != nil || imported != "" {
		return err
	}
	rows, err := legacyRows(dir)
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Another process may have imported since the check above; its rows
	// are the user's settings now.
	claimed, err := tx.Exec(
		`INSERT INTO settings (key, value) VALUES (?, 'done') ON CONFLICT(key) DO NOTHING`,
		configImportSetting)
	if err != nil {
		return err
	}
	if first, err := claimed.RowsAffected(); err != nil || first == 0 {
		return err
	}
	for key, value := range rows {
		if _, err := tx.Exec(
			`INSERT INTO settings (key, value) VALUES (?, ?)
			 ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// legacyRows is the settings a config.toml in dir turns into. A file that
// cannot be read becomes the one row that says why. A key the file set to
// its default is left out, the way the picker leaves it, so it keeps
// following the default.
func legacyRows(dir string) (map[string]string, error) {
	file, found, err := config.ReadLegacyFile(dir)
	if err != nil {
		return map[string]string{configImportErrorSetting: err.Error()}, nil
	}
	rows := map[string]string{}
	if !found {
		return rows, nil
	}
	if editor := strings.TrimSpace(file.Editor); editor != "" {
		rows[EditorSetting] = editor
	}
	for _, table := range []struct {
		defaults keybind.Table
		written  map[string]keybind.Binding
	}{
		{keybind.DefaultSession(), file.Keybindings.Session},
		{keybind.DefaultList(), file.Keybindings.List},
	} {
		named := make(map[string][]string, len(table.written))
		for name, binding := range table.written {
			if !sameKeys(binding, table.defaults.Binding(name)) {
				named[name] = keySpecs(binding)
			}
		}
		if len(named) == 0 {
			continue
		}
		encoded, err := json.Marshal(named)
		if err != nil {
			return nil, err
		}
		rows[keysSetting(table.defaults.Scope())] = string(encoded)
	}
	return rows, nil
}
