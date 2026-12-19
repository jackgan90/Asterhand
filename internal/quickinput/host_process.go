package quickinput

import (
	"io"
	"time"
)

const hostStartTimeout = 15 * time.Second
const hostStopTimeout = 12 * time.Second

// HostLauncher and ActivationBroker are intentionally narrow platform seams.
// Handle types, privilege mechanisms, and browser engines stay in platform code.
type hostLauncher func() (hostProcess, error)

type hostProcess interface {
	Input() io.WriteCloser
	Output() io.ReadCloser
	Exited() <-chan struct{}
	Stop() error
	GrantForeground() error
}

type activationIntent interface{ valid() bool }

type quickActivation struct{ activationIntent }
type approvalActivation struct{ activationIntent }
type workspaceActivation struct {
	activationIntent
	unread bool
}

func applyActivation(intent activationIntent, surface Surface) {
	if intent != nil && intent.valid() && surface != nil {
		if nav, ok := intent.(workspaceActivation); ok {
			if target, ok := surface.(interface{ OpenWorkspace(bool) }); ok {
				target.OpenWorkspace(nav.unread)
				return
			}
		}
		if _, review := intent.(approvalActivation); review {
			if target, ok := surface.(interface{ ReviewApprovals() }); ok {
				target.ReviewApprovals()
			}
			return
		}
		if _, quick := intent.(quickActivation); quick {
			if target, ok := surface.(interface{ OpenQuickInput() }); ok {
				target.OpenQuickInput()
				return
			}
		}
		surface.Toggle()
	}
}
