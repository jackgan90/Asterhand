// Package notifications owns transient completion reminders, independently of
// operating systems, window lifetimes and command execution.
package notifications

import (
	"context"
	"time"

	"github.com/jackgan90/Asterhand/internal/notifications/wire"
)

const (
	MaxVisible      = wire.MaxVisible
	MaxPending      = 100
	DefaultDuration = 3 * time.Second
	MaxAge          = 5 * time.Minute
	AdmissionGap    = 300 * time.Millisecond
)

type (
	Completion        = wire.Completion
	Card              = wire.Card
	WorkerOption      = wire.WorkerOption
	WorkerQuestion    = wire.WorkerQuestion
	WorkerInteraction = wire.WorkerInteraction
	WorkerActionEvent = wire.WorkerActionEvent
	Snapshot          = wire.Snapshot
	Event             = wire.Event
)

// Presenter applies idempotent snapshots and emits acknowledgements/intent.
// It must bound its own IPC and native resources. It never launches commands.
type Presenter interface {
	Apply(context.Context, Snapshot) error
	Events() <-chan Event
	Close() error
}

type Status struct {
	State   string `json:"state"`
	Pending int    `json:"pending"`
	Visible int    `json:"visible"`
}
