package launch

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/jackgan90/Asterhand/internal/i18n"
)

const (
	autoStartOpTTL = 10 * time.Minute
	autoStartOpCap = 256
)

// AutoStartStatus represents the live OS login auto-start state for this node.
type AutoStartStatus struct {
	Supported     bool              `json:"supported"`
	Available     bool              `json:"available"`
	Enabled       bool              `json:"enabled"`
	Conflict      bool              `json:"conflict"`
	DisabledByOS  bool              `json:"disabled_by_os"`
	Mechanism     string            `json:"mechanism,omitempty"`
	Reason        string            `json:"reason,omitempty"`
	Message       string            `json:"message,omitempty"`
	MessageKey    string            `json:"message_key,omitempty"`
	MessageArgs   map[string]string `json:"message_args,omitempty"`
	LastOperation string            `json:"last_operation,omitempty"`
}

// Localize translates Message using MessageKey and MessageArgs for locale.
func (s AutoStartStatus) Localize(locale string) AutoStartStatus {
	s.MessageArgs = i18n.CloneArgs(s.MessageArgs)
	if s.MessageKey != "" {
		s.Message = i18n.LocalizeMessage(locale, s.MessageKey, s.MessageArgs, s.Message)
	}
	return s
}

// AutoStartChange requests enabling or disabling login auto-start idempotently.
// Authorize, if set, is invoked under platform locks right before mutating OS state.
type AutoStartChange struct {
	Operation string       `json:"operation_id"`
	Enabled   bool         `json:"enabled"`
	Authorize func() error `json:"-"`
}

// AutoStartError captures a structured, localizable auto-start operation error.
type AutoStartError struct {
	Status  int
	Code    string
	Message string
	Key     string
	Args    map[string]string
	Partial bool
}

// NewAutoStartError constructs a localized AutoStartError.
func NewAutoStartError(status int, code, key string, args map[string]string) *AutoStartError {
	cloned := i18n.CloneArgs(args)
	return &AutoStartError{
		Status:  status,
		Code:    code,
		Key:     key,
		Args:    cloned,
		Message: i18n.LocalizeMessage(i18n.Effective(), key, cloned, ""),
	}
}

func (e *AutoStartError) Error() string {
	if e == nil {
		return ""
	}
	if e.Key != "" {
		return i18n.LocalizeMessage(i18n.Effective(), e.Key, e.Args, e.Message)
	}
	return e.Message
}

func (e *AutoStartError) I18nKey() (string, map[string]string) {
	if e == nil {
		return "", nil
	}
	return e.Key, i18n.CloneArgs(e.Args)
}

// AutoStartBackend defines the OS-specific seam for per-user login auto-start.
// Future macOS (LaunchAgent) and Linux (XDG autostart / systemd --user) implementations
// satisfy this interface behind build-tagged platform files without changing app, HTTP,
// automation, or Web contracts. Implementations should invoke authorize (when non-nil)
// after acquiring any OS synchronization locks and immediately before performing side effects.
type AutoStartBackend interface {
	Supported() bool
	Mechanism() string
	Inspect() AutoStartStatus
	Apply(ctx context.Context, enabled bool, authorize func() error) (AutoStartStatus, error)
}

type unsupportedAutoStartBackend struct{}

func (unsupportedAutoStartBackend) Supported() bool   { return false }
func (unsupportedAutoStartBackend) Mechanism() string { return "unsupported" }
func (unsupportedAutoStartBackend) Inspect() AutoStartStatus {
	return AutoStartStatus{Supported: false, Mechanism: "unsupported"}
}
func (unsupportedAutoStartBackend) Apply(context.Context, bool, func() error) (AutoStartStatus, error) {
	return AutoStartStatus{Supported: false, Mechanism: "unsupported"},
		NewAutoStartError(400, "unsupported", "err.launch.autostart_unsupported", nil)
}

type autoStartOpRecord struct {
	enabled bool
	status  AutoStartStatus
	err     error
	expires time.Time
}

// AutoStartManager serializes auto-start queries and idempotent mutations across
// Web HTTP handlers and automation operations using the injected platform backend.
type AutoStartManager struct {
	mu      sync.Mutex
	backend AutoStartBackend
	lastOp  string
	ops     map[string]autoStartOpRecord
}

// NewAutoStartManager creates a manager bound to the current platform backend.
func NewAutoStartManager(home string) *AutoStartManager {
	return NewAutoStartManagerWithBackend(newPlatformAutoStartBackend(home))
}

// NewAutoStartManagerWithBackend wraps a specific AutoStartBackend (or unsupported fallback).
func NewAutoStartManagerWithBackend(backend AutoStartBackend) *AutoStartManager {
	if backend == nil {
		backend = unsupportedAutoStartBackend{}
	}
	return &AutoStartManager{
		backend: backend,
		ops:     map[string]autoStartOpRecord{},
	}
}

// Status returns the current localized auto-start registration status.
func (m *AutoStartManager) Status() AutoStartStatus {
	if m == nil {
		return AutoStartStatus{Mechanism: "unsupported"}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.statusLocked().Localize(i18n.Effective())
}

func (m *AutoStartManager) statusLocked() AutoStartStatus {
	st := m.backend.Inspect()
	st.LastOperation = m.lastOp
	if st.Mechanism == "" {
		st.Mechanism = m.backend.Mechanism()
	}
	return st
}

// Set applies an idempotent auto-start state change through the platform backend.
func (m *AutoStartManager) Set(ctx context.Context, change AutoStartChange) (AutoStartStatus, error) {
	if m == nil {
		return AutoStartStatus{Mechanism: "unsupported"},
			NewAutoStartError(400, "unsupported", "err.launch.autostart_unsupported", nil)
	}
	if !validShortcutOperationID(change.Operation) {
		return m.Status(), NewAutoStartError(400, "invalid_parameters", "err.quickinput.invalid_op_id", nil)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	if prev, ok := m.ops[change.Operation]; ok && now.Before(prev.expires) {
		if prev.enabled != change.Enabled {
			return m.statusLocked().Localize(i18n.Effective()),
				NewAutoStartError(409, "conflict", "err.quickinput.op_id_reused", nil)
		}
		if change.Authorize != nil {
			if authErr := change.Authorize(); authErr != nil {
				return m.statusLocked().Localize(i18n.Effective()), authErr
			}
		}
		return m.statusLocked().Localize(i18n.Effective()), prev.err
	}
	if !m.backend.Supported() {
		st := m.backend.Inspect()
		st.LastOperation = m.lastOp
		if st.Mechanism == "" {
			st.Mechanism = m.backend.Mechanism()
		}
		return st.Localize(i18n.Effective()),
			NewAutoStartError(400, "unsupported", "err.launch.autostart_unsupported", nil)
	}
	st, err := m.backend.Apply(ctx, change.Enabled, change.Authorize)
	if err == nil {
		m.lastOp = change.Operation
	}
	st.LastOperation = m.lastOp
	if st.Mechanism == "" {
		st.Mechanism = m.backend.Mechanism()
	}
	st = st.Localize(i18n.Effective())
	var ae *AutoStartError
	if err == nil || errors.As(err, &ae) {
		m.recordOpLocked(change.Operation, autoStartOpRecord{
			enabled: change.Enabled,
			status:  st,
			err:     err,
			expires: now.Add(autoStartOpTTL),
		}, now)
	}
	return st, err
}

func (m *AutoStartManager) recordOpLocked(id string, rec autoStartOpRecord, now time.Time) {
	for k, v := range m.ops {
		if !now.Before(v.expires) {
			delete(m.ops, k)
		}
	}
	if len(m.ops) >= autoStartOpCap {
		oldestKey := ""
		var oldestTime time.Time
		for k, v := range m.ops {
			if oldestKey == "" || v.expires.Before(oldestTime) {
				oldestKey = k
				oldestTime = v.expires
			}
		}
		if oldestKey != "" {
			delete(m.ops, oldestKey)
		}
	}
	m.ops[id] = rec
}
