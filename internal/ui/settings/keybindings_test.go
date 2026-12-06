package settings

import (
	"testing"

	"github.com/YoanWai/agent-manager/internal/keybind"
)

func bindingOf(t *testing.T, spec string) keybind.Binding {
	t.Helper()
	parsed, err := keybind.Parse(spec)
	if err != nil {
		t.Fatal(err)
	}
	return keybind.Keys(parsed)
}

// A refusal read back while the picker holds more edits puts back only the
// move that clashes with the stored row; the rest of the user's moves stay.
// The base pairs with the picker's tables by scope, not position.
func TestAdoptStoredKeysRevertsOnlyTheClashingMove(t *testing.T) {
	ctx := testContext()
	s := openState(ctx)
	s.KeyBase = []keybind.Table{ctx.List, ctx.Session}
	s.Tables = []keybind.Table{ctx.Session, ctx.List.With(keybind.Quit, bindingOf(t, "f10")).With(keybind.Help, bindingOf(t, "Q"))}
	stored := ctx.List.With(keybind.NewSession, bindingOf(t, "Q"))

	s.AdoptStoredKeys([]keybind.Table{stored})

	list := s.Tables[1]
	if got := list.Binding(keybind.Quit).Label(); got != "f10" {
		t.Fatalf("quit = %q, want the unrelated move to f10 kept", got)
	}
	if got, want := list.Binding(keybind.Help).Label(), stored.Binding(keybind.Help).Label(); got != want {
		t.Fatalf("help = %q, want the clashing move back on the stored %q", got, want)
	}
	if got := list.Binding(keybind.NewSession).Label(); got != "Q" {
		t.Fatalf("new_session = %q, want the stored Q", got)
	}
	if !sameTable(s.KeyBase[0], stored) || !sameTable(s.KeyBase[1], ctx.Session) {
		t.Fatal("the base should be the stored table")
	}
	changes := s.KeysToSave()
	if len(changes) != 1 || len(changes[0].Actions) != 1 || changes[0].Actions[0] != keybind.Quit {
		t.Fatalf("a retry saves %v, want only quit", changes)
	}
}

// Putting a clashing move back can free a key another move needs, or take
// one: a swap whose one side clashes goes back whole, and the table stays
// valid.
func TestAdoptStoredKeysPutsBackASwapWhoseSideClashes(t *testing.T) {
	ctx := testContext()
	s := openState(ctx)
	search, filter := ctx.List.Binding(keybind.Search), ctx.List.Binding(keybind.Filter)
	s.KeyBase = []keybind.Table{ctx.Session, ctx.List}
	s.Tables = []keybind.Table{ctx.Session, ctx.List.With(keybind.Search, filter).With(keybind.Filter, bindingOf(t, "Q"))}
	stored := ctx.List.With(keybind.NewSession, bindingOf(t, "Q"))

	s.AdoptStoredKeys([]keybind.Table{stored})

	list := s.Tables[1]
	if err := list.Validate(); err != nil {
		t.Fatalf("adopted table: %v", err)
	}
	if list.Binding(keybind.Search).Label() != search.Label() || list.Binding(keybind.Filter).Label() != filter.Label() {
		t.Fatalf("search %q filter %q, want both back on the stored keys", list.Binding(keybind.Search).Label(), list.Binding(keybind.Filter).Label())
	}
}
