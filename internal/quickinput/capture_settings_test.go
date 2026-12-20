package quickinput

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/operations"
)

func captureFixture(t *testing.T, home string, trayOnly bool, conflict string) (*Controller, *testRegistrar, *testSurface) {
	t.Helper()
	c := New(home)
	c.status.Supported = true
	c.capture.status.Supported = true
	// Observe dispatch without launching a capture host or reading the user's desktop.
	c.captureDesk.queue = make(chan captureDelivery, 4)
	c.captureDesk.quit = make(chan struct{})
	r := &testRegistrar{held: map[int]Binding{}, failRelease: map[int]bool{}, conflict: conflict}
	s := &testSurface{}
	if trayOnly {
		c.UseTrayOnly()
	}
	c.Attach(r, func() (Surface, error) { return s, nil })
	t.Cleanup(c.Close)
	deadline := time.Now().Add(3 * time.Second)
	for c.CaptureStatus().Registration == "initializing" || c.Status().Registration == "initializing" {
		if time.Now().After(deadline) {
			t.Fatal("startup did not settle")
		}
		time.Sleep(time.Millisecond)
	}
	c.op.Lock()
	c.op.Unlock()
	return c, r, s
}

func TestCaptureHotkeyRecordingAndDispatch(t *testing.T) {
	c, r, s := captureFixture(t, t.TempDir(), false, "")
	capture := c.CaptureStatus()
	if !capture.Desired.Enabled || !capture.Desired.HideChat || capture.Effective == nil || capture.Effective.String() != "Ctrl+Alt+S" || c.active != 1 || c.capture.active != 2 || len(r.held) != 2 {
		t.Fatal(capture, c.Status(), r.held)
	}
	if err := c.CheckHotkey("capture", capture.Desired.Binding); err != nil || r.next != 2 {
		t.Fatal("re-registered own hotkey", err)
	}
	if err := c.Check(DefaultBinding()); err != nil || r.next != 2 {
		t.Fatal("re-registered input", err)
	}
	if c.Check(capture.Desired.Binding) == nil || c.CheckHotkey("capture", DefaultBinding()) == nil {
		t.Fatal("both controls accepted a duplicate binding")
	}
	if _, err := c.Apply(t.Context(), changed(c, "KeyS")); err == nil {
		t.Fatal("input took capture shortcut")
	}
	j := DefaultBinding()
	if _, ok, err := c.ApplyCapture(t.Context(), CaptureChange{Revision: capture.Desired.Revision, Binding: &j}); ok || err == nil {
		t.Fatal("capture took input shortcut")
	}
	if _, err := c.StartRecording("tab", time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	c.OnHotkey(c.capture.active, 3, 'J')
	if c.record.Binding != nil {
		t.Fatal("accepted mismatched key")
	}
	c.OnHotkey(c.capture.active, 3, 'S')
	if c.record.Binding == nil || !c.record.Binding.Equal(capture.Desired.Binding) {
		t.Fatal("capture did not route to recorder")
	}
	c.OnHotkey(c.active, 3, 'J')
	if s.toggles != 0 || !c.record.Binding.Equal(DefaultBinding()) {
		t.Fatal("input did not route to recorder")
	}
	if err := c.SetCaptureHide(false, capture.Desired.Revision); err == nil {
		t.Fatal("capture commit interrupted recording")
	}
	if _, err := c.Recording(c.record.ID, "tab", true); err != nil {
		t.Fatal(err)
	}
	c.OnHotkey(c.active, 3, 'J')
	if s.toggles != 1 {
		t.Fatal("input did not resume")
	}
	if len(c.captureDesk.queue) != 0 {
		t.Fatal("recording opened capture host")
	}
	c.OnHotkey(c.capture.active, 3, 'S')
	select {
	case message := <-c.captureDesk.queue:
		if message.packet.Op != "screen" || message.packet.ID == "" || s.toggles != 1 {
			t.Fatal("capture key dispatched to wrong action", message.packet)
		}
	case <-time.After(time.Second):
		t.Fatal("capture key was ignored after recording")
	}
}

func TestCapturePersistenceAndFailureIsolation(t *testing.T) {
	home := t.TempDir()
	c, r, _ := captureFixture(t, home, false, "")
	input := c.Status().Desired
	p := c.CaptureStatus().Desired
	originalID := c.capture.active
	path := c.capture.store.path
	c.capture.store.path = filepath.Join(home, "absent", "capture-settings.json")
	next := Binding{Modifiers: []string{"ALT", "ctrl", "alt"}, Key: "KeyL"}
	r.onRegister = func(id int) { c.OnHotkey(id) }
	if _, ok, err := c.ApplyCapture(t.Context(), CaptureChange{Revision: p.Revision, Binding: &next}); ok || err == nil || len(r.held) != 2 || c.capture.active != originalID {
		t.Fatal("failed write did not retain old key", err)
	}
	c.capture.store.path = path
	r.conflict = "KeyL"
	if _, ok, err := c.ApplyCapture(t.Context(), CaptureChange{Revision: p.Revision, Binding: &next}); ok || err == nil || len(r.held) != 2 || c.capture.active != originalID {
		t.Fatal("failed registration retired old binding", err)
	}
	r.conflict = ""
	denied := errors.New("revoked")
	if _, ok, err := c.ApplyCapture(t.Context(), CaptureChange{Revision: p.Revision, Binding: &next, Authorize: func() error { return denied }}); ok || !errors.Is(err, denied) || len(r.held) != 2 {
		t.Fatal("authorization was not rechecked", err)
	}
	if err := c.CheckHotkey("capture", next); err != nil || len(r.held) != 2 || c.capture.active != originalID {
		t.Fatal("probe persisted registration", err)
	}
	r.failRelease[originalID] = true
	st, ok, err := c.ApplyCapture(t.Context(), CaptureChange{Revision: p.Revision, Binding: &next})
	if !ok || err != nil || st.Effective == nil || st.Effective.String() != "Ctrl+Alt+L" || st.CleanupPending != 1 || c.Status().CleanupPending != 0 {
		t.Fatal(st, err)
	}
	c.OnHotkey(originalID)
	if len(c.captureDesk.queue) != 0 {
		t.Fatal("temporary or retired ID dispatched")
	}
	c.op.Lock()
	delete(r.failRelease, originalID)
	c.op.Unlock()
	registered := r.next
	if err := c.SetCaptureHide(false, p.Revision); err == nil {
		t.Fatal("stale menu revision accepted")
	}
	if err := c.SetCaptureHide(false, st.Desired.Revision); err != nil || r.next != registered {
		t.Fatal("hide setting re-registered", err)
	}
	if !reflect.DeepEqual(input, c.Status().Desired) {
		t.Fatal("capture changed input preferences")
	}
	loaded := New(home)
	defer loaded.Close()
	if !reflect.DeepEqual(c.CaptureStatus().Desired, loaded.CaptureStatus().Desired) {
		t.Fatal("capture settings did not persist")
	}
}

func TestCaptureStartupConflictAndDisabledQuickInput(t *testing.T) {
	home := t.TempDir()
	before := Defaults()
	before.Binding = defaultCapturePreferences().Binding
	if err := NewPreferencesStore(home).Save(before); err != nil {
		t.Fatal(err)
	}
	c, r, _ := captureFixture(t, home, false, "")
	if c.Status().Registration != "registered" || c.CaptureStatus().Registration != "conflict" || len(r.held) != 1 {
		t.Fatal("old shortcut lost priority", c.Status(), c.CaptureStatus())
	}
	if err := c.Check(before.Binding); err != nil {
		t.Fatal("input rejected its own existing shortcut", err)
	}
	disable := changed(c, "KeyS")
	disable.Enabled = false
	if _, err := c.Apply(t.Context(), disable); err != nil {
		t.Fatal(err)
	}
	enabled := true
	st, ok, err := c.ApplyCapture(t.Context(), CaptureChange{Revision: c.CaptureStatus().Desired.Revision, Enabled: &enabled})
	if !ok || err != nil || st.Registration != "registered" || c.surface != nil || len(r.held) != 1 {
		t.Fatal("standalone capture failed", st, err)
	}
	c.Close()
	if len(r.held) != 0 {
		t.Fatal("close retained a hotkey")
	}
}

func TestCaptureSurvivesInputHostFailureAndConcurrentEdit(t *testing.T) {
	c := New(t.TempDir())
	c.status.Supported = true
	c.capture.status.Supported = true
	r := &testRegistrar{held: map[int]Binding{}, failRelease: map[int]bool{}}
	c.Attach(r, func() (Surface, error) { return nil, errors.New("chat host unavailable") })
	t.Cleanup(c.Close)
	deadline := time.Now().Add(2 * time.Second)
	for c.CaptureStatus().Registration == "initializing" && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	st := c.CaptureStatus()
	if c.Status().Registration != "unavailable" || st.Registration != "registered" {
		t.Fatal(c.Status(), st)
	}
	results := make(chan error, 2)
	for _, hide := range []bool{false, true} {
		go func() { results <- c.SetCaptureHide(hide, st.Desired.Revision) }()
	}
	first, second := <-results, <-results
	if (first == nil) == (second == nil) || r.next != 1 {
		t.Fatal("only one edit can commit against a revision", first, second)
	}
}

func TestCaptureConfigRecoveryAndDeveloperNode(t *testing.T) {
	for _, config := range []string{`{"schema_version":2,"new_field":true}`, `{"schema_version":1,"enabled":null}`} {
		home := t.TempDir()
		path := filepath.Join(home, "capture-settings.json")
		if err := os.WriteFile(path, []byte(config), 0600); err != nil {
			t.Fatal(err)
		}
		c, r, _ := captureFixture(t, home, false, "")
		st := c.CaptureStatus()
		if st.Registration != "config_invalid" || len(r.held) != 1 || c.Status().Registration != "registered" {
			t.Fatal(st, c.Status())
		}
		if err := c.SetCaptureHide(false, st.Desired.Revision); err == nil {
			t.Fatal("overwrote broken configuration")
		}
		_, ok, err := c.ApplyCapture(t.Context(), CaptureChange{Revision: st.Desired.Revision, Reset: true})
		if st.ErrorCode == "unsupported_version" {
			raw, _ := os.ReadFile(path)
			if ok || err == nil || string(raw) != config {
				t.Fatal("overwrote future capture preferences")
			}
		} else {
			backups, _ := filepath.Glob(path + ".recovery-*")
			if !ok || err != nil || len(backups) != 1 || len(r.held) != 2 {
				t.Fatal(err, backups)
			}
		}
	}
	c, r, _ := captureFixture(t, t.TempDir(), true, "")
	before := c.CaptureStatus()
	if err := c.SetCaptureHide(false, before.Desired.Revision); err != nil {
		t.Fatal(err)
	}
	if hide, _ := c.CapturePreference(); hide || before.HotkeyAvailable || r.next != 0 || c.CheckHotkey("capture", before.Desired.Binding) == nil {
		t.Fatal("developer settings registered a global shortcut")
	}
}

type interruptedCaptureJournal struct {
	operations.Journal
	current   operations.Receipt
	finishErr error
}

func (j *interruptedCaptureJournal) Lookup(actor, node, id string) (operations.Receipt, error) {
	if j.current.ID != id || j.current.Actor != actor || j.current.Node != node {
		return operations.Receipt{}, operations.ErrMissing
	}
	return j.current, nil
}

func (j *interruptedCaptureJournal) Finish(receipt operations.Receipt, _ time.Time) error {
	if j.finishErr == nil {
		j.current = receipt
	}
	return j.finishErr
}

func TestCaptureReceiptRecoveryDoesNotReplayOrBlockStartup(t *testing.T) {
	home := t.TempDir()
	c, r, _ := captureFixture(t, home, false, "")
	id := operations.Identity{Actor: "human:web", Node: "test", Target: "test", Name: "settings_patch", ID: operations.NewID(time.Now())}
	journal := &interruptedCaptureJournal{current: operations.Receipt{Identity: id, State: "prepared"}, finishErr: errors.New("interrupted")}
	if err := c.SetJournal(journal); err != nil {
		t.Fatal(err)
	}
	off := false
	st, committed, err := c.ApplyCapture(t.Context(), CaptureChange{Revision: c.CaptureStatus().Desired.Revision, HideChat: &off, Identity: &id})
	if !committed || !errors.Is(err, journal.finishErr) || st.Desired.HideChat || r.next != 2 {
		t.Fatal("settings did not publish before journal failure", st, committed, err)
	}
	journal.finishErr = nil
	if err := c.ConfirmCaptureOperation(id); err != nil || !journal.current.Accepted || r.next != 2 || c.CaptureStatus().Desired.Revision != st.Desired.Revision {
		t.Fatal("receipt check replayed or lost saved settings", err)
	}
	journal.current.State, journal.current.Accepted = "unknown", false
	c.Close()
	restarted := New(home)
	defer restarted.Close()
	if err := restarted.SetJournal(journal); err != nil || !journal.current.Accepted || restarted.CaptureStatus().LastOperation != id.ID || restarted.CaptureStatus().Desired.HideChat {
		t.Fatal("restart did not confirm capture receipt", err, restarted.CaptureStatus())
	}
	missing := New(home)
	defer missing.Close()
	if err := missing.SetJournal(&interruptedCaptureJournal{}); err != nil || missing.CaptureStatus().Registration != "config_invalid" || missing.invalid {
		t.Fatal("unmatched capture receipt affected node startup", err)
	}
}
