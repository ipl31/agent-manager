package review

import (
	"fmt"
	"path/filepath"

	git "github.com/YoanWai/agent-manager/internal/git/value"
	"github.com/YoanWai/agent-manager/internal/keybind"
	"github.com/YoanWai/agent-manager/internal/ui/presentation"
)

type footerAction struct {
	name  string
	label func(*Model) string
	move  bool
}

func label(text string) func(*Model) string { return func(*Model) string { return text } }

var footerActions = []footerAction{
	{keybind.ReviewComment, label("comment"), false},
	{keybind.ReviewDiscard, label("remove/handle"), false},
	{keybind.ReviewSend, sendLabel, false},
	{keybind.ReviewReviewed, label("reviewed"), false},
	{keybind.ReviewMarkAll, label("all reviewed"), false},
	{keybind.ReviewScope, func(m *Model) string { return "scope: " + m.scope.String() }, false},
	{keybind.ReviewRepo, repoLabel, false},
	{keybind.ReviewBranch, label("branch"), false},
	{keybind.ReviewTarget, label("target"), false},
	{keybind.ReviewCommitPicker, commitScopeLabel("commit"), false},
	{keybind.ReviewOlderCommit, commitScopeLabel("older commit"), false},
	{keybind.ReviewNewerCommit, commitScopeLabel("newer commit"), false},
	{keybind.ReviewOldestCommit, commitScopeLabel("oldest commit"), false},
	{keybind.ReviewNewestCommit, commitScopeLabel("newest commit"), false},
	{keybind.ReviewLineUp, label("line up"), true},
	{keybind.ReviewLineDown, label("line down"), true},
	{keybind.ReviewHalfDown, label("half down"), true},
	{keybind.ReviewHalfUp, label("half up"), true},
	{keybind.ReviewPageUp, label("page up"), true},
	{keybind.ReviewPageDown, label("page down"), true},
	{keybind.ReviewTop, label("top"), true},
	{keybind.ReviewBottom, label("bottom"), true},
	{keybind.ReviewNextFile, label("next file"), true},
	{keybind.ReviewPrevFile, label("prev file"), true},
	{keybind.ReviewNextChange, label("next change"), true},
	{keybind.ReviewPrevChange, label("prev change"), true},
	{keybind.ReviewLayout, label("layout"), true},
	{keybind.ReviewCodeOnly, filterLabel, true},
	{keybind.ReviewOpenFile, label("open file"), true},
	{keybind.Help, label("keys"), true},
	{keybind.ReviewClose, label("close"), true},
}

// quitPair is the one footer pair Review names but does not handle: root
// decides ctrl+c for every surface.
var quitPair = [2]string{"ctrl+c", "quit"}

func sendLabel(m *Model) string {
	if count := m.DraftCount(); count > 0 {
		return fmt.Sprintf("send %d", count)
	}
	return "send"
}

func repoLabel(m *Model) string {
	if len(m.repoRoots) > 0 {
		return "repo: " + presentation.EscapeControlsInline(filepath.Base(m.repoSel))
	}
	return "repo"
}

// commitScopeLabel shows text while the commit scope is in view, the only
// scope the commit keys act in.
func commitScopeLabel(text string) func(*Model) string {
	return func(m *Model) string {
		if m.scope != git.ScopeCommit {
			return ""
		}
		return text
	}
}

func filterLabel(m *Model) string {
	if m.codeOnly {
		return "all files"
	}
	return "code only"
}

func (m *Model) KeyBindings() keybind.Table { return m.keys }

func (m *Model) SetKeyBindings(keys keybind.Table) { m.keys = keys }

func (m *Model) keyLabel(action, separator string, mode presentation.GlyphMode) string {
	keys := m.keys.Binding(action).Text(separator, mode.Effective() == presentation.GlyphModeAdvanced)
	if action == keybind.ReviewClose {
		if keys == "" {
			return "esc"
		}
		return "esc" + separator + keys
	}
	return keys
}

func (m *Model) Pager(mode presentation.GlyphMode, wrap bool) [2]string {
	label := "more actions"
	if wrap {
		label = "first actions"
	}
	return [2]string{m.primaryKeyLabel(keybind.ReviewMoreActions, mode), label}
}

func (m *Model) primaryKeyLabel(action string, mode presentation.GlyphMode) string {
	keys := m.keys.Binding(action).Keys()
	if len(keys) == 0 {
		return ""
	}
	return keybind.Keys(keys[0]).Text("", mode.Effective() == presentation.GlyphModeAdvanced)
}

func (m *Model) controlHint(action string, mode presentation.GlyphMode, keyboard, mouse string) string {
	if key := m.primaryKeyLabel(action, mode); key != "" {
		return key + keyboard
	}
	return mouse
}

func (m *Model) HelpRows(mode presentation.GlyphMode) [][2]string {
	var rows [][2]string
	for _, action := range m.keys.Actions() {
		key := m.keyLabel(action.Name, " / ", mode)
		if key == "" {
			key = "off"
		}
		rows = append(rows, [2]string{key, action.Does})
	}
	return rows
}
