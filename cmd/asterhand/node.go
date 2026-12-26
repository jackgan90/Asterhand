package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/jackgan90/Asterhand/internal/app"
	"github.com/jackgan90/Asterhand/internal/buildinfo"
	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/desktop"
	"github.com/jackgan90/Asterhand/internal/devnodes"
	"github.com/jackgan90/Asterhand/internal/hotkey"
	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/launch"
	"github.com/jackgan90/Asterhand/internal/quickinput"
)

func runNode(c *config.Manager, open bool) error {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	a, err := app.New(c, nil)
	if err != nil {
		return err
	}
	if _, err = a.Start(ctx); err != nil {
		a.Close()
		return err
	}
	instance, development := devnodes.Current()
	if development && a.PeerAddress() != instance.Peer {
		a.Close()
		return i18n.Err("err.devnodes.listen_failed")
	}
	cleanupDone := make(chan struct{})
	if !instance.Headless {
		tray, err := startTray(c, a, cleanupDone)
		if err != nil {
			a.Close()
			return err
		}
		defer tray.Close()
	}
	defer close(cleanupDone)
	// Stale metadata remains on abnormal exit and is verified against the live
	// process and node identity by the launcher before it is ever reused.
	runtimePath := filepath.Join(c.Home, "runtime.json")
	metadata := map[string]any{"address": a.Address(), "pid": os.Getpid()}
	if development {
		metadata["development"] = instance.Name
		metadata["headless"] = instance.Headless
	}
	record, _ := json.Marshal(metadata)
	if err = config.AtomicFile(runtimePath, record, 0600); err != nil {
		a.Close()
		return err
	}
	defer os.Remove(runtimePath)
	fmt.Println(i18n.T(i18n.Effective(), "desktop.cli.startup_banner", map[string]string{"version": buildinfo.Version, "address": a.Address(), "home": c.Home}))
	if open {
		address, openErr := launch.ExistingURL(c.Home)
		if openErr == nil {
			openErr = openBrowser(address)
		}
		if openErr != nil {
			fmt.Fprintln(os.Stderr, i18n.T(i18n.Effective(), "desktop.cli.browser_open_failed", map[string]string{"err": openErr.Error()}))
		}
	}
	select {
	case <-ctx.Done():
	case <-a.Done():
	}
	return a.Close()
}

func startTray(c *config.Manager, a *app.App, cleanupDone chan struct{}) (*desktop.Tray, error) {
	return desktop.Start(desktop.Options{
		State: func() desktop.State {
			cfg := c.Get()
			name := cfg.Name
			if cfg.NameDefault {
				loc := i18n.Effective()
				if a.Input != nil {
					if eff := a.Input.Status().EffectiveLocale; i18n.ValidLocale(eff) {
						loc = eff
					}
				}
				name = i18n.T(loc, "common.default_node_name")
			}
			return desktop.State{Name: name, Stopping: a.Stopping()}
		},
		OpenWeb: func() error {
			address, err := launch.ExistingURL(c.Home)
			if err != nil {
				return err
			}
			return openBrowser(address)
		},
		LogDirectory:        c.Home,
		Stop:                a.RequestStop,
		CleanupDone:         cleanupDone,
		Input:               adaptDesktopInput(a.Input),
		HasPendingApprovals: a.HasPendingApprovals,
	})
}

type desktopInputAdapter struct {
	controller *quickinput.Controller
}

func adaptDesktopInput(c *quickinput.Controller) desktop.InputHost {
	if c == nil {
		return nil
	}
	return desktopInputAdapter{controller: c}
}

func (a desktopInputAdapter) Attach(registrar hotkey.Registrar) {
	a.controller.Attach(registrar, quickinput.NativeFactory(a.controller))
}

func (a desktopInputAdapter) SetApprovalNotifier(notify func()) {
	a.controller.SetApprovalNotifier(notify)
}

func (a desktopInputAdapter) OnHotkey(id int, combination ...uint32) {
	a.controller.OnHotkey(id, combination...)
}

func (a desktopInputAdapter) Open() error {
	return a.controller.Open()
}

func (a desktopInputAdapter) OpenWorkspace(unread bool) error {
	return a.controller.OpenWorkspace(unread)
}

func (a desktopInputAdapter) OpenApprovals() error {
	return a.controller.OpenApprovals()
}

func (a desktopInputAdapter) InboxStatus() (int, uint64) {
	return a.controller.InboxStatus()
}

func (a desktopInputAdapter) InputStatus() desktop.InputStatus {
	st := a.controller.Status()
	return desktop.InputStatus{
		Supported:       st.Supported,
		Enabled:         st.Desired.Enabled,
		EffectiveLocale: st.EffectiveLocale,
		MenuLabel:       st.MenuLabel(),
		HasError:        st.Error != "",
	}
}
