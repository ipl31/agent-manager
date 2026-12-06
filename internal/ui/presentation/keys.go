package presentation

import "strings"

// spelledMark opens a key label already spelled for the glyph mode. It is
// a word joiner, so a label that reaches the screen unread still draws as
// itself.
const spelledMark = "\u2060"

// Spelled marks a key label already spelled for the glyph mode, such as one
// naming a user's keys, so KeyLabel leaves it as it is: formatting it again
// would read a literal ↵ key as enter.
func Spelled(label string) string { return spelledMark + label }

// Unspelled is the label without the mark Spelled gives it, and whether
// it had the mark.
func Unspelled(label string) (string, bool) { return strings.CutPrefix(label, spelledMark) }

// KeyLabel formats manager-owned key hints, separately from user content
// and the one-cell marks used by rows and loaders.
func KeyLabel(mode GlyphMode, label string) string {
	if spelled, ok := strings.CutPrefix(label, spelledMark); ok {
		return spelled
	}
	if mode.Effective() != GlyphModeBasic {
		return label
	}
	return strings.ReplaceAll(strings.ReplaceAll(label, "↵", "enter"), "⌫", "backspace")
}

// NavigationLabel formats fixed manager text before it is combined with user content.
func NavigationLabel(mode GlyphMode, label string) string {
	if mode.Effective() != GlyphModeBasic {
		return label
	}
	return navigationLabels.Replace(label)
}

var navigationLabels = strings.NewReplacer("↑↓", "up/down", "←→", "left/right", "↑", "up", "↓", "down", "←", "left", "→", "right", "↕", "up/down")

// NavigationSet includes variable-width directional fragments, separate from row marks.
type NavigationSet struct{ UpGlyph, DownGlyph, UpDownGlyph, ToGlyph string }

func NavigationFor(mode GlyphMode) NavigationSet {
	if mode.Effective() == GlyphModeBasic {
		return NavigationSet{UpGlyph: "^", DownGlyph: "v", UpDownGlyph: "^v", ToGlyph: "->"}
	}
	return NavigationSet{UpGlyph: "↑", DownGlyph: "↓", UpDownGlyph: "↕", ToGlyph: "→"}
}
