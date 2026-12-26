package launch

import (
	"context"
	"errors"
	"os"
	"sync"
	"time"

	"github.com/jackgan90/Asterhand/internal/i18n"
)

type ShortcutStatus struct {
	Supported     bool              `json:"supported"`
	Available     bool              `json:"available"`
	Enabled       bool              `json:"enabled"`
	Conflict      bool              `json:"conflict"`
	Reason        string            `json:"reason,omitempty"`
	Message       string            `json:"message,omitempty"`
	MessageKey    string            `json:"message_key,omitempty"`
	MessageArgs   map[string]string `json:"message_args,omitempty"`
	LastOperation string            `json:"last_operation,omitempty"`
}

func (s ShortcutStatus) Localize(locale string) ShortcutStatus {
	s.MessageArgs = i18n.CloneArgs(s.MessageArgs)
	if s.MessageKey != "" {
		s.Message = i18n.LocalizeMessage(locale, s.MessageKey, s.MessageArgs, s.Message)
	}
	return s
}

// ShortcutChange requests creating or removing the desktop shortcut idempotently.
// Authorize, if set, is invoked under platform locks right before mutating OS state.
type ShortcutChange struct {
	Operation string       `json:"operation_id"`
	Enabled   bool         `json:"enabled"`
	Authorize func() error `json:"-"`
}

type ShortcutError struct {
	Status  int
	Code    string
	Message string
	Key     string
	Args    map[string]string
}

func NewShortcutError(status int, code, key string, args map[string]string) *ShortcutError {
	cloned := i18n.CloneArgs(args)
	return &ShortcutError{
		Status:  status,
		Code:    code,
		Key:     key,
		Args:    cloned,
		Message: i18n.LocalizeMessage(i18n.Effective(), key, cloned, ""),
	}
}

func (e *ShortcutError) Error() string {
	if e == nil {
		return ""
	}
	if e.Key != "" {
		return i18n.LocalizeMessage(i18n.Effective(), e.Key, e.Args, e.Message)
	}
	return e.Message
}

func (e *ShortcutError) I18nKey() (string, map[string]string) {
	if e == nil {
		return "", nil
	}
	return e.Key, i18n.CloneArgs(e.Args)
}

type ShortcutOptions struct {
	Home       string
	Executable func() (string, error)
	DesktopDir func() (string, error)
}

type ShortcutManager struct {
	mu     sync.Mutex
	opts   ShortcutOptions
	lastOp string
	ops    toggleOpCache[ShortcutStatus]
}

func NewShortcutManager(home string) *ShortcutManager {
	return NewShortcutManagerWith(ShortcutOptions{Home: home})
}

func NewShortcutManagerWith(opts ShortcutOptions) *ShortcutManager {
	if opts.Executable == nil {
		opts.Executable = os.Executable
	}
	if opts.DesktopDir == nil {
		opts.DesktopDir = defaultDesktopDir
	}
	return &ShortcutManager{
		opts: opts,
		ops:  newToggleOpCache[ShortcutStatus](toggleOpTTL, toggleOpCap),
	}
}

func (m *ShortcutManager) Status() ShortcutStatus {
	if m == nil {
		return ShortcutStatus{}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.statusLocked().Localize(i18n.Effective())
}

func (m *ShortcutManager) statusLocked() ShortcutStatus {
	st := m.inspectLocked()
	st.LastOperation = m.lastOp
	return st
}

func (m *ShortcutManager) Set(ctx context.Context, change ShortcutChange) (ShortcutStatus, error) {
	if m == nil {
		return ShortcutStatus{}, NewShortcutError(400, "unsupported", "err.launch.shortcut_unsupported", nil)
	}
	if !validToggleOperationID(change.Operation) {
		return m.Status(), NewShortcutError(400, "invalid_parameters", "err.quickinput.invalid_op_id", nil)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	if prev, hit, conflict := m.ops.lookup(change.Operation, change.Enabled, now); hit {
		if conflict {
			return m.statusLocked().Localize(i18n.Effective()), NewShortcutError(409, "conflict", "err.quickinput.op_id_reused", nil)
		}
		if change.Authorize != nil {
			if authErr := change.Authorize(); authErr != nil {
				return m.statusLocked().Localize(i18n.Effective()), authErr
			}
		}
		return prev.status.Localize(i18n.Effective()), prev.err
	}
	if !platformShortcutSupported() {
		st := ShortcutStatus{Supported: false}
		return st, NewShortcutError(400, "unsupported", "err.launch.shortcut_unsupported", nil)
	}
	st, err := m.applyPlatformLocked(ctx, change.Enabled, change.Authorize)
	if err == nil {
		m.lastOp = change.Operation
	}
	st.LastOperation = m.lastOp
	st = st.Localize(i18n.Effective())
	var se *ShortcutError
	if err == nil || errors.As(err, &se) {
		m.ops.record(change.Operation, toggleOpRecord[ShortcutStatus]{
			enabled: change.Enabled,
			status:  st,
			err:     err,
		}, now)
	}
	return st, err
}
