//go:build windows

package shellopen

import (
	"testing"

	"github.com/jackgan90/Asterhand/internal/i18n"
	"golang.org/x/sys/windows"
)

func TestOpenRejectsNULCharacter(t *testing.T) {
	err := Open("http://127.0.0.1/\x00bad")
	key, _, ok := i18n.ErrorDetails(err)
	if !ok || key != "err.desktop.open_invalid_chars" {
		t.Fatalf("expected err.desktop.open_invalid_chars, got key=%q err=%v", key, err)
	}
}

func TestTextPointerReplacesNUL(t *testing.T) {
	ptr := textPointer("a\x00b")
	got := windows.UTF16PtrToString(ptr)
	if got != "a\uFFFDb" {
		t.Fatalf("expected NUL to be replaced with U+FFFD, got %q", got)
	}
}
