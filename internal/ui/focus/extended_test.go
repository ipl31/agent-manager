package focus

import (
	"bytes"
	"context"
	"io"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

func TestExtendedKeyName(t *testing.T) {
	for _, tc := range []struct {
		sequence string
		want     string
	}{
		{"\x1b[13;2u", "S-Enter"},
		{"\x1b[13;3u", "M-Enter"},
		{"\x1b[13;5u", "C-Enter"},
		{"\x1b[13;6u", "C-S-Enter"},
		{"\x1b[13;8u", "C-M-S-Enter"},
		{"\x1b[9;2u", "S-Tab"},
		{"\x1b[9;5u", "C-Tab"},
		{"\x1b[127;5u", "C-BSpace"},
		{"\x1b[27;2u", "S-Escape"},
		{"\x1b[32;2u", "S-Space"},
		{"\x1b[27;2;13~", "S-Enter"},
		{"\x1b[27;5;13~", "C-Enter"},
		{"\x1b[27;4;9~", "M-S-Tab"},
	} {
		want := ExtendedKeyMsg{Name: tc.want}
		if got := decodeExtendedKey([]byte(tc.sequence)); got != want {
			t.Errorf("decodeExtendedKey(%q) = %#v, want %#v", tc.sequence, got, want)
		}
	}
}

func TestExtendedCtrlKeepsTheChordSeparateFromItsBinding(t *testing.T) {
	for _, tc := range []struct {
		sequence string
		name     string
		binding  string
		legacy   string
	}{
		{"\x1b[93;5u", "C-]", "ctrl+]", "\x1d"},
		{"\x1b[27;5;93~", "C-]", "ctrl+]", "\x1d"},
		{"\x1b[113;5u", "C-q", "ctrl+q", "\x11"},
		{"\x1b[27;5;113~", "C-q", "ctrl+q", "\x11"},
		{"\x1b[81;5u", "C-Q", "ctrl+q", "\x11"},
		{"\x1b[113;7u", "C-M-q", "", "\x1b\x11"},
		{"\x1b[113;6u", "C-S-q", "", ""},
		{"\x1b[64;5u", "C-@", "ctrl+@", "\x00"},
		{"\x1b[92;5u", "C-\\", "ctrl+\\", "\x1c"},
		{"\x1b[94;5u", "C-^", "ctrl+^", "\x1e"},
		{"\x1b[95;5u", "C-_", "ctrl+_", "\x1f"},
		{"\x1b[63;5u", "C-?", "", "\x7f"},
		{"\x1b[105;5u", "C-i", "", "\t"},
		{"\x1b[109;5u", "C-m", "", ""},
		{"\x1b[27;5;109~", "C-m", "", ""},
		{"\x1b[91;5u", "C-[", "", "\x1b"},
		{"\x1b[47;5u", "C-/", "", "\x1f"},
		{"\x1b[27;5;47~", "C-/", "", "\x1f"},
		{"\x1b[49;5u", "C-1", "", ""},
		{"\x1b[51;5u", "C-3", "", "\x1b"},
	} {
		got, ok := decodeExtendedKey([]byte(tc.sequence)).(ExtendedKeyMsg)
		if !ok || got.Name != tc.name {
			t.Errorf("decodeExtendedKey(%q) = %#v, want %q", tc.sequence, got, tc.name)
			continue
		}
		binding, ok := got.ControlBinding()
		if ok != (tc.binding != "") || ok && binding.String() != tc.binding {
			t.Errorf("%s binding = %q, %t, want %q", tc.name, binding, ok, tc.binding)
		}
		if legacy := string(got.legacyControlBytes()); legacy != tc.legacy {
			t.Errorf("%s legacy bytes = %q, want %q", tc.name, legacy, tc.legacy)
		}
	}
}

func TestExtendedKeyRefusesWhatItCannotName(t *testing.T) {
	for _, sequence := range []string{
		"\x1b[13u",        // no modifier: Bubble Tea reads plain Enter itself
		"\x1b[13;1u",      // a modifier field holding no modifier
		"\x1b[13;10u",     // super
		"\x1b[13;2:1u",    // an event type
		"\x1b[13:13;2u",   // an alternate key
		"\x1b[113;5:3u",   // a key release must not trigger a binding
		"\x1b[27;5;93;1~", // extra field on an otherwise valid Ctrl+]
		"\x1b[57399;2u",   // a keypad key
		"\x1b[27;2;97~",   // a letter in the xterm form
		"\x1b[28;2;13~",   // not the xterm modified key form
		"\x1b[27;2;13;1~", // an extra field
		"\x1b[13;2~",      // a function key form
		"\x1b[;2u",        // no code
		"\x1b[13;u",       // no modifier value
		"\x1b[13;2",       // no final byte
		"[13;2u",          // no escape
		"\x1b[99999999999999999999;2u",
	} {
		if got := decodeExtendedKey([]byte(sequence)); got != nil {
			t.Errorf("decodeExtendedKey(%q) = %#v, want refused", sequence, got)
		}
	}
}

type extendedKeyRecorder struct {
	got []ExtendedKeyMsg
}

func (r *extendedKeyRecorder) Init() tea.Cmd { return nil }

func (r *extendedKeyRecorder) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if key, ok := msg.(ExtendedKeyMsg); ok {
		r.got = append(r.got, key)
		if len(r.got) == 2 {
			return r, tea.Quit
		}
	}
	return r, nil
}

func (r *extendedKeyRecorder) View() string { return "" }

// Bubble Tea hands these sequences over as an unexported type, so an upgrade
// that renames it has to fail here instead of dropping Shift+Enter again.
func TestExtendedKeyReadsBubbleTeasUnknownSequence(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	recorder := &extendedKeyRecorder{}
	program := tea.NewProgram(recorder,
		tea.WithContext(ctx),
		tea.WithInput(bytes.NewReader([]byte("\x1b[13;2u\x1b[27;5;13~"))),
		tea.WithOutput(io.Discard),
		tea.WithoutRenderer(),
		tea.WithoutSignalHandler(),
		tea.WithFilter(func(_ tea.Model, msg tea.Msg) tea.Msg { return ExtendedKey(msg) }),
	)
	if _, err := program.Run(); err != nil {
		t.Fatalf("Run: %v, got %v", err, recorder.got)
	}
	want := []ExtendedKeyMsg{{Name: "S-Enter"}, {Name: "C-Enter"}}
	if len(recorder.got) != len(want) || recorder.got[0] != want[0] || recorder.got[1] != want[1] {
		t.Fatalf("program read %v, want %v", recorder.got, want)
	}
}

func TestExtendedKeyPassesOtherMessagesThrough(t *testing.T) {
	size := tea.WindowSizeMsg{Width: 80, Height: 24}
	if got := ExtendedKey(size); got != tea.Msg(size) {
		t.Fatalf("ExtendedKey(%#v) = %#v", size, got)
	}
}

// Measured on tmux 3.1c, 3.2a, 3.3a and 3.5a: a pane that never asked for
// extended keys gets Alt alone as an ESC prefix on the bare key, and any other
// modified key as the bare key, its name typed out, or nothing.
func TestReachesLegacyPane(t *testing.T) {
	for name, want := range map[string]bool{
		"M-Enter":     true,
		"M-Tab":       true,
		"M-BSpace":    true,
		"M-Escape":    true,
		"M-Space":     true,
		"S-Enter":     false,
		"C-Enter":     false,
		"C-S-Enter":   false,
		"M-S-Enter":   false,
		"C-M-Enter":   false,
		"C-M-S-Enter": false,
		"S-Tab":       false,
		"C-BSpace":    false,
		"C-Escape":    false,
		"S-Space":     false,
		"C-Space":     false,
	} {
		if got := reachesLegacyPane(name); got != want {
			t.Errorf("reachesLegacyPane(%q) = %t, want %t", name, got, want)
		}
	}
}
