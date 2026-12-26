package hotkey

import (
	"testing"

	"github.com/jackgan90/Asterhand/internal/i18n"
)

func TestBindingNormalizationAndWindowsKeys(t *testing.T) {
	b, err := (Binding{Modifiers: []string{"ALT", "ctrl", "alt"}, Key: "KeyJ"}).Normalize()
	if err != nil || !b.Equal(DefaultBinding()) || b.String() != "Ctrl+Alt+J" {
		t.Fatalf("unexpected normalized binding: %+v err=%v", b, err)
	}
	mods, vk, err := b.WindowsKeys()
	if err != nil || mods != (0x4000|1|2) || vk != uint32('J') {
		t.Fatalf("unexpected windows keys: mods=%#x vk=%#x err=%v", mods, vk, err)
	}

	cases := []struct {
		binding Binding
		wantKey string
	}{
		{Binding{Modifiers: []string{"win"}, Key: "KeyJ"}, "err.quickinput.modifiers_only"},
		{Binding{Modifiers: []string{"shift"}, Key: "KeyJ"}, "err.quickinput.ctrl_or_alt_required"},
		{Binding{Modifiers: []string{"ctrl"}, Key: "F12"}, "err.quickinput.unsupported_key"},
		{Binding{Modifiers: []string{"ctrl"}, Key: "Semicolon"}, "err.quickinput.punctuation_unsupported"},
		{Binding{Modifiers: []string{"ctrl", "alt"}, Key: "Delete"}, "err.quickinput.reserved_combo"},
		{Binding{Modifiers: []string{"alt"}, Key: "Tab"}, "err.quickinput.reserved_combo"},
		{Binding{Modifiers: []string{"alt"}, Key: "F4"}, "err.quickinput.reserved_combo"},
	}
	for _, tc := range cases {
		_, err := tc.binding.Normalize()
		key, _, ok := i18n.ErrorDetails(err)
		if !ok || key != tc.wantKey {
			t.Errorf("%+v: want key %q, got key=%q err=%v", tc.binding, tc.wantKey, key, err)
		}
	}
}

func TestRegistrationErrorFormattingAndNilSafety(t *testing.T) {
	var nilErr *RegistrationError
	if nilErr.Error() != "" {
		t.Fatalf("expected empty string for nil RegistrationError")
	}
	if key, args := nilErr.I18nKey(); key != "" || args != nil {
		t.Fatalf("expected empty I18nKey for nil RegistrationError, got %q %v", key, args)
	}

	plain := &RegistrationError{Code: "conflict", Detail: "occupied"}
	if plain.Error() != "occupied" {
		t.Fatalf("unexpected plain detail: %q", plain.Error())
	}

	keyed := &RegistrationError{
		Code:   "conflict",
		Key:    "err.desktop.hotkey_register_failed",
		Args:   map[string]string{"binding": "Ctrl+Alt+J", "err": "busy"},
		Detail: "fallback",
	}
	key, args := keyed.I18nKey()
	if key != "err.desktop.hotkey_register_failed" || args["binding"] != "Ctrl+Alt+J" {
		t.Fatalf("unexpected keyed details: %q %v", key, args)
	}
	args["binding"] = "mutated"
	if keyed.Args["binding"] != "Ctrl+Alt+J" {
		t.Fatal("I18nKey did not clone Args")
	}
	if keyed.Error() == "" {
		t.Fatal("expected localized error string")
	}
}
