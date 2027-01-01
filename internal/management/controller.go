// Package management owns the single management host for one node. It does
// not render or import the page and never handles browser login credentials.
package management

import (
	"crypto/rand"
	"encoding/json"
	"io"
	"runtime"
	"sync"

	"github.com/jackgan90/Asterhand/internal/activation"
	"github.com/jackgan90/Asterhand/internal/buildinfo"
	"github.com/jackgan90/Asterhand/internal/i18n"
	ipc "github.com/jackgan90/Asterhand/internal/managementipc"
	"github.com/jackgan90/Asterhand/internal/platform/privatedirs"
)

type State uint8

const (
	Stopped State = iota
	Starting
	Open
	Closing
)

var ErrDesktopUnavailable = i18n.Wrap("err.management.unavailable", nil, activation.ErrUnavailable)

// Host is a duplex private pipe and its owning process. Close waits for exit
// and drains the process tree before returning.
type Host interface {
	io.ReadWriteCloser
	GrantForeground()
}

type HostLauncher interface {
	Launch() (Host, error)
}

// Window owns per-page services for one verified host session. Handle is
// invoked by the pipe reader and must not wait for a business operation.
type Window interface {
	Handle(ipc.Message)
	Close()
}

type Options struct {
	Connect        func(page string, send func(ipc.Message) error) (Window, error)
	Home           string
	Instance       string
	ProtectedRoots []string
	Launcher       HostLauncher
	ScriptPath     func(string) (string, error)
}

type Controller struct {
	mu         sync.Mutex
	opts       Options
	appearance ipc.AppearanceInfo
	state      State
	epoch      uint64
	active     *session
	stopped    bool
}

type session struct {
	host     Host
	peer     *ipc.Peer
	target   activation.Target
	started  chan struct{}
	startErr error
	done     chan struct{}
	exitErr  error
	shutdown chan struct{}
	reader   sync.WaitGroup
}

func New(opts Options) *Controller {
	if opts.Launcher == nil {
		opts.Launcher = platformLauncher{}
	}
	opts.ProtectedRoots = privatedirs.SelectionRoots(opts.Home, opts.ProtectedRoots...)
	return &Controller{opts: opts, appearance: ipc.AppearanceInfo{Theme: "star", Locale: i18n.Effective()}}
}

func (c *Controller) State() State {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.state
}

// Open joins an outstanding launch. An ordinary focus request never erases a
// concurrent explicit deep link. A request during disposal waits for the job.
func (c *Controller) Open(target activation.Target) error {
	if !target.Valid() {
		return i18n.Wrap("err.management.protocol", nil, activation.ErrInvalidTarget)
	}
	for {
		c.mu.Lock()
		if c.stopped {
			c.mu.Unlock()
			return ErrDesktopUnavailable
		}
		s := c.active
		switch c.state {
		case Stopped:
			s = &session{started: make(chan struct{}), done: make(chan struct{}), shutdown: make(chan struct{}), target: target}
			c.active = s
			c.epoch++
			c.state = Starting
			go c.run(s, c.epoch)
		case Starting:
			if target.View != "" {
				s.target = target
			}
		case Open:
			err := s.activate(target)
			c.mu.Unlock()
			return err
		case Closing:
			c.mu.Unlock()
			<-s.done
			continue
		}
		c.mu.Unlock()
		<-s.started
		return s.startErr
	}
}

func (s *session) activate(target activation.Target) error {
	s.host.GrantForeground()
	data, _ := json.Marshal(target)
	if err := s.peer.Send(ipc.Message{Type: ipc.Activate, Payload: data}); err != nil {
		return i18n.Wrap("err.management.unavailable", nil, err)
	}
	return nil
}

func (c *Controller) Update(theme, locale, name string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.appearance = ipc.AppearanceInfo{Theme: theme, Locale: locale, Name: name}
	if c.state == Open {
		_ = c.active.peer.Send(ipc.Message{Type: ipc.Appearance, Payload: ipc.Body(c.appearance)})
	}
}

func (c *Controller) initialize() ipc.Initialization {
	c.mu.Lock()
	appearance := c.appearance
	c.mu.Unlock()
	return ipc.Initialization{
		PageInfo: ipc.PageInfo{AppearanceInfo: appearance, Version: buildinfo.Version, Source: buildinfo.SourceDigest,
			Instance: c.opts.Instance, Platform: runtime.GOOS,
			Chrome: ipc.Chrome{ControlsPosition: "right"}, Capabilities: []string{"files.pick", "commands.pick_script", "native_drag"}},
		Home: c.opts.Home, ProtectedRoots: c.opts.ProtectedRoots, Placement: loadPlacement(c.opts.Home),
	}
}

func (c *Controller) run(s *session, epoch uint64) {
	host, err := c.opts.Launcher.Launch()
	if err == nil {
		s.host = host
		s.peer = ipc.NewNode(host, host, rand.Text(), epoch)
		init := c.initialize()
		err = c.serve(s, init)
		c.mu.Lock()
		c.state = Closing
		c.mu.Unlock()
		s.peer.Close()
		s.exitErr = host.Close()
		s.reader.Wait()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	select {
	case <-s.started:
	default:
		if err == nil {
			err = ErrDesktopUnavailable
		}
		if _, _, ok := i18n.ErrorDetails(err); !ok {
			err = i18n.Wrap("err.management.unavailable", nil, err)
		}
		s.startErr = err
		close(s.started)
	}
	c.active = nil
	c.state = Stopped
	close(s.done)
}

// Close is permanent node shutdown, independent of the page's close guard.
func (c *Controller) Close() error {
	c.mu.Lock()
	s := c.active
	if !c.stopped {
		c.stopped = true
		if s != nil {
			c.state = Closing
			close(s.shutdown)
		}
	}
	c.mu.Unlock()
	if s == nil {
		return nil
	}
	<-s.done
	if s.exitErr != nil {
		return i18n.Wrap("err.management.shutdown", nil, s.exitErr)
	}
	return nil
}
