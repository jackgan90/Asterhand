//go:build windows

package logwindow

import (
	"encoding/json"
	"fmt"
	"sync"
	"testing"

	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/quickinput/hostipc"
	"github.com/jackgan90/Asterhand/internal/webviewhost"
)

func TestLogInitAndWindowState(t *testing.T) {
	role := &logSurface{id: model.ID(), runID: model.ID()}
	s := webviewhost.NewSurface(webviewhost.Options{Role: role, Theme: "frost", Locale: "en-US"})
	init := role.initMessage(s)
	if init.Kind != "init" || init.Epoch != s.Epoch() || init.CommandID != role.id || init.RunID != role.runID ||
		init.Theme != "frost" || init.Locale != "en-US" || init.WindowState != "normal" || init.Platform != "windows" {
		t.Fatalf("log page init: %+v", init)
	}
	chrome, err := json.Marshal(init.Chrome)
	if err != nil || string(chrome) != `{"controls_position":"right","titlebar_inset_left":0}` {
		t.Fatalf("log chrome=%s err=%v", chrome, err)
	}
	if !role.UseNativeFrame() || role.FramelessWindow().TitlebarHeight != 36 {
		t.Fatal("log frame does not use the compact title bar")
	}
	// A user can maximize or minimize while WebView2 is still loading.
	role.resize(s, 2)
	role.resize(s, webviewhost.SizeMinimized)
	if !role.minimized || role.initMessage(s).WindowState != "maximized" {
		t.Fatal("minimizing during initialization lost the restore mode")
	}
	if update := role.changeWindowState(true); update != nil {
		t.Fatal("duplicate window state notification")
	}
	for _, maximized := range []bool{false, true} {
		update := role.changeWindowState(maximized)
		if update == nil || update.Kind != "window_state" || (update.WindowState == "maximized") != maximized ||
			update.WindowState != role.initMessage(s).WindowState {
			t.Fatalf("maximized=%t state=%+v", maximized, update)
		}
	}
}

func TestLogWindowActionsNeverUseCommandChannel(t *testing.T) {
	calls := 0
	role := &logSurface{id: model.ID(), routes: &sync.Map{}, send: func(m hostipc.Message) error {
		calls++
		if m.Kind != hostipc.CommandCall || m.Command.Action != "runs" {
			t.Fatalf("unexpected host call %+v", m)
		}
		return nil
	}}
	s := webviewhost.NewSurface(webviewhost.Options{Role: role})
	s.SetDocumentReady(true)
	s.SetPageInitialized(true)
	role.visible.Store(true)
	for _, action := range []string{"close", "minimize", "maximize_toggle", "start_drag", "stop"} {
		role.HandleMessage(s, fmt.Sprintf(`{"version":1,"kind":"window_action","generation":%q,"action":%q}`, s.Epoch(), action))
	}
	if calls != 0 || role.inFlight.Load() != 0 {
		t.Fatal("local action allocated a command request")
	}
	raw := `{"version":1,"kind":"command","generation":%q,"id":%q,"command":{"action":"runs","command_id":%q}}`
	for _, args := range [][2]string{{model.ID(), role.id}, {s.Epoch(), model.ID()}, {s.Epoch(), role.id}} {
		role.HandleMessage(s, fmt.Sprintf(raw, args[0], model.ID(), args[1]))
	}
	if calls != 1 || role.inFlight.Load() != 1 {
		t.Fatalf("command routing calls=%d inFlight=%d", calls, role.inFlight.Load())
	}
}

func TestLogCloseDuringLoadingStaysHiddenAfterFirstShowAck(t *testing.T) {
	r := testLogRuntime(t)
	entry := testLogEntry(model.ID())
	entry.firstRequest = 7
	r.windows[entry.role.id] = entry
	r.pending[7] = logPendingOpen{entry: entry}
	// The native shell was shown and immediately closed before its watcher
	// delivered "shown" to the host loop.
	entry.role.visible.Store(false)
	r.event(logRuntimeEvent{entry: entry, kind: "hidden"})
	r.event(logRuntimeEvent{entry: entry, kind: "shown"})
	if len(r.pending) != 0 || entry.surface.PendingCommands() != 0 || r.windows[entry.role.id] != entry {
		t.Fatal("late first-show ACK reactivated or discarded a hidden log")
	}
	select {
	case delivery := <-r.peer.Out:
		if delivery.Message.Request != 7 || delivery.Message.Code != "" {
			t.Fatal(delivery.Message)
		}
	default:
		t.Fatal("first show was never acknowledged")
	}
}

func TestLogSurfaceCapIncludesRetiringWindows(t *testing.T) {
	r := testLogRuntime(t)
	for range 15 {
		entry := testLogEntry(model.ID())
		entry.shown = true
		entry.role.visible.Store(true)
		r.windows[entry.role.id] = entry
	}
	r.retiring[testLogEntry(model.ID())] = true
	id := model.ID()
	r.open(hostipc.Message{Kind: hostipc.OpenLog, Request: 9, WindowID: id})
	select {
	case delivery := <-r.peer.Out:
		if delivery.Message.Request != 9 || delivery.Message.Code != "window_failed" || r.windows[id] != nil {
			t.Fatal(delivery.Message)
		}
	default:
		t.Fatal("host admitted more than 16 log surfaces")
	}
}
