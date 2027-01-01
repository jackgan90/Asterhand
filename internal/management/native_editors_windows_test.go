//go:build windows

package management

import (
	"encoding/json"
	"os"
	"testing"
	"time"
	"unsafe"

	"github.com/jackgan90/Asterhand/internal/activation"
	ipc "github.com/jackgan90/Asterhand/internal/managementipc"
	"github.com/jackgan90/Asterhand/internal/model"
	wv "github.com/jackgan90/Asterhand/internal/webviewhost"
)

type nativeEditorProbe struct {
	page   string
	send   func(ipc.Message) error
	active chan struct{}
	reply  chan ipc.Message
	closed chan struct{}
}

func (p *nativeEditorProbe) Handle(m ipc.Message) {
	if m.Type == ipc.Request {
		(&nativeTestView{send: p.send}).Handle(m)
		// The live peer probe starts only after the device view has consumed
		// its initial info, group and cached peer replies.
		var query struct{ Cached bool }
		if m.Op == "peers.list" && json.Unmarshal(m.Payload, &query) == nil && !query.Cached {
			select {
			case p.active <- struct{}{}:
			default:
			}
		}
	}
	if m.Type == ipc.EditorReply {
		p.reply <- m
	}
}

func (p *nativeEditorProbe) Close() { close(p.closed) }

type managementWindowState struct {
	iconic     bool
	foreground bool
}

func readManagementWindowState(hwnd uintptr, pid uint32) managementWindowState {
	iconic, _, _ := wv.User32DLL.NewProc("IsIconic").Call(hwnd)
	foreground, _, _ := wv.User32DLL.NewProc("GetForegroundWindow").Call()
	var owner uint32
	if foreground != 0 {
		wv.User32DLL.NewProc("GetWindowThreadProcessId").Call(foreground, uintptr(unsafe.Pointer(&owner)))
	}
	return managementWindowState{iconic: iconic != 0, foreground: owner == pid}
}

func minimizeManagementWindow(t *testing.T, hwnd uintptr, pid uint32) {
	t.Helper()
	// Match Surface.WindowAction. Posting keeps SC_MINIMIZE in the normal
	// STA queue instead of entering DefWindowProc inside a WebView2 callback.
	const scMinimize = 0xf020
	ok, _, err := wv.User32DLL.NewProc("PostMessageW").Call(hwnd, wv.WmSysCommand, scMinimize, 0)
	if ok == 0 {
		t.Fatalf("minimize management window: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		state := readManagementWindowState(hwnd, pid)
		if alive, _, _ := wv.User32DLL.NewProc("IsWindow").Call(hwnd); alive == 0 {
			t.Fatal("management window closed while minimizing")
		}
		if state.iconic && !state.foreground {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("management window did not minimize and relinquish the foreground: %+v", state)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (p *nativeEditorProbe) request(t *testing.T, stage string, request map[string]any, replyData any) {
	t.Helper()
	id := p.page + ":" + model.ID()
	request["id"] = id
	payload, err := json.Marshal(map[string]any{"node_id": "test-node", "request": request})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.send(ipc.Message{Type: ipc.EditorRequest, ID: id, Payload: payload}); err != nil {
		t.Fatal(err)
	}
	select {
	case m := <-p.reply:
		var reply struct {
			ID    string          `json:"id"`
			Data  json.RawMessage `json:"data"`
			Error string          `json:"error"`
		}
		if err := json.Unmarshal(m.Payload, &reply); err != nil {
			t.Fatalf("decode live editor reply: %v", err)
		}
		if m.ID != id || reply.ID != id || reply.Error != "" || reply.Data == nil {
			t.Fatalf("invalid live editor reply at %s: envelope=%q id=%q error=%q", stage, m.ID, reply.ID, reply.Error)
		}
		if err := json.Unmarshal(reply.Data, replyData); err != nil {
			t.Fatalf("invalid %s response: %v", stage, err)
		}
	case <-p.closed:
		t.Fatal("window disconnected before replying to the editor request")
	case <-time.After(10 * time.Second):
		t.Fatalf("%s WebView2 did not reply to the editor request", stage)
	}
}

type nativeDraft struct {
	Kind string `json:"kind"`
	ID   string `json:"draft_id"`
}

func (p *nativeEditorProbe) list(t *testing.T, stage string) []nativeDraft {
	t.Helper()
	var drafts []nativeDraft
	p.request(t, stage, map[string]any{"action": "list"}, &drafts)
	if drafts == nil {
		t.Fatalf("missing draft list at %s", stage)
	}
	return drafts
}

func startEditorProbe(t *testing.T, target activation.Target) (*nativeEditorProbe, *session, uint32, uintptr) {
	t.Helper()
	if os.Getenv("ASTERHAND_MGMT_GATE") != "1" {
		t.Skip("ASTERHAND_MGMT_GATE=1")
	}
	probe := &nativeEditorProbe{active: make(chan struct{}, 1), reply: make(chan ipc.Message, 1), closed: make(chan struct{})}
	c := New(Options{
		Launcher: platformLauncher{directory: buildManagementHost(t)}, Home: t.TempDir(), Instance: "A",
		Connect: func(page string, send func(ipc.Message) error) (Window, error) {
			probe.page, probe.send = page, send
			return probe, nil
		},
	})
	t.Cleanup(func() { _ = c.Close() })
	if err := c.Open(target); err != nil {
		t.Fatalf("launch management host: %v", err)
	}
	c.mu.Lock()
	s := c.active
	c.mu.Unlock()
	if s == nil || probe.page == "" {
		t.Fatal("management host did not connect a live editor page")
	}
	pid := s.host.(*windowsHost).child.PID
	return probe, s, pid, waitForManagedWindow(t, pid)
}

func TestManagementNativeHostMinimizedEditor(t *testing.T) {
	probe, s, pid, hwnd := startEditorProbe(t, activation.Target{})
	select {
	case <-probe.active:
	case <-s.done:
		t.Fatal("host exited before the device view became active")
	case <-time.After(10 * time.Second):
		t.Fatal("the device view did not start its live peer probe")
	}
	probe.list(t, "initial")
	minimizeManagementWindow(t, hwnd, pid)
	probe.list(t, "minimized")
	if state := readManagementWindowState(hwnd, pid); !state.iconic || state.foreground {
		t.Fatalf("editor request disturbed the minimized host: %+v", state)
	}

	wv.User32DLL.NewProc("PostMessageW").Call(hwnd, wv.WmClose, 0, 0)
	select {
	case <-s.done:
		if s.exitErr != nil {
			t.Fatal(s.exitErr)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("user close did not release the minimized host")
	}
	select {
	case <-probe.closed:
	default:
		t.Fatal("host exited without closing the page connection")
	}
}

func (p *nativeEditorProbe) waitForCommandDraft(t *testing.T) string {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		for _, draft := range p.list(t, "command load") {
			if draft.Kind == "command" && draft.ID != "" {
				return draft.ID
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("command editor did not open")
	return ""
}

func TestManagementNativeHostMinimizedDirtyClose(t *testing.T) {
	probe, s, pid, hwnd := startEditorProbe(t, activation.Target{View: "commands"})
	editor := probe.waitForCommandDraft(t)
	minimizeManagementWindow(t, hwnd, pid)
	var draft struct {
		Revision string         `json:"revision"`
		Content  map[string]any `json:"content"`
	}
	probe.request(t, "get", map[string]any{"action": "get", "editor": editor}, &draft)
	if draft.Revision == "" || draft.Content == nil {
		t.Fatal("missing command draft")
	}
	draft.Content["name"] = "pending edit"
	var result struct {
		State string `json:"state"`
	}
	probe.request(t, "update", map[string]any{
		"action": "update", "editor": editor, "expected_revision": draft.Revision, "content": draft.Content,
	}, &result)
	if state := readManagementWindowState(hwnd, pid); result.State != "editable" || !state.iconic || state.foreground {
		t.Fatalf("editing disturbed minimized host: state=%+v result=%+v", state, result)
	}

	wv.User32DLL.NewProc("PostMessageW").Call(hwnd, wv.WmClose, 0, 0)
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-s.done:
			t.Fatal("dirty draft discarded without confirmation")
		default:
		}
		visible, _, _ := wv.User32DLL.NewProc("IsWindowVisible").Call(hwnd)
		if visible != 0 && !readManagementWindowState(hwnd, pid).iconic {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("close confirmation trapped in minimized window")
}
