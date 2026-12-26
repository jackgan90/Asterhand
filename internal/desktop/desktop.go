// Package desktop contains the narrow OS boundary for the node's desktop UI.
// It owns no task state and never uses a remote control endpoint to stop a node.
package desktop

import (
	"github.com/jackgan90/Asterhand/internal/hotkey"
	"github.com/jackgan90/Asterhand/internal/i18n"
)

type State struct {
	Name     string
	Stopping bool
}

// InputStatus carries the narrow snapshot of desktop input state rendered by the tray.
type InputStatus struct {
	Supported       bool
	Enabled         bool
	EffectiveLocale string
	MenuLabel       string
	HasError        bool
}

// InputHost decouples the OS tray boundary from concrete quick-input implementations.
type InputHost interface {
	Attach(registrar hotkey.Registrar)
	SetApprovalNotifier(notify func())
	OnHotkey(id int, combination ...uint32)
	Open() error
	OpenWorkspace(unread bool) error
	OpenApprovals() error
	InboxStatus() (int, uint64)
	InputStatus() InputStatus
}

type Options struct {
	State               func() State
	OpenWeb             func() error
	LogDirectory        string
	Stop                func(confirmed bool) bool
	CleanupDone         <-chan struct{}
	Input               InputHost
	HasPendingApprovals func() bool
}

func (o Options) locale() string {
	if o.Input != nil {
		if loc := o.Input.InputStatus().EffectiveLocale; i18n.ValidLocale(loc) {
			return loc
		}
	}
	return i18n.Effective()
}

func (s State) textFor(locale string) string {
	if s.Stopping {
		return i18n.T(locale, "desktop.state.stopping")
	}
	return i18n.T(locale, "desktop.state.running")
}

func (s State) text() string {
	return s.textFor(i18n.Effective())
}
