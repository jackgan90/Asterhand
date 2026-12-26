// Package hotkey defines platform-agnostic keyboard shortcut bindings,
// registration interfaces, and structured registration errors.
package hotkey

import (
	"fmt"
	"strings"

	"github.com/jackgan90/Asterhand/internal/i18n"
)

type Binding struct {
	Modifiers []string `json:"modifiers"`
	Key       string   `json:"key"`
}

type Registrar interface {
	Register(Binding) (int, error)
	Unregister(int) error
}

type RegistrationError struct {
	Code   string
	Detail string
	Key    string
	Args   map[string]string
}

func (e *RegistrationError) Error() string {
	if e == nil {
		return ""
	}
	if e.Key != "" {
		return i18n.LocalizeMessage(i18n.Effective(), e.Key, e.Args, e.Detail)
	}
	return e.Detail
}

func (e *RegistrationError) I18nKey() (string, map[string]string) {
	if e == nil {
		return "", nil
	}
	return e.Key, i18n.CloneArgs(e.Args)
}

func DefaultBinding() Binding { return Binding{[]string{"ctrl", "alt"}, "KeyJ"} }

func (b Binding) Normalize() (Binding, error) {
	seen := map[string]bool{}
	for _, modifier := range b.Modifiers {
		m := strings.ToLower(strings.TrimSpace(modifier))
		if m != "ctrl" && m != "alt" && m != "shift" {
			return Binding{}, i18n.Err("err.quickinput.modifiers_only")
		}
		seen[m] = true
	}
	if !seen["ctrl"] && !seen["alt"] {
		return Binding{}, i18n.Err("err.quickinput.ctrl_or_alt_required")
	}
	result := Binding{Modifiers: []string{}, Key: b.Key}
	for _, m := range []string{"ctrl", "alt", "shift"} {
		if seen[m] {
			result.Modifiers = append(result.Modifiers, m)
		}
	}
	if _, ok := keyCodes[b.Key]; !ok {
		return Binding{}, i18n.Err("err.quickinput.unsupported_key")
	}
	if _, punctuation := keyLabels[b.Key]; punctuation {
		return Binding{}, i18n.Err("err.quickinput.punctuation_unsupported")
	}
	if (seen["ctrl"] && seen["alt"] && b.Key == "Delete") || (seen["alt"] && b.Key == "Tab") || (seen["alt"] && b.Key == "F4") {
		return Binding{}, i18n.Err("err.quickinput.reserved_combo")
	}
	return result, nil
}

func (b Binding) String() string {
	parts := make([]string, 0, len(b.Modifiers)+1)
	for _, m := range b.Modifiers {
		parts = append(parts, map[string]string{"ctrl": "Ctrl", "alt": "Alt", "shift": "Shift"}[m])
	}
	key := strings.TrimPrefix(strings.TrimPrefix(b.Key, "Key"), "Digit")
	if label, ok := keyLabels[b.Key]; ok {
		key = label
	}
	return strings.Join(append(parts, key), "+")
}

func (b Binding) Equal(other Binding) bool {
	return b.Key == other.Key && strings.Join(b.Modifiers, "+") == strings.Join(other.Modifiers, "+")
}

var keyLabels = map[string]string{"Semicolon": ";", "Quote": "'", "BracketLeft": "[", "BracketRight": "]", "Backquote": "`", "Backslash": "\\", "Slash": "/", "Comma": ",", "Period": ".", "Minus": "-", "Equal": "="}
var keyCodes = func() map[string]uint32 {
	keys := map[string]uint32{"Space": 0x20, "Tab": 9, "Enter": 13, "Pause": 0x13, "Insert": 0x2d, "Delete": 0x2e, "Home": 0x24, "End": 0x23, "PageUp": 0x21, "PageDown": 0x22,
		"Semicolon": 0xba, "Equal": 0xbb, "Comma": 0xbc, "Minus": 0xbd, "Period": 0xbe, "Slash": 0xbf, "Backquote": 0xc0, "BracketLeft": 0xdb, "Backslash": 0xdc, "BracketRight": 0xdd, "Quote": 0xde}
	for c := 'A'; c <= 'Z'; c++ {
		keys["Key"+string(c)] = uint32(c)
	}
	for c := '0'; c <= '9'; c++ {
		keys["Digit"+string(c)] = uint32(c)
	}
	for i := 1; i <= 11; i++ {
		keys[fmt.Sprintf("F%d", i)] = uint32(0x6f + i)
	}
	return keys
}()

func (b Binding) WindowsKeys() (uint32, uint32, error) {
	normal, err := b.Normalize()
	if err != nil {
		return 0, 0, err
	}
	var modifiers uint32
	for _, m := range normal.Modifiers {
		modifiers |= map[string]uint32{"alt": 1, "ctrl": 2, "shift": 4}[m]
	}
	return modifiers | 0x4000, keyCodes[normal.Key], nil
}
