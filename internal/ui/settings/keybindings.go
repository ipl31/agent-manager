package settings

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/YoanWai/agent-manager/internal/keybind"
	tea "github.com/charmbracelet/bubbletea"
)

// keySection is how the picker introduces each table and words a key it
// has turned off: inside a session that key now belongs to the agent.
type keySection struct {
	title string
	off   string
}

func keySectionFor(keys keybind.Table) keySection {
	if keys.Scope() == keybind.ScopeSession {
		return keySection{"inside a session · every other key reaches the agent", "off, the agent gets it"}
	}
	if keys.Scope() == keybind.ScopeReview {
		return keySection{"in diff review · esc and ctrl+c stay as they are", "off, a click still works"}
	}
	return keySection{"in the manager · esc and ctrl+c stay as they are", "off"}
}

// movedName names an action in the summary and the reset question. Review
// shares names with the list, help among them, so its own are prefixed.
func movedName(keys keybind.Table, action string) string {
	if keys.Scope() == keybind.ScopeReview {
		return keybind.ScopeReview + "." + action
	}
	return action
}

// tmux_prefix off hands the agent no key, since tmux keeps the prefix it had.
func (s keySection) offLabel(action string) string {
	if action == keybind.TmuxPrefix {
		return "off, your prefix stays"
	}
	return s.off
}

type KeyRow struct {
	Table  int
	Action keybind.Action
}

func KeyRows(tables []keybind.Table) []KeyRow {
	var rows []KeyRow
	for i, keys := range tables {
		for _, action := range keys.Actions() {
			rows = append(rows, KeyRow{Table: i, Action: action})
		}
	}
	return rows
}

func keybindingsSummary(tables ...keybind.Table) string {
	var moved []string
	for _, keys := range tables {
		defaults := keys.Defaults()
		for _, action := range keys.Actions() {
			label := labelOrOff(keys.Binding(action.Name))
			if label == labelOrOff(defaults.Binding(action.Name)) {
				continue
			}
			moved = append(moved, movedName(keys, action.Name)+" "+label)
		}
	}
	switch len(moved) {
	case 0:
		return "defaults"
	case 1, 2:
		return strings.Join(moved, " · ")
	}
	return fmt.Sprintf("%d moved", len(moved))
}

func labelOrOff(binding keybind.Binding) string {
	if label := binding.Label(); label != "" {
		return label
	}
	return "off"
}

func (s *State) openKeyPicker(ctx Context) {
	s.KeyPicker = true
	s.Tables = []keybind.Table{ctx.Session, ctx.List, ctx.Review}
	s.KeyBase = slices.Clone(s.Tables)
	s.KeyCursor = 0
	s.KeyCapture = false
	s.KeyAppend = false
	s.KeyReset = false
}

func (s *State) PickedRow() KeyRow {
	return KeyRows(s.Tables)[s.KeyCursor]
}

func (s *State) pickedTable() keybind.Table {
	return s.Tables[s.PickedRow().Table]
}

func (s *State) keyPickerKey(msg tea.KeyMsg) Result {
	if s.KeyCapture {
		return Result{Notice: s.captureKey(msg)}
	}
	if s.KeyReset {
		s.answerKeyReset(msg)
		return Result{}
	}
	count := len(KeyRows(s.Tables))
	switch msg.String() {
	case "up", "k":
		s.KeyCursor = (s.KeyCursor + count - 1) % count
	case "down", "j":
		s.KeyCursor = (s.KeyCursor + 1) % count
	case "enter", "a":
		s.KeyCapture = true
		s.KeyAppend = msg.String() == "a"
		return Result{Notice: clearNotice()}
	case "d":
		return Result{Notice: s.setBinding(keybind.Keys())}
	case "r":
		s.KeyReset = len(keyResetChanges(s.Tables...)) > 0
		return Result{Notice: clearNotice()}
	case "esc":
		s.KeyPicker = false
		return Result{SaveKeys: true}
	}
	return Result{}
}

// Every key reaches here, so esc leaves rather than binds; Parse would
// refuse it anyway.
func (s *State) captureKey(msg tea.KeyMsg) Notice {
	s.KeyCapture = false
	if msg.String() == "esc" {
		return clearNotice()
	}
	key, err := keybind.Parse(msg.String())
	if err != nil {
		return errorNotice(err.Error())
	}
	binding := keybind.Keys(key)
	if s.KeyAppend {
		existing := s.pickedTable().Binding(s.PickedRow().Action.Name)
		if existing.Has(key.Tea()) {
			return errorNotice(fmt.Sprintf("%s already answers to %s", s.PickedRow().Action.Name, key))
		}
		binding = keybind.Keys(append(slices.Clone(existing.Keys()), key)...)
	}
	return s.setBinding(binding)
}

func (s *State) answerKeyReset(msg tea.KeyMsg) {
	switch msg.String() {
	case "y", "enter":
		for i, keys := range s.Tables {
			s.Tables[i] = keys.Defaults()
		}
		s.KeyReset = false
	case "n", "esc":
		s.KeyReset = false
	}
}

func keyResetChanges(tables ...keybind.Table) []string {
	var changes []string
	for _, keys := range tables {
		defaults := keys.Defaults()
		for _, action := range keys.Actions() {
			current, shipped := labelOrOff(keys.Binding(action.Name)), labelOrOff(defaults.Binding(action.Name))
			if current == shipped {
				continue
			}
			changes = append(changes, fmt.Sprintf("%s: %s back to %s", movedName(keys, action.Name), current, shipped))
		}
	}
	return changes
}

// The picker refuses what the store would refuse, so the table it saves
// always loads back.
func (s *State) setBinding(binding keybind.Binding) Notice {
	row := s.PickedRow()
	candidate := s.Tables[row.Table].With(row.Action.Name, binding)
	if err := candidate.Validate(); err != nil {
		return errorNotice(err.Error())
	}
	s.Tables[row.Table] = candidate
	return clearNotice()
}

// KeyChange is the actions the picker moved in one table, with the table
// it moved them in.
type KeyChange struct {
	Table   keybind.Table
	Actions []string
}

// KeysToSave is the actions the picker moved from the table of the same
// scope it opened on, per table, in the order the picker shows them, which
// is the order they commit. The saved tables take effect without a
// restart: the list reads its table on the next key, and for the session
// table the root rebinds the tmux keys.
func (s *State) KeysToSave() []KeyChange {
	var changed []KeyChange
	for _, keys := range s.Tables {
		for _, base := range s.KeyBase {
			if base.Scope() != keys.Scope() {
				continue
			}
			var moved []string
			for _, action := range keys.Actions() {
				if keys.Binding(action.Name).Label() != base.Binding(action.Name).Label() {
					moved = append(moved, action.Name)
				}
			}
			if len(moved) > 0 {
				changed = append(changed, KeyChange{Table: keys, Actions: moved})
			}
		}
	}
	return changed
}

// AdoptStoredKeys takes the tables as the store will hold them, the keys
// that last committed with the key saves still queued on top, as the base
// the next save measures from, so a save the store refused, failed or
// never reached is measured against the keys that will stand, and a retry
// writes what it needs.
// An action the picker has not moved from its base shows what the store
// holds; one it has moved keeps the move, unless the move clashes with a
// key the store holds, which the picker could then never clear. Only the
// clashing move goes back to the stored key; the rest stay.
func (s *State) AdoptStoredKeys(stored []keybind.Table) {
	for _, table := range stored {
		for i, keys := range s.Tables {
			for j, base := range s.KeyBase {
				if keys.Scope() != table.Scope() || base.Scope() != table.Scope() {
					continue
				}
				moved := map[string]bool{}
				adopted := table
				for _, action := range keys.Actions() {
					if keys.Binding(action.Name).Label() != base.Binding(action.Name).Label() {
						moved[action.Name] = true
						adopted = adopted.With(action.Name, keys.Binding(action.Name))
					}
				}
				s.Tables[i], s.KeyBase[j] = withoutClashingMoves(adopted, table, moved), table
			}
		}
	}
}

// withoutClashingMoves puts each moved action that clashes back on its
// stored key, one at a time, since a move put back can clash in turn with
// another move that took its old key. A clash between two keys the store
// holds, or a table refused for another reason, leaves the stored table.
func withoutClashingMoves(adopted, stored keybind.Table, moved map[string]bool) keybind.Table {
	for {
		err := adopted.Validate()
		if err == nil {
			return adopted
		}
		var conflict *keybind.ConflictError
		if !errors.As(err, &conflict) {
			return stored
		}
		var back string
		switch {
		case moved[conflict.Action]:
			back = conflict.Action
		case moved[conflict.Owner]:
			back = conflict.Owner
		default:
			return stored
		}
		delete(moved, back)
		adopted = adopted.With(back, stored.Binding(back))
	}
}
