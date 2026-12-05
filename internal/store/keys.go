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
	reviewHelpSeedSetting    = "review_help_seeded"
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

func (s *Store) ReviewKeys() (keybind.Table, error) {
	raw, err := s.Setting(keybind.ReviewSetting)
	if err != nil {
		return keybind.Table{}, err
	}
	return parseReviewKeys(raw, false)
}

// seedReviewHelp carries the list Help keys that the old Review accepted
// into its independent scope. The marker also records profiles whose Help
// already matched the default, so later list edits cannot change Review.
func (s *Store) seedReviewHelp() error {
	seeded, err := s.Setting(reviewHelpSeedSetting)
	if err != nil || seeded != "" {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	claim, err := tx.Exec("INSERT INTO settings (key, value) VALUES (?, 'done') ON CONFLICT(key) DO NOTHING", reviewHelpSeedSetting)
	if err != nil {
		return err
	}
	if n, err := claim.RowsAffected(); err != nil || n == 0 {
		return err
	}

	var hasReview bool
	var raw string
	err = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM settings WHERE key = ?),
  COALESCE((SELECT value FROM settings WHERE key = ?), '')`, keybind.ReviewSetting, keysSetting(keybind.ScopeList)).Scan(&hasReview, &raw)
	if err != nil {
		return err
	}
	if !hasReview && raw != "" {
		binding, err := legacyReviewHelp(raw)
		if err != nil {
			// Keep the store accessible so the invalid list table can be repaired.
			return nil
		}
		if !sameKeys(binding, keybind.DefaultReview().Binding(keybind.Help)) {
			encoded, err := json.Marshal(map[string][]string{keybind.Help: keySpecs(binding)})
			if err != nil {
				return err
			}
			if _, err := tx.Exec("INSERT INTO settings (key, value) VALUES (?, ?)", keybind.ReviewSetting, string(encoded)); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

func legacyReviewHelp(raw string) (keybind.Binding, error) {
	var stored map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &stored); err != nil {
		return keybind.Binding{}, err
	}
	written, err := knownKeys(keybind.DefaultList(), stored)
	if err != nil {
		return keybind.Binding{}, err
	}
	list, err := keybind.ListTable(written)
	if err != nil {
		return keybind.Binding{}, err
	}
	review := keybind.DefaultReview()
	var effective []keybind.Key
	for _, key := range list.Binding(keybind.Help).Keys() {
		if owner, taken := review.ActionFor(key.Tea()); !taken || owner == keybind.Help {
			effective = append(effective, key)
		}
	}
	return keybind.Keys(effective...), nil
}

// CheckReviewKeys validates the table supplied by the settings command.
func CheckReviewKeys(raw string) error {
	_, err := parseReviewKeys(raw, true)
	return err
}

func parseReviewKeys(raw string, strict bool) (keybind.Table, error) {
	if raw == "" {
		return keybind.DefaultReview(), nil
	}
	var stored map[string]any
	if err := json.Unmarshal([]byte(raw), &stored); err != nil {
		return keybind.Table{}, fmt.Errorf("%s expects a JSON object of action names and keys: %w", keybind.ReviewSetting, err)
	}
	if stored == nil {
		return keybind.Table{}, fmt.Errorf("%s expects a JSON object", keybind.ReviewSetting)
	}
	written := make(map[string]keybind.Binding, len(stored))
	defaults := keybind.DefaultReview()
	for name, value := range stored {
		if !strict && len(defaults.Binding(name).Keys()) == 0 {
			continue
		}
		var binding keybind.Binding
		if keys, ok := value.([]any); !ok || len(keys) != 0 {
			if err := binding.UnmarshalTOML(value); err != nil {
				return keybind.Table{}, fmt.Errorf("%s.%s: %w", keybind.ReviewSetting, name, err)
			}
		}
		written[name] = binding
	}
	return keybind.ReviewTable(written)
}

// SetKeys stores the actions that differ from their shipped default, so an
// action nobody moved follows the default a later release gives it. A name
// it does not hold was stored by a release with more actions, and stays
// for that release.
func (s *Store) SetKeys(keys keybind.Table) error {
	if err := keys.Validate(); err != nil {
		return err
	}
	stored, err := s.storedKeys(keys.Scope())
	if err != nil {
		return err
	}
	defaults := keys.Defaults()
	for _, action := range keys.Actions() {
		binding := keys.Binding(action.Name)
		if sameKeys(binding, defaults.Binding(action.Name)) {
			delete(stored, action.Name)
			continue
		}
		encoded, _ := json.Marshal(keySpecs(binding))
		stored[action.Name] = encoded
	}
	encoded, err := json.Marshal(stored)
	if err != nil {
		return err
	}
	return s.SetSetting(keysSetting(keys.Scope()), string(encoded))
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
// table does not hold belongs to a newer release and is skipped.
func knownKeys(table keybind.Table, stored map[string]json.RawMessage) (map[string]keybind.Binding, error) {
	written := make(map[string]keybind.Binding, len(stored))
	for _, action := range table.Actions() {
		raw, named := stored[action.Name]
		if !named {
			continue
		}
		var specs []string
		if err := json.Unmarshal(raw, &specs); err != nil {
			return nil, err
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
	stored := map[string]json.RawMessage{}
	raw, err := s.Setting(keysSetting(scope))
	if err != nil || raw == "" {
		return stored, err
	}
	if err := json.Unmarshal([]byte(raw), &stored); err != nil {
		return nil, fmt.Errorf("stored %s keys: %w", scope, err)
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
