package quickinput

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/operations"
)

type CapturePreferences struct {
	Schema   int     `json:"schema_version"`
	Revision string  `json:"revision"`
	Enabled  bool    `json:"enabled"`
	Binding  Binding `json:"binding"`
	HideChat bool    `json:"hide_chat"`
}

type CaptureStatus struct {
	Desired         CapturePreferences `json:"desired"`
	Supported       bool               `json:"supported"`
	Available       bool               `json:"available"`
	HotkeyAvailable bool               `json:"hotkey_available"`
	Registration    string             `json:"registration"`
	Effective       *Binding           `json:"effective_binding,omitempty"`
	ErrorCode       string             `json:"error_code,omitempty"`
	ErrorKey        string             `json:"error_key,omitempty"`
	ErrorArgs       map[string]string  `json:"error_args,omitempty"`
	CleanupPending  int                `json:"cleanup_pending"`
	LastOperation   string             `json:"last_operation,omitempty"`
}

// Controller.op serializes both actions' registrations and commits. Only
// active and status are also read on the tray thread, under Controller.mu.
type captureSettings struct {
	store       PreferencesStore
	status      CaptureStatus
	active      int
	retired     []int
	invalid     bool
	protected   bool
	publication *operations.Publication
	onChange    func()
}

func defaultCapturePreferences() CapturePreferences {
	return CapturePreferences{
		Schema: 1, Revision: model.ID(), Enabled: true, HideChat: true,
		Binding: Binding{Modifiers: []string{"ctrl", "alt"}, Key: "KeyS"},
	}
}

// Keep the automation receipt in the atomic file but outside the public DTO.
type captureFile struct {
	CapturePreferences
	Publication *operations.Publication `json:"automation_publication,omitempty"`
}

func (s *captureSettings) load(home string, supported bool) {
	s.store.path = filepath.Join(home, "capture-settings.json")
	s.status = CaptureStatus{Desired: defaultCapturePreferences(), Supported: supported, Registration: "unavailable", ErrorCode: "desktop_unavailable", ErrorKey: "err.quickinput.no_interactive_desktop"}
	if !supported {
		s.status.Registration = "unsupported"
		s.status.ErrorCode = "unsupported"
	}
	if err := s.read(); err != nil {
		s.markInvalid()
	}
}

func (s *captureSettings) markInvalid() {
	s.invalid = true
	s.publication = nil
	s.status.LastOperation = ""
	s.status.Registration, s.status.ErrorCode = "config_invalid", "config_invalid"
	s.status.ErrorKey = "err.quickinput.capture_invalid"
	if s.protected {
		s.status.ErrorCode, s.status.ErrorKey = "unsupported_version", "err.quickinput.capture_version"
	}
}

func (s *captureSettings) read() error {
	f, err := os.Open(s.store.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 16*1024+1))
	if err != nil {
		return err
	}
	var header struct {
		Schema   *int  `json:"schema_version"`
		Enabled  *bool `json:"enabled"`
		HideChat *bool `json:"hide_chat"`
	}
	err = json.Unmarshal(raw, &header)
	if header.Schema != nil && *header.Schema != 1 {
		s.protected = true
		return i18n.Err("err.quickinput.capture_version")
	}
	if len(raw) > 16*1024 || err != nil {
		return i18n.Err("err.quickinput.capture_invalid")
	}
	var file captureFile
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&file) != nil || header.Enabled == nil || header.HideChat == nil || file.Schema != 1 || len(file.Revision) == 0 || len(file.Revision) > 100 {
		return i18n.Err("err.quickinput.capture_invalid")
	}
	file.Binding, err = file.Binding.Normalize()
	if err != nil {
		return err
	}
	if p := file.Publication; p != nil {
		var result map[string]string
		if p.Actor == "" || p.Node == "" || p.Name != "settings_patch" || p.Target != p.Node || operations.CheckName(p.ID, p.Name) != nil ||
			json.Unmarshal(p.Result, &result) != nil || len(result) != 1 || result["revision"] != file.Revision {
			return i18n.Err("err.quickinput.capture_invalid")
		}
	}
	s.status.Desired, s.publication = file.CapturePreferences, file.Publication
	if file.Publication != nil && file.Publication.Actor == "human:web" {
		s.status.LastOperation = file.Publication.ID
	}
	return nil
}

func (s *captureSettings) trayOnly() {
	if !s.invalid {
		s.status.Registration = "disabled"
		s.status.ErrorCode, s.status.ErrorKey = "", ""
	}
}

func (c *Controller) SetCaptureRefresh(fn func()) {
	c.op.Lock()
	defer c.op.Unlock()
	c.capture.onChange = fn
}

func (c *Controller) CaptureStatus() CaptureStatus {
	c.mu.Lock()
	defer c.mu.Unlock()
	st := c.capture.status
	st.Desired.Binding.Modifiers = slices.Clone(st.Desired.Binding.Modifiers)
	if st.Effective != nil {
		effective := *st.Effective
		effective.Modifiers = slices.Clone(effective.Modifiers)
		st.Effective = &effective
	}
	st.ErrorArgs = i18n.CloneArgs(st.ErrorArgs)
	return st
}

func (c *Controller) CapturePreference() (hide bool, revision string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	p := c.capture.status.Desired
	return p.HideChat, p.Revision
}

func (c *Controller) SetCaptureHide(hide bool, revision string) error {
	_, _, err := c.ApplyCapture(context.Background(), CaptureChange{Revision: revision, HideChat: &hide})
	return err
}

type CaptureChange struct {
	Revision  string
	Enabled   *bool
	Binding   *Binding
	HideChat  *bool
	Reset     bool
	Identity  *operations.Identity
	Authorize func() error
}

func (c *Controller) nextCapture(change CaptureChange) (CapturePreferences, error) {
	previous := c.capture.status.Desired
	empty := change.Enabled == nil && change.Binding == nil && change.HideChat == nil
	if change.Revision == "" || change.Reset != empty {
		return previous, statusError(400, "err.quickinput.capture_patch")
	}
	if previous.Revision != change.Revision {
		return previous, statusError(409, "err.quickinput.revision_conflict")
	}
	if c.capture.protected {
		return previous, statusError(409, "err.quickinput.capture_version")
	}
	if c.capture.invalid && !change.Reset {
		return previous, statusError(409, "err.quickinput.capture_invalid")
	}
	if change.Reset {
		return defaultCapturePreferences(), nil
	}
	next := previous
	if change.Enabled != nil {
		next.Enabled = *change.Enabled
	}
	if change.HideChat != nil {
		next.HideChat = *change.HideChat
	}
	if change.Binding != nil {
		var err error
		next.Binding, err = change.Binding.Normalize()
		if err != nil {
			return previous, wrapStatusError(400, err)
		}
	}
	next.Revision = model.ID()
	return next, nil
}

// The bool reports a durable commit even if completing the journal failed.
func (c *Controller) ApplyCapture(ctx context.Context, change CaptureChange) (CaptureStatus, bool, error) {
	c.op.Lock()
	committed, err := c.applyCapture(ctx, change)
	st, notify := c.CaptureStatus(), c.capture.onChange
	c.op.Unlock()
	if committed && notify != nil {
		notify()
	}
	return st, committed, err
}

func (c *Controller) applyCapture(ctx context.Context, change CaptureChange) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if c.isStopping() || !c.capture.status.Available {
		return false, statusError(503, "err.quickinput.no_interactive_desktop")
	}
	c.mu.Lock()
	recording := c.record != nil && time.Now().Before(c.record.Expires)
	c.mu.Unlock()
	if recording {
		return false, statusError(409, "err.quickinput.record_other_page")
	}
	if err := c.finishPublication(c.capture.publication); err != nil {
		return false, err
	}
	next, err := c.nextCapture(change)
	if err != nil {
		return false, err
	}
	before := c.capture.status.Desired
	keyChange := change.Reset || next.Enabled != before.Enabled || !next.Binding.Equal(before.Binding)
	if keyChange && c.trayOnly && !change.Reset {
		return false, statusError(503, "err.quickinput.no_interactive_desktop")
	}
	// An explicit enable retries a failed registration. Changing only the
	// hide preference never creates a global shortcut or starts a host.
	retry := !c.trayOnly && change.Enabled != nil && change.HideChat == nil
	candidate := 0
	if !c.trayOnly && (keyChange || retry) {
		bindingChanged := !next.Binding.Equal(before.Binding)
		if cleanupErr := c.cleanupHotkeys(true); cleanupErr != nil && (next.Enabled || bindingChanged || !keyChange) {
			return false, cleanupErr
		}
		// A manual binding change is checked even when the shortcut is
		// disabled, just like the browser's explicit availability check.
		if bindingChanged || next.Enabled && c.capture.active == 0 {
			candidate, err = c.registerCapture(next.Binding)
			if err != nil {
				if before.Enabled && next.Binding.Equal(before.Binding) && c.capture.active == 0 {
					c.captureRegistrationFailed(err)
				}
				return false, err
			}
		}
	}
	if err = c.saveCapture(ctx, change, next); err != nil {
		if candidate != 0 {
			c.retireHotkey(candidate, true)
		}
		return false, err
	}
	c.publishCapture(next, candidate, change.Identity)
	return true, c.finishPublication(c.capture.publication)
}

func (c *Controller) saveCapture(ctx context.Context, change CaptureChange, next CapturePreferences) error {
	if change.Authorize != nil {
		if err := change.Authorize(); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if c.isStopping() {
		return statusError(503, "err.app.node_stopping")
	}
	file := captureFile{CapturePreferences: next}
	if change.Identity != nil {
		result, _ := json.Marshal(map[string]string{"revision": next.Revision})
		file.Publication = &operations.Publication{Identity: *change.Identity, Result: result}
	}
	raw, err := json.MarshalIndent(file, "", "  ")
	if err == nil && c.capture.invalid {
		err = c.capture.store.PreserveInvalid()
	}
	if err == nil {
		err = writePreferenceFile(c.capture.store.path, raw)
	}
	if err != nil {
		return statusError(500, "err.quickinput.capture_save")
	}
	c.capture.publication = file.Publication
	c.capture.invalid = false
	return nil
}
