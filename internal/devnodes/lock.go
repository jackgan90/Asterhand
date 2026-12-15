package devnodes

import (
	"context"
	"errors"
	"time"

	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/i18n"
)

var ErrGroupBusy = errors.New("development group lock busy")

// TryLockGroup takes the interprocess lock once, after the service mutex.
// Callers must release both before waiting, invoking callbacks or starting
// client processes. A failed acquisition must not publish any new state.
func TryLockGroup() (func(), error) {
	g := current.Load()
	if g == nil {
		return func() {}, nil
	}
	unlock, err := config.Lock(g.root)
	if config.IsLockBusy(err) {
		return nil, ErrGroupBusy
	}
	return unlock, err
}

// RetryGroup retries only a refused lock acquisition. Start each attempt
// with a fresh policy and workspace snapshot, without sleeping under a mutex.
func RetryGroup[T any](ctx context.Context, attempt func() (T, error)) (T, error) {
	if current.Load() == nil {
		return attempt()
	}
	end := time.Now().Add(3 * time.Second)
	delay := 10 * time.Millisecond
	for {
		result, err := attempt()
		if err != ErrGroupBusy {
			return result, err
		}
		if time.Now().After(end) {
			return result, i18n.Err("err.devnodes.group_lock")
		}
		select {
		case <-ctx.Done():
			return result, ctx.Err()
		case <-time.After(delay):
			delay = min(2*delay, 100*time.Millisecond)
		}
	}
}
