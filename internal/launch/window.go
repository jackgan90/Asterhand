package launch

import (
	"context"
	"flag"
	"time"

	"github.com/jackgan90/Asterhand/internal/activation"
	"github.com/jackgan90/Asterhand/internal/i18n"
)

// WindowMode controls presentation only. It does not enable or disable the
// node's desktop features or affect local browser and automation services.
type WindowMode uint8

const (
	Silent WindowMode = iota
	ManagementWindow
	BrowserWindow
)

type WindowFlags struct {
	browser bool
	silent  bool
}

func (w *WindowFlags) Register(flags *flag.FlagSet) {
	loc := i18n.Effective()
	flags.BoolVar(&w.browser, "browser", false, i18n.T(loc, "desktop.cli.flag.browser"))
	for _, name := range []string{"no-window", "no-browser"} {
		flags.BoolVar(&w.silent, name, false, i18n.T(loc, "desktop.launcher.flag.no_browser"))
	}
}

func (w WindowFlags) Mode(open bool) (WindowMode, error) {
	switch {
	case w.browser && w.silent:
		return Silent, i18n.Err("err.launch.conflicting_window_options")
	case w.browser:
		return BrowserWindow, nil
	case open && !w.silent:
		return ManagementWindow, nil
	default:
		return Silent, nil
	}
}

// OpenExisting never initializes a home or starts a node. Silent is the status
// probe: like management activation it never reads a browser login token.
func OpenExisting(home string, mode WindowMode) error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	node, err := existingNode(ctx, home)
	if err != nil {
		return err
	}
	return defaultRunner().present(home, node, mode)
}

func (r runner) present(home string, node runningNode, mode WindowMode) error {
	switch mode {
	case Silent:
		return nil
	case BrowserWindow:
		address, err := node.loginURL(home)
		if err != nil {
			return err
		}
		if err := r.browser(address); err != nil {
			// A shell error can echo its entire argument, including the token.
			return i18n.Err("err.launch.browser_open_failed")
		}
		return nil
	case ManagementWindow:
		if !node.headless && r.activate(home, activation.Target{}) == nil {
			return nil
		}
		return i18n.Err("err.management.unavailable")
	default:
		return i18n.Err("err.launch.conflicting_window_options")
	}
}
