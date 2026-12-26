//go:build windows

package quickinput

import (
	"time"

	"github.com/jackgan90/Asterhand/internal/webviewhost"
)

type windowsActivation struct {
	window  uintptr
	input   uint32
	created time.Time
}

func lastInputTick() uint32 {
	return webviewhost.LastInputTick()
}

func activationInputState() (uintptr, uint32) {
	return webviewhost.ActivationInputState()
}

func captureActivation() activationIntent {
	window, input := activationInputState()
	return windowsActivation{window, input, time.Now()}
}

func (a windowsActivation) valid() bool {
	window, _, _ := webviewhost.User32DLL.NewProc("GetForegroundWindow").Call()
	if window != a.window || a.window == 0 || time.Since(a.created) > hostStartTimeout {
		return false
	}
	last := lastInputTick()
	// Modifier/key releases immediately after WM_HOTKEY are part of the same
	// gesture. Later input invalidates a delayed activation even in one window.
	return a.input != 0 && (last == a.input || uint32(last-a.input) <= 250)
}
