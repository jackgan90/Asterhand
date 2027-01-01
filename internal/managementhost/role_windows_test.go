//go:build windows

package managementhost

import (
	"encoding/json"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/jackgan90/Asterhand/internal/buildinfo"
	ipc "github.com/jackgan90/Asterhand/internal/managementipc"
	wv "github.com/jackgan90/Asterhand/internal/webviewhost"
)

func TestManagementRoleIsolation(t *testing.T) {
	a, b := &role{}, &role{}
	a.init.Home = t.TempDir()
	b.init.Home = t.TempDir()
	if a.AppUserModelID() == b.AppUserModelID() || a.ProfileDir(nil) != filepath.Join(a.init.Home, "ui", "management", "profile") ||
		!a.InPrivate() || a.ProfileName() == "AsterhandQuickInput" || a.MessageLimit() != ipc.MaxMessageBytes {
		t.Fatal("shared identity or profile")
	}
	a.init.Platform = "windows"
	a.init.Version = buildinfo.Version
	a.init.Source = buildinfo.SourceDigest
	a.init.Theme, a.init.Locale = "star", "en-US"
	if validInitialization(a.init) {
		t.Fatal("missing protected home accepted")
	}
	a.init.ProtectedRoots = []string{a.init.Home}
	if !validInitialization(a.init) {
		t.Fatal("valid child startup refused")
	}
	a.init.Source += "!"
	if validInitialization(a.init) {
		t.Fatal("mismatched parent build accepted")
	}
}

func TestManagementPageInitializationUsesHostRuntimeWithoutPrivatePaths(t *testing.T) {
	r := &role{}
	r.init.Home = t.TempDir()
	r.init.ProtectedRoots = []string{r.init.Home}
	r.init.Version = "1.0"
	r.init.Placement.Layout = ipc.Layout{Nodes: 260, Commands: 246, Workers: 284}
	msg := r.pageInitialization("160.1.2.3")
	var payload map[string]json.RawMessage
	if msg.Type != ipc.Initialize || json.Unmarshal(msg.Payload, &payload) != nil {
		t.Fatal("missing page initialization")
	}
	if payload["home"] != nil || payload["protected_roots"] != nil {
		t.Fatal("private directory in page initialization")
	}
	var info ipc.PageInfo
	if json.Unmarshal(msg.Payload, &info) != nil || string(payload["webview2_version"]) != `"160.1.2.3"` ||
		info.Version != r.init.Version || info.Layout != r.init.Placement.Layout {
		t.Fatal("application version, layout or host runtime missing from page initialization")
	}
}

func TestManagementDIPBounds(t *testing.T) {
	m := wv.Monitor{Work: wv.WindowBounds{Left: -1600, Right: 0, Bottom: 1000}, DPI: 120, Name: "left"}
	got := initialBounds(m, ipc.Placement{})
	if got != (wv.WindowBounds{Left: -1520, Top: 50, Right: -80, Bottom: 950}) {
		t.Fatalf("first-open clamp: %+v", got)
	}
	got = initialBounds(m, ipc.Placement{Monitor: "left", X: 3000, Y: -100, Width: 800, Height: 500})
	if got != (wv.WindowBounds{Left: -1100, Top: 0, Right: 0, Bottom: 750}) {
		t.Fatalf("restore clamp: %+v", got)
	}
}

func TestManagementIdentityAcrossHomeJunction(t *testing.T) {
	a, b := &role{}, &role{}
	a.init.Home = t.TempDir()
	b.init.Home = filepath.Join(t.TempDir(), "alias")
	if output, err := exec.Command("cmd.exe", "/c", "mklink", "/J", b.init.Home, a.init.Home).CombinedOutput(); err != nil {
		t.Fatalf("mklink /J: %v %s", err, output)
	}
	if id := a.AppUserModelID(); id == "" || b.AppUserModelID() != id {
		t.Fatal("same home must share a taskbar identity")
	}
}

func TestManagementDIPReopenWithoutDrift(t *testing.T) {
	for _, tc := range []struct {
		dpi                   uint32
		offset, width, height int32
	}{
		{120, 104, 1504, 954}, // 1203 DIP rounds back to 1504 px
		{144, 107, 1505, 959},
	} {
		m := wv.Monitor{Work: wv.WindowBounds{Left: -2100, Right: 0, Top: 40, Bottom: 1300}, DPI: tc.dpi, Name: "left"}
		left, top := m.Work.Left+tc.offset, m.Work.Top+tc.offset
		want := wv.WindowBounds{Left: left, Top: top, Right: left + tc.width, Bottom: top + tc.height}
		got := want
		for i := range 20 {
			got = initialBounds(m, savedPlacement(m, got, ipc.Layout{}))
			if got != want {
				t.Fatalf("dpi %d reopen %d: got %+v want %+v", tc.dpi, i, got, want)
			}
		}
	}
}

func TestManagementForegroundBeforeHandoff(t *testing.T) {
	r, s := &role{}, &wv.Surface{}
	for _, tc := range []struct {
		msg  ipc.Message
		want string
	}{
		{ipc.Message{Type: ipc.WindowAction, Payload: ipc.Body(ipc.WindowCommand{Action: "open_chat"})}, "grant send"},
		{ipc.Message{Type: ipc.Request, Op: "commands.open_logs", ID: "logs", Payload: []byte(`{"id":"a"}`)}, "grant send"},
		{ipc.Message{Type: ipc.Request, Op: "commands.state", ID: "state"}, "send"},
	} {
		events := ""
		r.pageRequest(s, tc.msg, func() { events += "grant " }, func(m ipc.Message) {
			if m.Type != tc.msg.Type || m.Op != tc.msg.Op || m.ID != tc.msg.ID {
				t.Fatalf("wrong message: %+v", m)
			}
			events += "send"
		})
		if events != tc.want {
			t.Fatalf("events %q, want %q", events, tc.want)
		}
	}
}

func TestManagementRestoreOnlyForMinimizedCloseConfirmation(t *testing.T) {
	for _, minimized := range []bool{false, true} {
		for _, pending := range []bool{false, true} {
			r := role{minimized: minimized, closePending: pending}
			s := wv.NewSurface(wv.Options{Role: &r})
			s.SetDocumentReady(true)
			r.HandleMessage(s, `{"type":"window_action","payload":{"action":"restore"}}`)
			if requested := s.PendingCommands() != 0; requested != (minimized && pending) {
				t.Fatalf("minimized %t pending %t requested %t", minimized, pending, requested)
			}
		}
	}
}
