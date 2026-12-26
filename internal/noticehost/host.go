// Package noticehost owns the isolated desktop notification and worker
// interaction popup host, using internal/notifications/wire without importing
// the parent notifications service.
package noticehost

import (
	"context"
	"io"
	"sync"
	"time"

	"github.com/jackgan90/Asterhand/internal/buildinfo"
	"github.com/jackgan90/Asterhand/internal/model"
	notifwire "github.com/jackgan90/Asterhand/internal/notifications/wire"
	"github.com/jackgan90/Asterhand/internal/quickinput/hostipc"
)

// Process is the narrow child-process seam injected by the parent host launcher.
type Process interface {
	Input() io.WriteCloser
	Output() io.ReadCloser
	Exited() <-chan struct{}
	Stop() error
	GrantForeground() error
}

// Host serializes notification host process generations. Retiring a process
// completes before a replacement can be started, including after an
// initialization timeout. It implements notifications.Presenter via
// notifications/wire type aliases without importing internal/notifications.
type Host struct {
	mu      sync.Mutex
	home    string
	launch  func() (Process, error)
	process Process
	session string
	ready   chan struct{}
	failed  chan struct{}
	out     chan hostipc.Message
	events  chan notifwire.Event
	closed  bool
	workers sync.WaitGroup
}

// NewHost builds a notification Host with an injected child-process launcher.
func NewHost(home string, launch func() (Process, error)) *Host {
	return &Host{home: home, launch: launch, events: make(chan notifwire.Event, 32)}
}

// ActiveProcess returns the current child Process, if any (used by process
// recovery integration tests).
func (h *Host) ActiveProcess() Process {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.process
}

func (h *Host) Events() <-chan notifwire.Event { return h.events }

func (h *Host) Apply(ctx context.Context, snapshot notifwire.Snapshot) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return hostipc.ErrProtocol
	}
	if h.process != nil {
		select {
		case <-h.failed:
			if err := h.retire(); err != nil {
				return err
			}
		default:
		}
	}
	if h.process == nil {
		p, err := h.launch()
		if err != nil {
			return err
		}
		h.process = p
		h.session = model.ID()
		h.ready = make(chan struct{})
		h.failed = make(chan struct{})
		h.out = make(chan hostipc.Message, 8)
		failed := h.failed
		var once sync.Once
		fail := func() {
			once.Do(func() {
				close(failed)
				select {
				case h.events <- notifwire.Event{Kind: "disconnected"}:
				default:
				}
			})
		}
		h.workers.Add(2)
		go h.write(p, h.session, h.out, failed, fail)
		go h.read(p, h.session, h.ready, failed, fail)
		h.out <- hostipc.Message{
			Kind: hostipc.Initialize, Home: h.home, Theme: snapshot.Theme, Locale: snapshot.Locale,
			Epoch: 1, AppVersion: buildinfo.Version, Source: buildinfo.SourceDigest,
		}
	}
	select {
	case <-h.ready:
	case <-h.failed:
		_ = h.retire()
		return hostipc.ErrProtocol
	case <-ctx.Done():
		_ = h.retire()
		return ctx.Err()
	}
	select {
	case h.out <- hostipc.Message{Kind: hostipc.NotificationFrame, Notifications: &snapshot}:
		return nil
	case <-h.failed:
		return hostipc.ErrProtocol
	case <-ctx.Done():
		return ctx.Err()
	default:
		return hostipc.ErrProtocol
	}
}

func (h *Host) write(p Process, session string, out <-chan hostipc.Message, failed <-chan struct{}, fail func()) {
	defer h.workers.Done()
	defer fail()
	for {
		select {
		case <-p.Exited():
			return
		case <-failed:
			return
		case m := <-out:
			m.Version, m.Session = hostipc.Version, session
			if hostipc.Write(p.Input(), m, false) != nil {
				return
			}
		}
	}
}

func (h *Host) read(p Process, session string, ready chan struct{}, failed <-chan struct{}, fail func()) {
	defer h.workers.Done()
	defer fail()
	initialized := false
	for {
		m, err := hostipc.Read(p.Output(), true)
		if err != nil || m.Session != session {
			return
		}
		if m.Kind == hostipc.Ready && !initialized && m.AppVersion == buildinfo.Version && m.Source == buildinfo.SourceDigest {
			initialized = true
			close(ready)
			continue
		}
		if m.Kind != hostipc.NotificationEvent || !initialized {
			return
		}
		select {
		case h.events <- *m.Notification:
		case <-failed:
			return
		case <-p.Exited():
			return
		}
	}
}

func (h *Host) retire() error {
	if h.process == nil {
		return nil
	}
	err := h.process.Stop()
	if err == nil {
		h.workers.Wait()
		h.process = nil
		// No events from a retired generation may affect restored cards.
		for {
			select {
			case <-h.events:
			default:
				return nil
			}
		}
	}
	return err
}

func (h *Host) Close() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closed = true
	if h.process != nil {
		select {
		case h.out <- hostipc.Message{Kind: hostipc.Quit}:
		default:
		}
		select {
		case <-h.process.Exited():
		case <-time.After(time.Second):
		}
	}
	return h.retire()
}
