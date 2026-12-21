package focus

import (
	"reflect"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

// ExtendedKeyMsg is a modified key Bubble Tea reads only as an unknown CSI
// sequence, such as Shift+Enter, spelled as a tmux key name.
type ExtendedKeyMsg struct {
	Name string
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

// ExtendedKey normalizes unknown CSI key sequences to their legacy KeyMsg
// when possible, or to an ExtendedKeyMsg when tmux can name the modified key.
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
	if bits == ctrlBit || bits == ctrlBit|altBit {
		if key, ok := legacyCtrlKey(code); ok {
			return tea.KeyMsg{Type: key, Alt: bits&altBit != 0}
		}
	}
	key, ok := extendedKeyNames[code]
	if !ok {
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
	return ExtendedKeyMsg{Name: prefix + key}
}

func legacyCtrlKey(code int) (tea.KeyType, bool) {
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

func decimal(field string) (int, bool) {
	if field == "" || strings.Trim(field, "0123456789") != "" {
		return 0, false
	}
	value, err := strconv.Atoi(field)
	return value, err == nil
}
