package focus

import (
	"reflect"
	"strconv"
	"strings"
	"unicode"

	tea "github.com/charmbracelet/bubbletea"
)

// ExtendedKeyMsg is a modified key Bubble Tea reads only as an unknown CSI
// sequence, such as Shift+Enter, spelled as a tmux key name.
type ExtendedKeyMsg struct {
	Name      string
	control   rune
	modifiers int
}

// ControlBinding returns the manager's spelling of a Ctrl chord. Chords
// whose legacy byte aliases a named key must not perform that key's action.
func (msg ExtendedKeyMsg) ControlBinding() (tea.KeyMsg, bool) {
	if msg.control == 0 || msg.modifiers != ctrlBit {
		return tea.KeyMsg{}, false
	}
	key, ok := legacyCtrlKey(msg.control)
	switch key {
	case tea.KeyEnter, tea.KeyTab, tea.KeyEsc, tea.KeyBackspace:
		return tea.KeyMsg{}, false
	}
	return tea.KeyMsg{Type: key}, ok
}

var extendedKeyNames = map[int]string{
	9:   "Tab",
	13:  "Enter",
	27:  "Escape",
	32:  "Space",
	127: "BSpace",
}

const (
	shiftBit = 1 << iota
	altBit
	ctrlBit
)

// bindableExtendedKeys are the decoded keys a manager binding can name, as
// Bubble Tea reads their legacy form.
var bindableExtendedKeys = map[string]tea.KeyType{
	"S-Tab":   tea.KeyShiftTab,
	"C-Space": tea.KeyCtrlAt,
}

// BindableKey is the key a decoded extended name stands for, when a table can
// name it: Ctrl+Space arrives this way and is spelled ctrl+@.
func BindableKey(name string) (tea.KeyMsg, bool) {
	keyType, ok := bindableExtendedKeys[name]
	if !ok {
		return tea.KeyMsg{}, false
	}
	return tea.KeyMsg{Type: keyType}, true
}

// reachesLegacyPane reports whether tmux delivers name intact to a pane that
// never asked for extended keys. Alt alone arrives there as an ESC prefix on
// the bare key. tmux 3.1 to 3.5 turn any other modified key into the bare key,
// such as Enter for S-Enter, its name typed out, or nothing.
func reachesLegacyPane(name string) bool {
	key, alt := strings.CutPrefix(name, "M-")
	return alt && !strings.Contains(key, "-")
}

const teaPackage = "github.com/charmbracelet/bubbletea"

// ExtendedKey decodes unknown CSI key sequences that tmux can name.
func ExtendedKey(msg tea.Msg) tea.Msg {
	sequence, ok := unknownCSISequence(msg)
	if !ok {
		return msg
	}
	if key := decodeExtendedKey(sequence); key != nil {
		return key
	}
	return msg
}

// Bubble Tea keeps the message type unexported, so it is matched by name.
func unknownCSISequence(msg tea.Msg) ([]byte, bool) {
	msgType := reflect.TypeOf(msg)
	if msgType == nil || msgType.Name() != "unknownCSISequenceMsg" || msgType.PkgPath() != teaPackage {
		return nil, false
	}
	if msgType.Kind() != reflect.Slice || msgType.Elem().Kind() != reflect.Uint8 {
		return nil, false
	}
	return reflect.ValueOf(msg).Bytes(), true
}

// decodeExtendedKey reads CSI <code>;<mods> u or CSI 27;<mods>;<code> ~.
func decodeExtendedKey(sequence []byte) tea.Msg {
	body, ok := strings.CutPrefix(string(sequence), "\x1b[")
	if !ok {
		return nil
	}
	var codeField, modsField string
	if fields, ok := strings.CutSuffix(body, "u"); ok {
		codeField, modsField, ok = strings.Cut(fields, ";")
		if !ok {
			return nil
		}
	} else if fields, ok := strings.CutSuffix(body, "~"); ok {
		parts := strings.Split(fields, ";")
		if len(parts) != 3 || parts[0] != "27" {
			return nil
		}
		modsField, codeField = parts[1], parts[2]
	} else {
		return nil
	}
	code, ok := decimal(codeField)
	if !ok {
		return nil
	}
	mods, ok := decimal(modsField)
	if !ok {
		return nil
	}
	bits := mods - 1
	if bits <= 0 || bits&^(shiftBit|altBit|ctrlBit) != 0 {
		return nil
	}
	prefix := ""
	if bits&ctrlBit != 0 {
		prefix += "C-"
	}
	if bits&altBit != 0 {
		prefix += "M-"
	}
	if bits&shiftBit != 0 {
		prefix += "S-"
	}
	if key, ok := extendedKeyNames[code]; ok {
		return ExtendedKeyMsg{Name: prefix + key}
	}
	if bits&ctrlBit != 0 && code <= unicode.MaxRune && unicode.IsPrint(rune(code)) {
		return ExtendedKeyMsg{Name: prefix + string(rune(code)), control: rune(code), modifiers: bits}
	}
	return nil
}

func legacyCtrlKey(code rune) (tea.KeyType, bool) {
	switch {
	case code >= '@' && code <= '_', code >= 'a' && code <= 'z':
		// Bubble Tea's legacy control key types are the ASCII control bytes.
		return tea.KeyType(code & 0x1f), true
	case code == '?':
		return tea.KeyBackspace, true
	default:
		return 0, false
	}
}

func (msg ExtendedKeyMsg) legacyControlBytes() []byte {
	if msg.modifiers&shiftBit != 0 {
		return nil
	}
	key, ok := legacyCtrlKey(msg.control)
	if !ok {
		// tmux also collapses these chords to control bytes in legacy mode.
		switch msg.control {
		case '/', '-', '7':
			key = tea.KeyCtrlUnderscore
		case '2', '`':
			key = tea.KeyCtrlAt
		case '3':
			key = tea.KeyEsc
		case '4':
			key = tea.KeyCtrlBackslash
		case '5':
			key = tea.KeyCtrlCloseBracket
		case '6':
			key = tea.KeyCtrlCaret
		case '8':
			key = tea.KeyBackspace
		default:
			return nil
		}
	}
	if key == tea.KeyEnter {
		// A legacy CR would submit the agent's prompt.
		return nil
	}
	if msg.modifiers&altBit != 0 {
		return []byte{0x1b, byte(key)}
	}
	return []byte{byte(key)}
}

func decimal(field string) (int, bool) {
	if field == "" || strings.Trim(field, "0123456789") != "" {
		return 0, false
	}
	value, err := strconv.Atoi(field)
	return value, err == nil
}
