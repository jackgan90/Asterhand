package quickinput

import (
	"errors"

	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/operations"
)

// All registration calls run under Controller.op. Compare desired bindings
// even when the other shortcut is temporarily unavailable. During startup
// the previously installed Quick Input binding has priority.
func hotkeyConflict() error {
	return statusError(409, "err.quickinput.hotkey_collision")
}

func (c *Controller) inputConflicts(binding Binding) bool {
	other := c.capture.status.Desired
	return c.capture.status.HotkeyAvailable && !c.capture.invalid && other.Enabled && other.Binding.Equal(binding)
}

func (c *Controller) captureConflicts(binding Binding) bool {
	other := c.status.Desired
	return !c.invalid && other.Enabled && other.Binding.Equal(binding)
}

func (c *Controller) registerInput(binding Binding) (int, error) {
	if c.capture.active != 0 && c.capture.status.Desired.Binding.Equal(binding) {
		return 0, hotkeyConflict()
	}
	return c.registrar.Register(binding)
}

func (c *Controller) registerCapture(binding Binding) (int, error) {
	if c.captureConflicts(binding) {
		return 0, hotkeyConflict()
	}
	return c.registrar.Register(binding)
}

func (c *Controller) startCaptureHotkey() {
	if c.isStopping() || !c.capture.status.HotkeyAvailable || c.capture.invalid || c.capture.active != 0 {
		return
	}
	next := c.capture.status.Desired
	id := 0
	if next.Enabled {
		var err error
		id, err = c.registerCapture(next.Binding)
		if err != nil {
			c.captureRegistrationFailed(err)
			return
		}
	}
	if c.isStopping() {
		if id != 0 {
			c.retireHotkey(id, true)
		}
		return
	}
	c.publishCapture(next, id, nil)
}

func (c *Controller) captureRegistrationFailed(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	st := &c.capture.status
	st.ErrorKey, st.ErrorArgs, _ = i18n.ErrorDetails(err)
	st.Registration = "unavailable"
	var native *RegistrationError
	var business *Error
	if errors.As(err, &native) && native.Code == "conflict" || errors.As(err, &business) && business.Status == 409 {
		st.Registration = "conflict"
	}
	st.ErrorCode = st.Registration
}

func (c *Controller) publishCapture(next CapturePreferences, candidate int, identity *operations.Identity) {
	c.mu.Lock()
	st := &c.capture.status
	old := c.capture.active
	if st.Desired.Revision != next.Revision {
		st.LastOperation = ""
		if identity != nil && identity.Actor == "human:web" {
			st.LastOperation = identity.ID
		}
	}
	st.Desired = next
	if !next.Enabled || c.trayOnly {
		c.capture.active = 0
		st.Effective = nil
		st.Registration = "disabled"
	} else if candidate != 0 {
		c.capture.active = candidate
		binding := next.Binding
		st.Effective = &binding
		st.Registration = "registered"
	}
	if st.Registration == "registered" || st.Registration == "disabled" {
		st.ErrorCode, st.ErrorKey, st.ErrorArgs = "", "", nil
	}
	c.mu.Unlock()
	if old != 0 && old != c.capture.active {
		c.retireHotkey(old, true)
	}
	if !next.Enabled && candidate != 0 {
		c.retireHotkey(candidate, true)
	}
}
