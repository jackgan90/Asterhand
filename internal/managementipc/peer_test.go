package managementipc

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

func pair(t *testing.T) (*Peer, *Peer) {
	t.Helper()
	a, b := net.Pipe()
	t.Cleanup(func() { a.Close() })
	t.Cleanup(func() { b.Close() })
	for _, side := range []net.Conn{a, b} {
		if err := side.SetDeadline(time.Now().Add(15 * time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	node := NewNode(a, a, "test-session", 3)
	t.Cleanup(func() { node.Close() })
	if err := node.Send(Message{Type: Shutdown}); err != ErrProtocol {
		t.Fatalf("missing initialize: %v", err)
	}
	init := Message{Type: Initialize, Payload: Body(Initialization{Home: "node-a", ProtectedRoots: []string{"group"}})}
	submit(t, node, init)
	host, m, err := AcceptHost(b, b)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { host.Close() })
	if m.Type != Initialize || !bytes.Equal(m.Payload, init.Payload) {
		t.Fatal("initialization lost")
	}
	if err := node.Send(init); err != ErrProtocol {
		t.Fatalf("repeated initialize: %v", err)
	}
	submit(t, host, Message{Type: Ready})
	receive(t, node, Message{Type: Ready})
	if err := host.Send(Message{Type: Ready}); err != ErrProtocol {
		t.Fatalf("repeated ready: %v", err)
	}
	return node, host
}

func submit(t *testing.T, p *Peer, m Message) {
	t.Helper()
	if err := p.Send(m); err != nil {
		t.Fatalf("send %s: %v", m.Type, err)
	}
}

func receive(t *testing.T, p *Peer, want Message) {
	t.Helper()
	got, err := p.Read()
	if err != nil {
		t.Fatalf("read %s: %v", want.Type, err)
	}
	if got.Type != want.Type || got.Op != want.Op || got.ID != want.ID || !bytes.Equal(got.Payload, want.Payload) {
		t.Fatalf("got %s/%s/%s (%d bytes), want %s/%s/%s (%d bytes)", got.Type, got.Op, got.ID, len(got.Payload), want.Type, want.Op, want.ID, len(want.Payload))
	}
}

// net.Pipe has no buffering. Consume only the length prefix, leaving the
// writer blocked on the very first chunk body while control traffic arrives.
func pauseOnFirstFrame(t *testing.T, p *Peer) {
	t.Helper()
	var b [4]byte
	if _, err := io.ReadFull(p.in.reader, b[:]); err != nil {
		t.Fatal(err)
	}
	if n := binary.LittleEndian.Uint32(b[:]); n == 0 || n > MaxFrameBytes {
		t.Fatalf("bad frame size %d", n)
	}
	p.in.reader = io.MultiReader(bytes.NewReader(b[:]), p.in.reader)
}

func TestTwoMiBMessageAndShutdownBypassFullLane(t *testing.T) {
	node, host := pair(t)
	big := Message{Type: Response, ID: "logs", Payload: json.RawMessage(`""`)}
	base, err := encode(node.source, big)
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Repeat("x", MaxMessageBytes-len(base))
	big.Payload = []byte(`"` + text + `"`)
	oversized := big
	oversized.Payload = []byte(`"` + text + `!"`)
	if err := node.Send(oversized); err != ErrTooLarge {
		t.Fatalf("accepted message over 2 MiB: %v", err)
	}
	submit(t, node, big)
	pauseOnFirstFrame(t, host)
	changed := Message{Type: Changed, Payload: json.RawMessage(`{"domain":"commands"}`)}
	for range cap(node.normal) {
		submit(t, node, changed)
	}
	if err := node.Send(changed); err != ErrQueueFull {
		t.Fatal("normal lane must be bounded", err)
	}
	shutdown := Message{Type: Shutdown}
	submit(t, node, shutdown)
	receive(t, host, shutdown)
	receive(t, host, big)
	for range cap(node.normal) {
		receive(t, host, changed)
	}
}

func TestApprovalStopAndWindowControlInterruptLargeSave(t *testing.T) {
	node, host := pair(t)
	save := Message{Type: Request, ID: "save", Op: "commands.save", Payload: []byte(`{"source":"` + strings.Repeat("界", 330000) + `"}`)}
	submit(t, host, save)
	pauseOnFirstFrame(t, node)
	urgent := []Message{
		{Type: CloseRequest},
		{Type: CloseDecision, Payload: Body(Decision{Allow: false})},
		{Type: WindowAction, Payload: Body(WindowCommand{Action: "minimize"})},
		{Type: Request, ID: "batch", Op: "commands.stop_all", Payload: []byte(`{"ids":"` + strings.Repeat("a", MaxFrameBytes) + `"}`)},
		{Type: Request, ID: "one", Op: "commands.stop"},
		{Type: Request, ID: "worker", Op: "workers.action", Payload: json.RawMessage(`{"action":"stop"}`)},
		{Type: Request, ID: "approve", Op: "workers.interaction_decide"},
		{Type: Request, ID: "join", Op: "group.join_decision"},
		{Type: Request, ID: "end", Op: "node.stop"},
	}
	for _, m := range urgent {
		submit(t, host, m)
	}
	for _, m := range urgent {
		receive(t, node, m)
	}
	receive(t, node, save)
}

func TestEditorAndNativeMessages(t *testing.T) {
	node, host := pair(t)
	id := "0526cdbd-a68c-4a61-8f20-9b4d6b7298ea:" + rand.Text()
	query := Message{Type: EditorRequest, ID: id, Payload: json.RawMessage(`{"operation":"drafts_get"}`)}
	submit(t, node, query)
	receive(t, host, query)
	reply := Message{Type: EditorReply, ID: query.ID, Payload: []byte(`{"draft":"` + strings.Repeat("m", 2*MaxFrameBytes) + `"}`)}
	submit(t, host, reply)
	receive(t, node, reply)
	for _, kind := range []string{NativeDrag, FilePick} {
		selection := Selection{Items: []FileItem{{Name: "alpha.txt", Size: 5}}}
		m := Message{Type: kind, ID: "selection", Payload: Body(selection)}
		submit(t, host, m)
		receive(t, node, m)
		selection.Items[0].RefID = "opaque_item"
		if kind == NativeDrag {
			selection.DropRefID = "opaque_drop"
		}
		m.Payload = Body(selection)
		submit(t, node, m)
		receive(t, host, m)
	}
}

func TestWrittenAndSessionTeardown(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var stream bytes.Buffer
	node := NewNode(bytes.NewReader(nil), &stream, "s", 1)
	t.Cleanup(func() { node.Close() })
	for _, m := range []Message{{Type: Initialize}, {Type: Shutdown}} {
		if err := node.SendAndWait(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	host, _, err := AcceptHost(&stream, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { host.Close() })
	receive(t, host, Message{Type: Shutdown})
	if _, err := host.Read(); err != io.EOF {
		t.Fatal("missing EOF", err)
	}
	select {
	case <-host.Done():
	default:
		t.Fatal("peer remained open after EOF")
	}
	if err := host.Send(Message{Type: Ready}); err != io.ErrClosedPipe {
		t.Fatalf("write after close: %v", err)
	}
}
