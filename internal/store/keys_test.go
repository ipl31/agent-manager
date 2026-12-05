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

func reviewKeys(t *testing.T, st *Store) keybind.Table {
	t.Helper()
	keys, err := st.ReviewKeys()
	if err != nil {
		t.Fatalf("ReviewKeys: %v", err)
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
		scope, action, other, shipped string
		load                          func(*testing.T, *Store) keybind.Table
	}{
		{keybind.ScopeList, keybind.Review, keybind.Search, "ctrl+r", listKeys},
		{keybind.ScopeSession, keybind.Review, keybind.Editor, "ctrl+r", sessionKeys},
		{keybind.ScopeReview, keybind.ReviewClose, keybind.ReviewLayout, "q", reviewKeys},
	} {
		t.Run(tc.scope, func(t *testing.T) {
			st := newTestStore(t)
			if err := st.SetSetting(keysSetting(tc.scope), `{"`+tc.action+`":["f9"]}`); err != nil {
				t.Fatal(err)
			}
			opened := tc.load(t, st)
			taken := `{"` + tc.action + `":["f9"],"` + tc.other + `":["` + tc.shipped + `"]}`
			if err := st.SetSetting(keysSetting(tc.scope), taken); err != nil {
				t.Fatal(err)
			}
			restored := opened.With(tc.action, opened.Defaults().Binding(tc.action))
			_, err := st.SaveKeyActions(restored, []string{tc.action})
			if err == nil || !strings.Contains(err.Error(), "bound to both") {
				t.Fatalf("err = %v, want the clash", err)
			}
			if raw, _ := st.Setting(keysSetting(tc.scope)); raw != taken {
				t.Fatalf("a refused save changed the row to %s", raw)
			}
			if got := tc.load(t, st).Binding(tc.action).Label(); got != "f9" {
				t.Fatalf("%s = %q after the refused save, want f9", tc.action, got)
			}
		})
	}
}

// A restored default nobody else holds drops the action from the row and
// keeps what another writer stored.
func TestSaveKeyActionsRestoresADefaultNobodyTook(t *testing.T) {
	for _, tc := range []struct {
		scope, action, shipped, other, key string
		load                               func(*testing.T, *Store) keybind.Table
	}{
		{keybind.ScopeList, keybind.Review, "ctrl+r", keybind.Quit, "Q", listKeys},
		{keybind.ScopeSession, keybind.Review, "ctrl+r", keybind.Editor, "f5", sessionKeys},
		{keybind.ScopeReview, keybind.ReviewClose, "q", keybind.ReviewLayout, "f8", reviewKeys},
	} {
		t.Run(tc.scope, func(t *testing.T) {
			st := newTestStore(t)
			if err := st.SetSetting(keysSetting(tc.scope), `{"`+tc.action+`":["f9"]}`); err != nil {
				t.Fatal(err)
			}
			opened := tc.load(t, st)
			if err := st.SetSetting(keysSetting(tc.scope), `{"`+tc.action+`":["f9"],"`+tc.other+`":["`+tc.key+`"]}`); err != nil {
				t.Fatal(err)
			}
			restored := opened.With(tc.action, opened.Defaults().Binding(tc.action))
			saved, err := st.SaveKeyActions(restored, []string{tc.action})
			if err != nil {
				t.Fatalf("SaveKeyActions: %v", err)
			}
			if raw, _ := st.Setting(keysSetting(tc.scope)); raw != `{"`+tc.other+`":["`+tc.key+`"]}` {
				t.Fatalf("stored keys = %s", raw)
			}
			if got := saved.Binding(tc.action).Label(); got != tc.shipped {
				t.Fatalf("%s = %q, want its default %s", tc.action, got, tc.shipped)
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

// The review table takes the shell's shapes, the picker stores what moved,
// and putting every key back stores nothing.
func TestReviewKeysPersistAndReset(t *testing.T) {
	dir := t.TempDir()
	st := reopen(t, dir)
	check := func(st *Store, want keybind.Table) {
		t.Helper()
		got, err := st.ReviewKeys()
		if err != nil || !sameTable(got, want) {
			t.Fatalf("ReviewKeys = %v, %v, want %v", got, err, want)
		}
	}
	defaults := keybind.DefaultReview()
	check(st, defaults)
	raw := `{"layout":["shift+x","F8"],"code_only":"none","help":"f2"}`
	if err := CheckReviewKeys(raw); err != nil {
		t.Fatal(err)
	}
	if err := st.SetSetting(keybind.ReviewSetting, raw); err != nil {
		t.Fatal(err)
	}
	changed := defaults.With(keybind.ReviewLayout, bindingOf(t, "X", "f8")).
		With(keybind.ReviewCodeOnly, keybind.Binding{}).
		With(keybind.Help, bindingOf(t, "f2"))
	check(reopen(t, dir), changed)
	if err := saveTable(st, changed); err != nil {
		t.Fatal(err)
	}
	check(reopen(t, dir), changed)
	if err := saveTable(st, defaults); err != nil {
		t.Fatal(err)
	}
	check(reopen(t, dir), defaults)
	if raw, err := st.Setting(keybind.ReviewSetting); raw != "{}" || err != nil {
		t.Fatalf("reset row = %q, %v", raw, err)
	}
}

// A picker save merges into the review row in the shapes the shell wrote,
// leaving the actions it did not move as they were.
func TestSaveKeyActionsKeepsTheShellsReviewRow(t *testing.T) {
	st := newTestStore(t)
	if err := st.SetSetting(keybind.ReviewSetting, `{"layout":"f8","code_only":"none"}`); err != nil {
		t.Fatal(err)
	}
	stored, err := st.SaveKeyActions(keybind.DefaultReview().With(keybind.ReviewClose, bindingOf(t, "f9")), []string{keybind.ReviewClose})
	if err != nil {
		t.Fatalf("SaveKeyActions: %v", err)
	}
	if raw, _ := st.Setting(keybind.ReviewSetting); raw != `{"close":["f9"],"code_only":"none","layout":"f8"}` {
		t.Fatalf("review row = %s", raw)
	}
	if stored.Binding(keybind.ReviewLayout).Label() != "f8" || len(stored.Binding(keybind.ReviewCodeOnly).Keys()) != 0 {
		t.Fatalf("returned table lost the shell's keys")
	}
}

func TestCheckReviewKeysRefusesInvalidOverrides(t *testing.T) {
	for _, raw := range []string{
		`{"layout":"esc"}`, `{"layout":"ctrl+c"}`, `{"layout":["pgdn","pgdown"]}`,
		`{"layout":"pgdn","page_down":"pgdown"}`, `{"typo":"a"}`, `{"layout":null}`,
		`{"layout":false}`, `{"layout":"ctrl+shift+x"}`, `null`, `[]`, `not json`,
	} {
		if err := CheckReviewKeys(raw); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
	// The shell refuses a key another action still holds by default, as
	// the picker does, and takes it once that action is given another.
	if err := CheckReviewKeys(`{"help":"c"}`); err == nil || !strings.Contains(err.Error(), "bound to both") {
		t.Errorf("took c from comment: %v", err)
	}
	if err := CheckReviewKeys(`{"help":["b","H"],"branch":"none"}`); err != nil {
		t.Errorf("refused a key its default holder let go: %v", err)
	}
	if err := CheckReviewKeys(`{"layout":"\u001b"}`); err == nil {
		t.Error("took a literal escape character")
	}
}

// A name stored by a newer release is skipped when reading, refused only
// when the shell writes it.
func TestReviewKeysSkipANewerReleasesAction(t *testing.T) {
	st := newTestStore(t)
	if err := st.SetSetting(keybind.ReviewSetting, `{"from_a_newer_release":"f9","layout":"f8"}`); err != nil {
		t.Fatal(err)
	}
	keys, err := st.ReviewKeys()
	if err != nil || keys.Binding(keybind.ReviewLayout).Label() != "f8" {
		t.Fatalf("ReviewKeys = %v, %v", keys.Binding(keybind.ReviewLayout), err)
	}
}

// Review used to answer to the list's Help keys less its own; the first
// open after the upgrade gives the review table those keys, once.
func TestReviewHelpSeedKeepsTheKeysReviewAnsweredTo(t *testing.T) {
	for _, tc := range []struct {
		name, list, review, want string
	}{
		{"remapped", `{"help":["H"]}`, "", "H"},
		{"partly conflicting", `{"help":["b","H","f2"]}`, "", "H / f2"},
		{"entirely conflicting", `{"help":["b"]}`, "", ""},
		{"disabled", `{"help":[]}`, "", ""},
		{"default claimed in list", `{"new_session":["?"]}`, "", ""},
		{"explicit review keys", `{"help":["H"]}`, `{"help":"f7"}`, "f7"},
		{"explicit review defaults", `{"help":["H"]}`, `{}`, "?"},
		{"list does not load", `{"help":"H"}`, "", "?"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			st := reopen(t, dir)
			if _, err := st.db.Exec("DELETE FROM settings WHERE key = ?", reviewHelpSeedSetting); err != nil {
				t.Fatal(err)
			}
			if err := st.SetSetting(keysSetting(keybind.ScopeList), tc.list); err != nil {
				t.Fatal(err)
			}
			if tc.review != "" {
				if err := st.SetSetting(keybind.ReviewSetting, tc.review); err != nil {
					t.Fatal(err)
				}
			}
			keys, err := reopen(t, dir).ReviewKeys()
			if err != nil || keys.Binding(keybind.Help).Label() != tc.want {
				t.Fatalf("seeded Review Help = %q, %v; want %q", keys.Binding(keybind.Help).Label(), err, tc.want)
			}
			if err := saveTable(st, keybind.DefaultReview()); err != nil {
				t.Fatal(err)
			}
			if err := st.SetSetting(keysSetting(keybind.ScopeList), `{"help":["z"]}`); err != nil {
				t.Fatal(err)
			}
			if keys, err = reopen(t, dir).ReviewKeys(); err != nil || !sameTable(keys, keybind.DefaultReview()) {
				t.Fatalf("a second open seeded again: %q, %v", keys.Binding(keybind.Help).Label(), err)
			}
		})
	}
}

func TestReviewHelpSeedRunsAfterConfigImport(t *testing.T) {
	st, _ := openBeside(t, "[keybindings.list]\nhelp = ['b', 'H']\n")
	keys, err := st.ReviewKeys()
	if err != nil || keys.Binding(keybind.Help).Label() != "H" {
		t.Fatalf("imported Review Help = %q, %v", keys.Binding(keybind.Help).Label(), err)
	}
}

// A fresh store seeds nothing, so the list's Help and Review's stay apart.
func TestLaterListHelpChangesStayInTheList(t *testing.T) {
	dir := t.TempDir()
	st := reopen(t, dir)
	if err := saveTable(st, keybind.DefaultList().With(keybind.Help, bindingOf(t, "H"))); err != nil {
		t.Fatal(err)
	}
	got, err := reopen(t, dir).ReviewKeys()
	if err != nil || !sameTable(got, keybind.DefaultReview()) {
		t.Fatalf("later list setting changed Review Help to %q, %v", got.Binding(keybind.Help).Label(), err)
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
