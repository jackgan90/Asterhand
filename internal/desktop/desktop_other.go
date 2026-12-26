//go:build !windows

package desktop

import "github.com/jackgan90/Asterhand/internal/platform/shellopen"

type Tray struct{}

func Start(Options) (*Tray, error) { return &Tray{}, nil }
func (*Tray) Close()               {}

func Open(target string) error {
	return shellopen.Open(target)
}

func Error(message, logDirectory string) {
	shellopen.Error(message, logDirectory)
}
