package management

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/jackgan90/Asterhand/internal/activation"
	"github.com/jackgan90/Asterhand/internal/i18n"
	ipc "github.com/jackgan90/Asterhand/internal/managementipc"
)

type pipeHost struct {
	net.Conn
	grants atomic.Int32
}

func (p *pipeHost) GrantForeground() { p.grants.Add(1) }

type pipeLauncher struct {
	count    atomic.Int32
	incoming chan net.Conn
}

func (l *pipeLauncher) Launch() (Host, error) {
	l.count.Add(1)
	parent, child := net.Pipe()
	l.incoming <- child
	return &pipeHost{Conn: parent}, nil
}

type testHost struct {
	conn net.Conn
	peer *ipc.Peer
	init ipc.Initialization
}

func (l *pipeLauncher) accept(t *testing.T) *testHost {
	t.Helper()
	conn := <-l.incoming
	t.Cleanup(func() { conn.Close() })
	peer, m, err := ipc.AcceptHost(conn, conn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { peer.Close() })
	h := &testHost{conn: conn, peer: peer}
	if err = json.Unmarshal(m.Payload, &h.init); err != nil {
		t.Fatal(err)
	}
	return h
}

func (h *testHost) send(t *testing.T, m ipc.Message) {
	t.Helper()
	if err := h.peer.SendAndWait(context.Background(), m); err != nil {
		t.Fatal(err)
	}
}

func (h *testHost) read(t *testing.T, kind string) ipc.Message {
	t.Helper()
	m, err := h.peer.Read()
	if err != nil || m.Type != kind {
		t.Fatalf("expected %s, got %+v (%v)", kind, m, err)
	}
	return m
}

func (h *testHost) expectTarget(t *testing.T, want activation.Target) {
	t.Helper()
	m := h.read(t, ipc.Activate)
	var got activation.Target
	if json.Unmarshal(m.Payload, &got) != nil || got != want {
		t.Fatalf("activation %+v, want %+v", got, want)
	}
}

func openAsync(c *Controller, target activation.Target) <-chan error {
	res := make(chan error, 1)
	go func() { res <- c.Open(target) }()
	return res
}

func TestManagementConcurrentOpenMergesDeepLinkAndCancelsClose(t *testing.T) {
	home := t.TempDir()
	group := filepath.Dir(home)
	synctest.Test(t, func(t *testing.T) {
		launcher := &pipeLauncher{incoming: make(chan net.Conn)}
		c := New(Options{Launcher: launcher, Home: home, ProtectedRoots: []string{group}})
		first := openAsync(c, activation.Target{View: "settings"})
		h := launcher.accept(t)
		if !slices.Contains(h.init.ProtectedRoots, home) || !slices.Contains(h.init.ProtectedRoots, group) {
			t.Fatal("missing node or group protection")
		}
		deep := activation.Target{View: "commands", CommandID: "abcdefghijklmnop"}
		second := openAsync(c, deep)
		synctest.Wait()
		focus := openAsync(c, activation.Target{})
		synctest.Wait()
		if c.State() != Starting || launcher.count.Load() != 1 {
			t.Fatal("concurrent start spawned a duplicate")
		}
		h.send(t, ipc.Message{Type: ipc.Ready})
		h.expectTarget(t, deep)
		for _, done := range []<-chan error{first, second, focus} {
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		}
		h.send(t, ipc.Message{Type: ipc.CloseRequest})
		h.send(t, ipc.Message{Type: ipc.CloseDecision, Payload: ipc.Body(ipc.Decision{Allow: false})})
		synctest.Wait()
		if c.State() != Open {
			t.Fatal("cancelled close destroyed the window")
		}
		if err := c.Open(activation.Target{}); err != nil {
			t.Fatal(err)
		}
		h.expectTarget(t, activation.Target{})
		if c.active.host.(*pipeHost).grants.Load() != 2 {
			t.Fatal("foreground handoff missing")
		}
		h.send(t, ipc.Message{Type: ipc.CloseRequest})
		finished := make(chan error, 1)
		go func() { finished <- c.Close() }()
		h.read(t, ipc.Shutdown)
		if c.State() != Closing {
			t.Fatal("shutdown did not bypass outstanding confirmation")
		}
		h.conn.Close()
		if err := <-finished; err != nil || c.State() != Stopped {
			t.Fatalf("shutdown: %v", err)
		}
		if err := c.Open(deep); !errors.Is(err, ErrDesktopUnavailable) {
			t.Fatal("post-shutdown open admitted")
		}
	})
}

func TestManagementUserCloseReopensAfterExitWithPlacement(t *testing.T) {
	home := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		l := &pipeLauncher{incoming: make(chan net.Conn)}
		c := New(Options{Launcher: l, Home: home})
		first := openAsync(c, activation.Target{})
		h := l.accept(t)
		h.send(t, ipc.Message{Type: ipc.Ready})
		h.expectTarget(t, activation.Target{})
		if err := <-first; err != nil {
			t.Fatal(err)
		}
		h.send(t, ipc.Message{Type: ipc.CloseRequest})
		h.send(t, ipc.Message{Type: ipc.CloseDecision, Payload: ipc.Body(ipc.Decision{Allow: true})})
		p := ipc.Placement{X: 7, Y: 20, Width: 1000, Height: 720, Maximized: true, Monitor: "display-2", Layout: ipc.Layout{Expanded: true, Nodes: 240, Commands: 280, Workers: 298}}
		h.send(t, ipc.Message{Type: ipc.WindowAction, Payload: ipc.Body(ipc.WindowCommand{Action: "placement", Placement: &p})})
		synctest.Wait()
		target := activation.Target{View: "workers"}
		next := openAsync(c, target)
		synctest.Wait()
		if c.State() != Closing || l.count.Load() != 1 {
			t.Fatal("new host reused the live profile")
		}
		h.conn.Close()
		h = l.accept(t)
		if h.init.Placement != p {
			t.Fatalf("lost placement: %+v", h.init.Placement)
		}
		h.send(t, ipc.Message{Type: ipc.Ready})
		h.expectTarget(t, target)
		if err := <-next; err != nil || l.count.Load() != 2 {
			t.Fatalf("reopen: %v", err)
		}
		h.conn.Close()
		synctest.Wait()
		if c.State() != Stopped {
			t.Fatal("child exit did not reset state")
		}
	})
}

func TestManagementShutdownDuringStart(t *testing.T) {
	home := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		l := &pipeLauncher{incoming: make(chan net.Conn)}
		c := New(Options{Launcher: l, Home: home})
		start := openAsync(c, activation.Target{})
		h := l.accept(t)
		done := make(chan error, 1)
		go func() { done <- c.Close() }()
		h.read(t, ipc.Shutdown)
		h.conn.Close()
		if err := <-start; err == nil {
			t.Fatal("closing host reported ready")
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	})
}

func TestManagementScriptSelectionChecksRootsBeforeValidator(t *testing.T) {
	home, sibling := t.TempDir(), t.TempDir()
	c := New(Options{Home: home, ProtectedRoots: []string{sibling}, ScriptPath: func(string) (string, error) {
		t.Fatal("protected script reached command validator")
		return "", nil
	}})
	req := ipc.Message{Type: ipc.FilePick, ID: "pick", Payload: ipc.Body(ipc.Selection{
		Script: true, Path: filepath.Join(sibling, "example.ps1"),
	})}
	for _, locale := range []string{"zh-CN", "en-US"} {
		c.Update("star", locale, "")
		reply := c.selectionReply(req)
		var v ipc.Selection
		if err := json.Unmarshal(reply.Payload, &v); err != nil || reply.Op != "commands.pick_script" ||
			v.Path != "" || v.ErrorKey != "err.management.protected" || v.Error != i18n.T(locale, "err.management.protected") {
			t.Fatalf("%s: unexpected response %+v, %v", locale, v, err)
		}
	}
}

func TestManagementSelectionReply(t *testing.T) {
	c := New(Options{Home: t.TempDir(), ScriptPath: func(path string) (string, error) { return filepath.Clean(path), nil }})
	for _, kind := range []string{ipc.FilePick, ipc.NativeDrag} {
		req := ipc.Message{Type: kind, ID: "job", Payload: ipc.Body(ipc.Selection{Items: []ipc.FileItem{{Name: "a"}, {Name: "b"}}})}
		var v ipc.Selection
		if err := json.Unmarshal(c.selectionReply(req).Payload, &v); err != nil || len(v.Items) != 2 || v.Items[0].RefID == "" ||
			v.Items[0].RefID == v.Items[1].RefID || (v.DropRefID != "") != (kind == ipc.NativeDrag) || v.Path != "" {
			t.Fatalf("%s: %+v, %v", kind, v, err)
		}
	}
}
