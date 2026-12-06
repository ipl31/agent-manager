package store

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/YoanWai/agent-manager/internal/keybind"
)

func bindingOf(t *testing.T, specs ...string) keybind.Binding {
	t.Helper()
	keys := make([]keybind.Key, 0, len(specs))
	for _, spec := range specs {
		key, err := keybind.Parse(spec)
		if err != nil {
			t.Fatalf("Parse(%q): %v", spec, err)
		}
		keys = append(keys, key)
	}
	return keybind.Keys(keys...)
}

// openBeside opens the store of a config dir that holds this config.toml,
// the state an upgrade from a release that read the file starts in.
func openBeside(t *testing.T, configFile string) (*Store, string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(configFile), 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return reopen(t, dir), dir
}

func reopen(t *testing.T, dir string) *Store {
	t.Helper()
	st, err := Open(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func sessionKeys(t *testing.T, st *Store) keybind.Table {
	t.Helper()
	keys, err := st.SessionKeys()
	if err != nil {
		t.Fatalf("SessionKeys: %v", err)
	}
	return keys
}

func listKeys(t *testing.T, st *Store) keybind.Table {
	t.Helper()
	keys, err := st.ListKeys()
	if err != nil {
		t.Fatalf("ListKeys: %v", err)
	}
	return keys
}

func TestAFreshStoreBindsTheDefaultsAndWritesNoFile(t *testing.T) {
	dir := t.TempDir()
	st := reopen(t, dir)
	if !sameTable(sessionKeys(t, st), keybind.DefaultSession()) {
		t.Error("session keys are not the defaults")
	}
	if !sameTable(listKeys(t, st), keybind.DefaultList()) {
		t.Error("list keys are not the defaults")
	}
	if editor, err := st.Editor(); err != nil || editor != "" {
		t.Errorf("editor = %q, %v", editor, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "config.toml")); !os.IsNotExist(err) {
		t.Fatalf("a first run must not write config.toml: %v", err)
	}
}

func TestSetKeysRoundTripsBothTables(t *testing.T) {
	st := newTestStore(t)
	session := keybind.DefaultSession().
		With(keybind.Detach, bindingOf(t, "f9", "alt+q")).
		With(keybind.Review, bindingOf(t))
	list := keybind.DefaultList().
		With(keybind.NewSession, bindingOf(t, "N")).
		With(keybind.Prompt, bindingOf(t, "space", "p")).
		With(keybind.Quit, bindingOf(t))
	for _, keys := range []keybind.Table{session, list} {
		if err := saveTable(st, keys); err != nil {
			t.Fatalf("SetKeys %s: %v", keys.Scope(), err)
		}
	}
	if !sameTable(sessionKeys(t, st), session) {
		t.Error("session keys changed on the way through the store")
	}
	if !sameTable(listKeys(t, st), list) {
		t.Error("list keys changed on the way through the store")
	}
}

// Only a moved key is stored. An action at its default stays unnamed, so
// a default a later release changes still reaches it.
func TestSetKeysStoresOnlyTheKeysThatMoved(t *testing.T) {
	st := newTestStore(t)
	moved := keybind.DefaultSession().With(keybind.Review, bindingOf(t, "alt+r"))
	if err := saveTable(st, moved); err != nil {
		t.Fatalf("SetKeys: %v", err)
	}
	if raw, err := st.Setting(keysSetting(keybind.ScopeSession)); err != nil || raw != `{"review":["alt+r"]}` {
		t.Fatalf("stored keys = %s, %v", raw, err)
	}
	if err := saveTable(st, moved.With(keybind.Review, bindingOf(t, "ctrl+r"))); err != nil {
		t.Fatalf("SetKeys back to the default: %v", err)
	}
	if raw, err := st.Setting(keysSetting(keybind.ScopeSession)); err != nil || raw != `{}` {
		t.Fatalf("a key moved back should leave no name, got %s, %v", raw, err)
	}
}

func TestOpenImportsOnlyTheKeysTheFileMoved(t *testing.T) {
	st, _ := openBeside(t, "[keybindings.session]\ndetach = [\"ctrl+q\", \"ctrl+\\\\\"]\nreview = \"alt+r\"\n\n[keybindings.list]\nquit = \"q\"\n")
	if raw, err := st.Setting(keysSetting(keybind.ScopeSession)); err != nil || raw != `{"review":["alt+r"]}` {
		t.Fatalf("stored session keys = %s, %v", raw, err)
	}
	if raw, err := st.Setting(keysSetting(keybind.ScopeList)); err != nil || raw != "" {
		t.Fatalf("a list table at its defaults should not be stored, got %s, %v", raw, err)
	}
}

func TestSetKeysRefusesATableWithNoWayBack(t *testing.T) {
	st := newTestStore(t)
	err := saveTable(st, keybind.DefaultSession().With(keybind.Detach, bindingOf(t)))
	if err == nil || !strings.Contains(err.Error(), "detach needs at least one key") {
		t.Fatalf("err = %v, want the detach rule", err)
	}
	if !sameTable(sessionKeys(t, st), keybind.DefaultSession()) {
		t.Fatal("a refused table must leave the stored one alone")
	}
}

// A save names the actions it moved and merges them into the row as it is
// now, so a key another writer stored since the picker opened stays.
func TestSaveKeyActionsKeepsWhatAnotherWriterStored(t *testing.T) {
	st := newTestStore(t)
	opened := listKeys(t, st)
	if err := st.SetSetting(keysSetting(keybind.ScopeList), `{"quit":["Q"]}`); err != nil {
		t.Fatal(err)
	}
	stored, err := st.SaveKeyActions(opened.With(keybind.NewSession, bindingOf(t, "N")), []string{keybind.NewSession})
	if err != nil {
		t.Fatalf("SaveKeyActions: %v", err)
	}
	if raw, err := st.Setting(keysSetting(keybind.ScopeList)); err != nil || raw != `{"new_session":["N"],"quit":["Q"]}` {
		t.Fatalf("stored keys = %s, %v", raw, err)
	}
	if got := stored.Binding(keybind.Quit).Label(); got != "Q" {
		t.Fatalf("the returned table has quit %q, want the other writer's Q", got)
	}
	if !sameTable(stored, listKeys(t, st)) {
		t.Fatal("the returned table differs from what the store loads")
	}
}

// A moved action that collides with another writer's key refuses the save
// and leaves the row as that writer left it, returning the table it loads
// as.
func TestSaveKeyActionsRefusesAClashWithAnotherWriter(t *testing.T) {
	st := newTestStore(t)
	opened := listKeys(t, st)
	if err := st.SetSetting(keysSetting(keybind.ScopeList), `{"quit":["Q"]}`); err != nil {
		t.Fatal(err)
	}
	returned, err := st.SaveKeyActions(opened.With(keybind.NewSession, bindingOf(t, "Q")), []string{keybind.NewSession})
	var conflict *keybind.ConflictError
	if !errors.As(err, &conflict) || conflict.Key.String() != "Q" || conflict.Owner != keybind.NewSession || conflict.Action != keybind.Quit {
		t.Fatalf("err = %v, want Q on new_session and quit", err)
	}
	if raw, _ := st.Setting(keysSetting(keybind.ScopeList)); raw != `{"quit":["Q"]}` {
		t.Fatalf("a refused save changed the row to %s", raw)
	}
	if returned.Scope() != "" {
		t.Fatal("a refused save returned a table besides the refusal")
	}
	var refused *KeysRefused
	if !errors.As(err, &refused) || !sameTable(refused.Stored, listKeys(t, st)) {
		t.Fatalf("err = %#v, want a refusal carrying the table the row loads as", err)
	}
}

// A write that fails at commit returns no table, so a caller cannot put
// keys to work that the store never kept.
func TestSaveKeyActionsReturnsNoTableWhenTheCommitFails(t *testing.T) {
	st := newTestStore(t)
	for _, stmt := range []string{
		`PRAGMA foreign_keys = ON`,
		`CREATE TABLE commit_guard_parent (id INTEGER PRIMARY KEY)`,
		`CREATE TABLE commit_guard (parent INTEGER REFERENCES commit_guard_parent(id) DEFERRABLE INITIALLY DEFERRED)`,
		`CREATE TRIGGER commit_guard_insert AFTER INSERT ON settings BEGIN INSERT INTO commit_guard VALUES (1); END`,
		`CREATE TRIGGER commit_guard_update AFTER UPDATE ON settings BEGIN INSERT INTO commit_guard VALUES (1); END`,
	} {
		if _, err := st.db.Exec(stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	opened := listKeys(t, st)
	returned, err := st.SaveKeyActions(opened.With(keybind.Quit, bindingOf(t, "f12")), []string{keybind.Quit})
	if err == nil {
		t.Fatal("the commit should fail on the deferred constraint")
	}
	var refused *KeysRefused
	if errors.As(err, &refused) {
		t.Fatalf("a failed commit reads as a refusal: %v", err)
	}
	if returned.Scope() != "" {
		t.Fatalf("a failed commit returned quit %q", returned.Binding(keybind.Quit).Label())
	}
	if got := listKeys(t, st).Binding(keybind.Quit).Label(); got != "q" {
		t.Fatalf("quit = %q after the failed commit, want q", got)
	}
}

// Putting an action back on its default is a request for that key like any
// other: when another writer has given the key away since the picker
// opened, the save is refused rather than leaving the action unbound.
func TestSaveKeyActionsRefusesARestoredDefaultAnotherWriterTook(t *testing.T) {
	for _, tc := range []struct {
		scope, other string
		load         func(*testing.T, *Store) keybind.Table
	}{
		{keybind.ScopeList, keybind.Search, listKeys},
		{keybind.ScopeSession, keybind.Editor, sessionKeys},
	} {
		t.Run(tc.scope, func(t *testing.T) {
			st := newTestStore(t)
			if err := st.SetSetting(keysSetting(tc.scope), `{"review":["f9"]}`); err != nil {
				t.Fatal(err)
			}
			opened := tc.load(t, st)
			taken := `{"` + tc.other + `":["ctrl+r"],"review":["f9"]}`
			if err := st.SetSetting(keysSetting(tc.scope), taken); err != nil {
				t.Fatal(err)
			}
			restored := opened.With(keybind.Review, opened.Defaults().Binding(keybind.Review))
			_, err := st.SaveKeyActions(restored, []string{keybind.Review})
			if err == nil || !strings.Contains(err.Error(), "bound to both") {
				t.Fatalf("err = %v, want the clash", err)
			}
			if raw, _ := st.Setting(keysSetting(tc.scope)); raw != taken {
				t.Fatalf("a refused save changed the row to %s", raw)
			}
			if got := tc.load(t, st).Binding(keybind.Review).Label(); got != "f9" {
				t.Fatalf("review = %q after the refused save, want f9", got)
			}
		})
	}
}

// A restored default nobody else holds drops the action from the row and
// keeps what another writer stored.
func TestSaveKeyActionsRestoresADefaultNobodyTook(t *testing.T) {
	for _, tc := range []struct {
		scope, other, key string
		load              func(*testing.T, *Store) keybind.Table
	}{
		{keybind.ScopeList, keybind.Quit, "Q", listKeys},
		{keybind.ScopeSession, keybind.Editor, "f5", sessionKeys},
	} {
		t.Run(tc.scope, func(t *testing.T) {
			st := newTestStore(t)
			if err := st.SetSetting(keysSetting(tc.scope), `{"review":["f9"]}`); err != nil {
				t.Fatal(err)
			}
			opened := tc.load(t, st)
			if err := st.SetSetting(keysSetting(tc.scope), `{"`+tc.other+`":["`+tc.key+`"],"review":["f9"]}`); err != nil {
				t.Fatal(err)
			}
			restored := opened.With(keybind.Review, opened.Defaults().Binding(keybind.Review))
			saved, err := st.SaveKeyActions(restored, []string{keybind.Review})
			if err != nil {
				t.Fatalf("SaveKeyActions: %v", err)
			}
			if raw, _ := st.Setting(keysSetting(tc.scope)); raw != `{"`+tc.other+`":["`+tc.key+`"]}` {
				t.Fatalf("stored keys = %s", raw)
			}
			if got := saved.Binding(keybind.Review).Label(); got != "ctrl+r" {
				t.Fatalf("review = %q, want its default ctrl+r", got)
			}
			if got := saved.Binding(tc.other).Label(); got != tc.key {
				t.Fatalf("%s = %q, want the other writer's %s", tc.other, got, tc.key)
			}
		})
	}
}

// The upgrade path: a file that names keys keeps them, an action it left
// out keeps yielding to them, and the file itself is not rewritten.
func TestOpenImportsTheKeysAndEditorOfAnExistingFile(t *testing.T) {
	file := `poll_interval = "5s"
editor = "code -n"

[tools.claude]
command = "claude"

[keybindings.session]
detach = "ctrl+s"
review = "none"

[keybindings.list]
archive = "y"
fork = "ctrl+f"
`
	st, dir := openBeside(t, file)

	session := sessionKeys(t, st)
	if got := session.Binding(keybind.Detach).Label(); got != "ctrl+s" {
		t.Errorf("detach = %q, want the file's ctrl+s", got)
	}
	if got := session.Binding(keybind.Review).Label(); got != "" {
		t.Errorf("review = %q, want it off as the file had it", got)
	}
	if got := session.Binding(keybind.Editor).Label(); got != "f3" {
		t.Errorf("editor key = %q, want the default the file left alone", got)
	}
	list := listKeys(t, st)
	for key, want := range map[string]string{"y": keybind.Archive, "ctrl+f": keybind.Fork, "?": keybind.Help} {
		if got, _ := list.ActionFor(key); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
	if len(list.Binding(keybind.CopyReply).Keys()) != 0 {
		t.Error("copy_reply holds y only by default, so it must yield it")
	}
	if editor, err := st.Editor(); err != nil || editor != "code -n" {
		t.Errorf("editor = %q, %v", editor, err)
	}
	if reason, err := st.ConfigImportError(); err != nil || reason != "" {
		t.Errorf("import error = %q, %v", reason, err)
	}
	if onDisk, err := os.ReadFile(filepath.Join(dir, "config.toml")); err != nil || string(onDisk) != file {
		t.Fatalf("the file should be left as it was, got %v:\n%s", err, onDisk)
	}
}

// What Settings stored afterwards wins: the file is read once.
func TestTheFileIsImportedOnce(t *testing.T) {
	st, dir := openBeside(t, "editor = \"code\"\n\n[keybindings.session]\ndetach = \"ctrl+s\"\n")
	moved := sessionKeys(t, st).With(keybind.Detach, bindingOf(t, "f9"))
	if err := saveTable(st, moved); err != nil {
		t.Fatalf("SetKeys: %v", err)
	}
	if err := st.SetEditor(""); err != nil {
		t.Fatalf("SetEditor: %v", err)
	}
	later := "editor = \"zed\"\n\n[keybindings.session]\ndetach = \"f5\"\n"
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(later), 0o644); err != nil {
		t.Fatalf("rewrite config: %v", err)
	}

	again := reopen(t, dir)
	if got := sessionKeys(t, again).Binding(keybind.Detach).Label(); got != "f9" {
		t.Errorf("detach = %q, want the key Settings stored", got)
	}
	if editor, err := again.Editor(); err != nil || editor != "" {
		t.Errorf("editor = %q, %v, want the cleared one", editor, err)
	}
}

// A file the import cannot read does not lock the user out: the store
// opens on the defaults and keeps the reason for the manager to show.
func TestAFileThatCannotBeImportedLeavesTheDefaultsAndTheReason(t *testing.T) {
	st, dir := openBeside(t, "[keybindings.session]\ndetach = \"none\"\n")
	if !sameTable(sessionKeys(t, st), keybind.DefaultSession()) {
		t.Error("a refused file should leave the default keys")
	}
	reason, err := st.ConfigImportError()
	if err != nil || !strings.Contains(reason, "detach needs at least one key") || !strings.Contains(reason, "config.toml") {
		t.Fatalf("import error = %q, %v", reason, err)
	}

	fixed := "[keybindings.session]\ndetach = \"f9\"\n"
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(fixed), 0o644); err != nil {
		t.Fatalf("rewrite config: %v", err)
	}
	if !sameTable(sessionKeys(t, reopen(t, dir)), keybind.DefaultSession()) {
		t.Error("the import runs once, a refused file included")
	}
}

// A table stored before tmux_prefix existed loads it off, and the keys the
// picker gives it come back as they went in.
func TestTheTmuxPrefixRoundTripsThroughTheStore(t *testing.T) {
	st := newTestStore(t)
	older := `{"detach":["ctrl+s"],"review":["ctrl+r"],"editor":["f3"]}`
	if err := st.SetSetting(keysSetting(keybind.ScopeSession), older); err != nil {
		t.Fatalf("SetSetting: %v", err)
	}
	loaded := sessionKeys(t, st)
	if got := loaded.Binding(keybind.TmuxPrefix).Label(); got != "" {
		t.Fatalf("an older table should leave tmux_prefix off, got %q", got)
	}
	keys := loaded.With(keybind.TmuxPrefix, bindingOf(t, "ctrl+b", "f12"))
	if err := saveTable(st, keys); err != nil {
		t.Fatalf("SetKeys: %v", err)
	}
	if !sameTable(sessionKeys(t, st), keys) {
		t.Fatalf("reloaded tmux_prefix = %q", sessionKeys(t, st).Binding(keybind.TmuxPrefix).Label())
	}
	if err := saveTable(st, keys.With(keybind.TmuxPrefix, bindingOf(t, "ctrl+b", "f12", "f11"))); err == nil || !strings.Contains(err.Error(), "takes one key or two") {
		t.Fatalf("err = %v, want the two-key rule", err)
	}
}

// A file that set tmux_prefix, as one key or as tmux's prefix and prefix2,
// keeps it through the import.
func TestOpenImportsTheTmuxPrefix(t *testing.T) {
	for written, want := range map[string]string{
		`tmux_prefix = "ctrl+b"`:          "ctrl+b",
		`tmux_prefix = ["ctrl+b", "f12"]`: "ctrl+b / f12",
	} {
		st, _ := openBeside(t, "[keybindings.session]\ndetach = \"ctrl+s\"\n"+written+"\n")
		keys := sessionKeys(t, st)
		if got := keys.Binding(keybind.TmuxPrefix).Label(); got != want {
			t.Errorf("%s imported as %q, want %q", written, got, want)
		}
		if got := keys.Binding(keybind.Detach).Label(); got != "ctrl+s" {
			t.Errorf("%s: detach = %q", written, got)
		}
	}
}

// Two releases can share one store. A table saved by the one with more
// actions still loads here, and saving here keeps what it stored.
func TestKeysOfANewerReleaseSurviveThisOne(t *testing.T) {
	st := newTestStore(t)
	stored := `{"detach":["ctrl+s"],"from_a_newer_release":["f12"]}`
	if err := st.SetSetting(keysSetting(keybind.ScopeSession), stored); err != nil {
		t.Fatalf("SetSetting: %v", err)
	}
	keys := sessionKeys(t, st)
	if got := keys.Binding(keybind.Detach).Label(); got != "ctrl+s" {
		t.Fatalf("detach = %q", got)
	}
	if err := saveTable(st, keys.With(keybind.Review, bindingOf(t, "alt+r"))); err != nil {
		t.Fatalf("SetKeys: %v", err)
	}
	raw, err := st.Setting(keysSetting(keybind.ScopeSession))
	if err != nil || !strings.Contains(raw, `"from_a_newer_release":["f12"]`) || !strings.Contains(raw, `"review":["alt+r"]`) {
		t.Fatalf("stored keys = %s, %v", raw, err)
	}
}

// A newer release may store a value that is not a list of keys; this one
// loads around it and saves it back untouched.
func TestKeysOfANewerReleaseKeepTheirShape(t *testing.T) {
	st := newTestStore(t)
	stored := `{"detach":["ctrl+s"],"from_a_newer_release":{"keys":"f12"}}`
	if err := st.SetSetting(keysSetting(keybind.ScopeSession), stored); err != nil {
		t.Fatalf("SetSetting: %v", err)
	}
	keys := sessionKeys(t, st)
	if err := saveTable(st, keys.With(keybind.Review, bindingOf(t, "alt+r"))); err != nil {
		t.Fatalf("SetKeys: %v", err)
	}
	raw, err := st.Setting(keysSetting(keybind.ScopeSession))
	if err != nil || !strings.Contains(raw, `"from_a_newer_release":{"keys":"f12"}`) {
		t.Fatalf("stored keys = %s, %v", raw, err)
	}
}

// A known action stored in a shape this release cannot read is refused,
// as a stored key it cannot parse is.
func TestStoredKeysRefuseAKnownActionOfTheWrongShape(t *testing.T) {
	st := newTestStore(t)
	if err := st.SetSetting(keysSetting(keybind.ScopeList), `{"help":"H"}`); err != nil {
		t.Fatalf("SetSetting: %v", err)
	}
	if _, err := st.ListKeys(); err == nil || !strings.Contains(err.Error(), "help") {
		t.Fatalf("ListKeys = %v, want an error naming help", err)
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

// saveTable stores every action of keys, as a picker that moved them all.
func saveTable(st *Store, keys keybind.Table) error {
	names := make([]string, 0, len(keys.Actions()))
	for _, action := range keys.Actions() {
		names = append(names, action.Name)
	}
	_, err := st.SaveKeyActions(keys, names)
	return err
}
