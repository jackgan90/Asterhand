package app

import (
	"net/http"
	"sync"

	"github.com/jackgan90/Asterhand/internal/i18n"
)

// requestGate closes admission before waiting. No handler may add background
// work after Wait returns, so database closure cannot race a late request.
type requestGate struct {
	mu      sync.Mutex
	stopped bool
	wg      sync.WaitGroup
}

func (g *requestGate) wrap(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		g.mu.Lock()
		if g.stopped {
			g.mu.Unlock()
			failLocale(w, requestLocaleFor(r, ""), http.StatusServiceUnavailable, i18n.Err("err.http.node_stopping_restart"))
			return
		}
		g.wg.Add(1)
		g.mu.Unlock()
		defer g.wg.Done()
		next(w, r)
	}
}

func (g *requestGate) stop() {
	g.mu.Lock()
	g.stopped = true
	g.mu.Unlock()
}

// RequestStop atomically checks for active work and closes admission. A tray
// caller first passes false, then asks the user and retries with true if busy.
// Web, signals and session shutdown already convey the user's intent to stop.
func (a *App) RequestStop(confirmed bool) bool {
	workersStop := func() bool {
		if a.Workers == nil {
			return true
		}
		return a.Workers.BeginStop(confirmed, func() bool { return true })
	}
	return a.shutdown.RequestStop(
		confirmed,
		func() bool { return a.probes.IsRunning() || a.batches.Active() > 0 },
		func() bool {
			return a.Commands.BeginStop(confirmed, func() bool {
				return a.Chat.BeginStop(confirmed, workersStop)
			})
		},
		func() {
			if a.Notifications != nil {
				a.Notifications.Stop()
			}
			a.Commands.BeginShutdown()
			if a.Input != nil {
				a.Input.BeginStop()
			}
		},
	)
}

func (a *App) Stopping() bool {
	return a.shutdown.Stopping()
}
