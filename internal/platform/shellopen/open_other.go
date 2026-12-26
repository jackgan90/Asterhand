//go:build !windows

// Package shellopen provides stateless OS shell opening and native diagnostic dialogs.
package shellopen

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
)

// Open passes the URL/path to the platform launcher without a shell interpreter.
func Open(target string) error {
	command := "xdg-open"
	if runtime.GOOS == "darwin" {
		command = "open"
	}
	return exec.Command(command, target).Start()
}

// Error writes a local diagnostic message to stderr on non-Windows platforms.
func Error(message, logDirectory string) {
	fmt.Fprintln(os.Stderr, message, logDirectory)
}
