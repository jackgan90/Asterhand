package app

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/model"
)

var errNodeStopping = errors.New("node stopping")

// shutdownCoordinator owns node stop admission and lifetime lifecycle state.
// Strict lock order (W4A-01):
//
//	shutdownCoordinator.mu -> {probeCoordinator.mu, batchTracker.mu, requestGate.mu,
//	                           Commands.BeginStop -> Chat.BeginStop -> Workers.BeginStop}
//
// Orthogonal state components (webSessionStore, probeCoordinator,
// commandPickerState, batchTracker) hold private leaf mutexes and never acquire
// shutdownCoordinator.mu, preserving atomic stop admission with zero deadlock risk.
type shutdownCoordinator struct {
	mu        sync.Mutex
	stopping  bool
	requests  requestGate
	wg        sync.WaitGroup
	cancel    context.CancelFunc
	done      <-chan struct{}
	ctx       context.Context
	closeOnce sync.Once
	closeErr  error
}

func (s *shutdownCoordinator) Begin(ctx context.Context) context.Context {
	child, cancel := context.WithCancel(ctx)
	s.mu.Lock()
	s.ctx = child
	s.cancel = cancel
	s.done = child.Done()
	s.mu.Unlock()
	return child
}

func (s *shutdownCoordinator) Done() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.done
}

func (s *shutdownCoordinator) WrapHTTP(next http.HandlerFunc) http.HandlerFunc {
	return s.requests.wrap(next)
}

func (s *shutdownCoordinator) Stopping() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stopping
}

func (s *shutdownCoordinator) LifetimeContext() (context.Context, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ctx, s.stopping
}

// Admit runs fn while holding the shutdown admission lock, failing with
// errNodeStopping if shutdown has already begun.
func (s *shutdownCoordinator) Admit(fn func() error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopping {
		return errNodeStopping
	}
	return fn()
}

// TryGo atomically checks shutdown admission, increments the WaitGroup, and
// starts fn with the node's lifetime context.
func (s *shutdownCoordinator) TryGo(fn func(context.Context)) bool {
	s.mu.Lock()
	if s.stopping {
		s.mu.Unlock()
		return false
	}
	baseCtx := s.ctx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	s.wg.Add(1)
	s.mu.Unlock()
	go func() {
		defer s.wg.Done()
		fn(baseCtx)
	}()
	return true
}

func (s *shutdownCoordinator) Add(delta int) { s.wg.Add(delta) }
func (s *shutdownCoordinator) DoneTask()     { s.wg.Done() }
func (s *shutdownCoordinator) WaitAll() {
	s.requests.wg.Wait()
	s.wg.Wait()
}

func (s *shutdownCoordinator) CloseOnce(fn func() error) error {
	s.closeOnce.Do(func() { s.closeErr = fn() })
	return s.closeErr
}

// RequestStop atomically checks active work and subsystem stop chains under
// s.mu, closes HTTP admission, and invokes post-lock shutdown callbacks.
func (s *shutdownCoordinator) RequestStop(confirmed bool, hasActiveWork func() bool, stopSubsystems func() bool, onStopped func()) bool {
	s.mu.Lock()
	if s.stopping {
		s.mu.Unlock()
		return true
	}
	if (!confirmed && hasActiveWork()) || !stopSubsystems() {
		s.mu.Unlock()
		return false
	}
	s.stopping = true
	s.requests.stop()
	cancel := s.cancel
	s.mu.Unlock()
	if onStopped != nil {
		onStopped()
	}
	if cancel != nil {
		cancel()
	}
	return true
}

// webSessionStore isolates local Web UI login sessions under a private leaf lock.
type webSessionStore struct {
	mu       sync.Mutex
	sessions map[string]session
}

func (w *webSessionStore) Create(ttl time.Duration) (string, session) {
	id := model.ID()
	now := time.Now()
	s := session{expires: now.Add(ttl), csrf: model.ID()}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.sessions == nil {
		w.sessions = make(map[string]session)
	}
	for k, v := range w.sessions {
		if now.After(v.expires) {
			delete(w.sessions, k)
		}
	}
	w.sessions[id] = s
	return id, s
}

func (w *webSessionStore) Validate(id string) (session, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	s, ok := w.sessions[id]
	return s, ok && time.Now().Before(s.expires)
}

// probeCoordinator isolates model/tool diagnostic state and one-time probe
// callback tokens under a private leaf lock.
type probeCoordinator struct {
	mu      sync.Mutex
	tokens  map[string]bool
	running bool
	status  string
	errText string
	errKey  string
	errArgs map[string]string
}

func (p *probeCoordinator) IsRunning() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.running
}

func (p *probeCoordinator) Snapshot(locale string, persistedStatus func() string) map[string]any {
	p.mu.Lock()
	state, detail := p.status, p.errText
	if state == "" {
		state = "not_run"
	}
	key, args := p.errKey, i18n.CloneArgs(p.errArgs)
	running := p.running
	p.mu.Unlock()

	if !running && state != "failed" && persistedStatus != nil {
		state, detail, key, args = persistedStatus(), "", "", nil
	}
	if key != "" {
		detail = i18n.LocalizeMessage(locale, key, args, detail)
	}
	return map[string]any{"state": state, "error": detail, "message_key": key, "message_args": args}
}

func (p *probeCoordinator) Begin(token string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.running {
		return false
	}
	if p.tokens == nil {
		p.tokens = make(map[string]bool)
	}
	p.running, p.status, p.errText, p.errKey, p.errArgs = true, "running", "", "", nil
	p.tokens[token] = false
	return true
}

func (p *probeCoordinator) RecordProbeCall(token string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, ok := p.tokens[token]; !ok {
		return false
	}
	p.tokens[token] = true
	return true
}

func (p *probeCoordinator) ConsumeToken(token string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	called := p.tokens[token]
	delete(p.tokens, token)
	return called
}

func (p *probeCoordinator) Complete(err error) (status, key string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.running, p.status, p.errText, p.errKey, p.errArgs = false, "passed", "", "", nil
	if err != nil {
		p.status = "failed"
		p.errText, p.errKey, p.errArgs = i18n.LocalizeError(i18n.Effective(), err)
	}
	return p.status, p.errKey
}

func (p *probeCoordinator) Reset(status string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.status, p.errText, p.errKey, p.errArgs = status, "", "", nil
}

// Test hooks for package-internal unit tests.
func (p *probeCoordinator) setRunningForTest(running bool) {
	p.mu.Lock()
	p.running = running
	p.mu.Unlock()
}

func (p *probeCoordinator) setStatusForTest(status, errText string) {
	p.mu.Lock()
	p.status, p.errText, p.errKey, p.errArgs = status, errText, "", nil
	p.mu.Unlock()
}

func (p *probeCoordinator) registerTokenForTest(token string) {
	p.mu.Lock()
	if p.tokens == nil {
		p.tokens = make(map[string]bool)
	}
	p.tokens[token] = false
	p.mu.Unlock()
}

func (p *probeCoordinator) tokenCalledForTest(token string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.tokens[token]
}

// commandPickerState serializes local script file-picker dialogs under a private leaf lock.
type commandPickerState struct {
	mu         sync.Mutex
	picking    bool
	pickScript func(context.Context) (string, error)
}

func (c *commandPickerState) TryAcquire() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.picking {
		return false
	}
	c.picking = true
	return true
}

func (c *commandPickerState) Release() {
	c.mu.Lock()
	c.picking = false
	c.mu.Unlock()
}

func (c *commandPickerState) IsPicking() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.picking
}

func (c *commandPickerState) Picker() func(context.Context) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.pickScript
}

func (c *commandPickerState) SetPicker(fn func(context.Context) (string, error)) {
	c.mu.Lock()
	c.pickScript = fn
	c.mu.Unlock()
}

// batchTracker tracks in-flight automation write batches under a private leaf lock.
type batchTracker struct {
	mu      sync.Mutex
	running int
}

func (b *batchTracker) Inc() {
	b.mu.Lock()
	b.running++
	b.mu.Unlock()
}

func (b *batchTracker) Dec() {
	b.mu.Lock()
	b.running--
	b.mu.Unlock()
}

func (b *batchTracker) Active() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.running
}
