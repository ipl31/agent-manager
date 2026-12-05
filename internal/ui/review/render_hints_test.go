package review

import (
	"strings"
	"testing"

	diff "github.com/YoanWai/agent-manager/internal/diff/model"
	git "github.com/YoanWai/agent-manager/internal/git/value"
	"github.com/YoanWai/agent-manager/internal/keybind"
	"github.com/YoanWai/agent-manager/internal/ui/presentation"
)

// The empty panes and the commit picker name the key that moves on, or
// the click that does when the action has none.
func TestReviewHintsFollowTheBindings(t *testing.T) {
	m := New(false)
	m.target = Target{ID: "test"}
	ctx := RenderContext{GlyphMode: presentation.GlyphModeBasic}
	for _, tc := range []struct {
		scopeKey, filterKey, scope, filtered, commit string
	}{
		{"f8", "f9", "f8 cycles scope", "f9 shows the rest", "f8 to the commit scope first"},
		{"", "", "click scope", "click all files", "click scope until it shows commit"},
	} {
		keys := keybind.DefaultReview()
		for action, name := range map[string]string{keybind.ReviewScope: tc.scopeKey, keybind.ReviewCodeOnly: tc.filterKey} {
			var binding keybind.Binding
			if name != "" {
				key, err := keybind.Parse(name)
				if err != nil {
					t.Fatal(err)
				}
				binding = keybind.Keys(key)
			}
			keys = keys.With(action, binding)
		}
		m.SetKeyBindings(keys)
		m.codeOnly = false
		m.set.Files = nil
		for _, got := range []string{m.FileList(ctx, 40, 10).Text, m.Code(ctx, 40, 10).Text} {
			if !strings.Contains(got, tc.scope) {
				t.Fatalf("empty pane = %q, want %q", got, tc.scope)
			}
		}
		if _, _, got := m.CommitPickerRows(ctx.GlyphMode); got != tc.commit {
			t.Fatalf("commit picker hint = %q, want %q", got, tc.commit)
		}
		m.codeOnly = true
		m.set.Files = []diff.FileDiff{{File: git.ChangedFile{Path: "image.png"}}}
		for _, got := range []string{m.FileList(ctx, 40, 10).Text, m.Code(ctx, 40, 10).Text} {
			if !strings.Contains(got, tc.filtered) {
				t.Fatalf("filtered pane = %q, want %q", got, tc.filtered)
			}
		}
	}
}
