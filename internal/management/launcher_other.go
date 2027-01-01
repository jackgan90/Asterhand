//go:build !windows

package management

type platformLauncher struct{}

func (platformLauncher) Launch() (Host, error) { return nil, ErrDesktopUnavailable }
