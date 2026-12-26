//go:build windows

package desktop

import (
	"strings"

	"github.com/jackgan90/Asterhand/internal/platform/shellopen"
	"golang.org/x/sys/windows"
)

var (
	user32     = windows.NewLazySystemDLL("user32.dll")
	shell32    = windows.NewLazySystemDLL("shell32.dll")
	messageBox = user32.NewProc("MessageBoxW")
)

func textPointer(s string) *uint16 {
	// Display text can contain model/user strings; NUL must not truncate them.
	p, _ := windows.UTF16PtrFromString(strings.ReplaceAll(s, "\x00", "\uFFFD"))
	return p
}

// Open passes the URL/path directly to the Shell, without a command interpreter.
func Open(target string) error {
	return shellopen.Open(target)
}

// Error shows a local diagnostic and optionally offers the log directory.
func Error(message, logDirectory string) {
	shellopen.Error(message, logDirectory)
}
