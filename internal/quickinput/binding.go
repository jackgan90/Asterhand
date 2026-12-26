// Package quickinput owns local desktop preferences and the bounded text surface.
// It has no task, executor, credential or peer state.
package quickinput

import "github.com/jackgan90/Asterhand/internal/hotkey"

type Binding = hotkey.Binding
type Registrar = hotkey.Registrar
type RegistrationError = hotkey.RegistrationError

func DefaultBinding() Binding { return hotkey.DefaultBinding() }
