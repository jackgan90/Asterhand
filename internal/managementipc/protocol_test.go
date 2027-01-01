package managementipc

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
)

// The coverage manifest enumerates HTTP routes and desktop operations
// separately. A single URL may serve several actions with different access.
func TestOperationCoverage(t *testing.T) {
	data, err := os.ReadFile("../../contracts/automation-coverage.json")
	if err != nil {
		t.Fatal(err)
	}
	var c struct {
		Endpoints  map[string]string `json:"web_endpoints"`
		Operations map[string]struct {
			Endpoint string `json:"endpoint"`
			Group    string `json:"group"`
		} `json:"management_operations"`
	}
	if err := json.Unmarshal(data, &c); err != nil {
		t.Fatal(err)
	}
	browser := map[string]string{
		"POST /api/login": "human", "GET /api/session": "human", "POST /api/settings": "human",
		"POST /api/automation/editor": "drafts", "GET /api/stream": "node",
	}
	for route, group := range browser {
		if c.Endpoints[route] != group {
			t.Errorf("browser-only %s: want %s", route, group)
		}
		delete(c.Endpoints, route)
	}
	covered := map[string]bool{}
	for _, op := range Operations() {
		entry, ok := c.Operations[op.Name]
		if !ok {
			t.Errorf("duplicate or missing coverage for %s", op.Name)
		}
		delete(c.Operations, op.Name)
		if err := Validate(Message{Type: Request, ID: "1", Op: op.Name}, FromHost); err != nil {
			t.Errorf("unregistered %s: %v", op.Name, err)
		}
		if op.Group != entry.Group {
			t.Errorf("%s: class %q want %q", op.Name, op.Group, entry.Group)
		}
		if op.Path == "" {
			if op.Method != "" || entry.Endpoint != "" || op.Group != "display" || (op.Name != "shell.open_dir" && op.Name != "files.pick") {
				t.Errorf("unexpected native action %+v", op)
			}
			continue
		}
		route := op.Method + " " + op.Path
		group, ok := c.Endpoints[route]
		if !ok || entry.Endpoint != route {
			t.Errorf("unexpected route %s: %s", op.Name, route)
		}
		// Only the ordinary listing covers the default class of workers/list.
		if op.Name == "workers.interactions_list" {
			if route != "GET /api/workers/list" || op.Group != "human" {
				t.Errorf("approval queue lost human-only classification: %+v", op)
			}
			continue
		}
		if group != op.Group {
			t.Errorf("%s: HTTP class %q, desktop class %q", op.Name, group, op.Group)
		}
		covered[route] = true
	}
	for name := range c.Operations {
		t.Errorf("coverage for unknown operation %s", name)
	}
	for route := range c.Endpoints {
		if !covered[route] {
			t.Errorf("missing endpoint %s", route)
		}
	}
	if len(Operations()) != 70 {
		t.Errorf("unexpected desktop operation count %d", len(Operations()))
	}
}

func TestDirectionAndCapability(t *testing.T) {
	for _, pair := range []struct {
		m    Message
		from Direction
	}{
		{Message{Type: Initialize}, FromNode}, {Message{Type: Activate}, FromNode},
		{Message{Type: Appearance}, FromNode}, {Message{Type: Shutdown}, FromNode},
		{Message{Type: EditorRequest, ID: "draft"}, FromNode}, {Message{Type: Response, ID: "1"}, FromNode},
		{Message{Type: Ready}, FromHost}, {Message{Type: Request, Op: "node.info", ID: "1"}, FromHost},
		{Message{Type: EditorReply, ID: "draft"}, FromHost}, {Message{Type: CloseRequest}, FromHost},
		{Message{Type: CloseDecision, Payload: Body(Decision{})}, FromHost},
		{Message{Type: WindowAction, Payload: Body(WindowCommand{Action: "maximize_toggle"})}, FromHost},
	} {
		if err := Validate(pair.m, pair.from); err != nil {
			t.Errorf("%s: %v", pair.m.Type, err)
		}
		wrong := FromNode
		if pair.from == FromNode {
			wrong = FromHost
		}
		if Validate(pair.m, wrong) == nil {
			t.Errorf("accepted %s from %s", pair.m.Type, wrong)
		}
	}
	for _, domain := range []string{"nodes", "commands", "workers", "settings", "roles", "harnesses", "transfers"} {
		m := Message{Type: Changed, Payload: json.RawMessage(`{"domain":"` + domain + `"}`)}
		if Validate(m, FromNode) != nil || Validate(m, FromHost) == nil {
			t.Errorf("bad direction for %s", domain)
		}
	}
	for _, bad := range []Message{
		{Type: Chunk}, {Type: "unknown"}, {Type: EditorReply},
		{Type: Request, ID: "1", Op: "native.fetch"}, {Type: Request, ID: "1", Op: "settings.save"},
		{Type: Request, Op: "node.stop"}, {Type: Ready, Op: "node.stop"},
		{Type: WindowAction, Payload: json.RawMessage(`{"action":"exec"}`)},
		{Type: CloseDecision, Payload: json.RawMessage("{}")},
		{Type: Changed, Payload: json.RawMessage(`{"domain":"auth"}`)},
	} {
		if Validate(bad, FromHost) == nil || Validate(bad, FromNode) == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
}

func TestBrokerIDIsRestrictedToEditorTraffic(t *testing.T) {
	const id = "0526cdbd-a68c-4a61-8f20-9b4d6b7298ea:abcdefghijklmnop"
	if Validate(Message{Type: Request, ID: id, Op: "node.stop"}, FromHost) == nil ||
		Validate(Message{Type: Response, ID: id}, FromNode) == nil {
		t.Fatal("broker ID accepted on the operation channel")
	}
	if _, err := encode(header{Version, id, 1, FromNode}, Message{Type: Initialize}); err != ErrProtocol {
		t.Fatal("broker ID accepted as session")
	}
	for _, bad := range []string{":abcdefghijklmnop", "abcdefghijklmnop:", id + ":abcdefghijklmnop"} {
		if Validate(Message{Type: EditorReply, ID: bad}, FromHost) == nil ||
			Validate(Message{Type: EditorRequest, ID: bad}, FromNode) == nil {
			t.Errorf("accepted invalid broker ID %q", bad)
		}
	}
}

func TestWritesChargeWholeRequestBody(t *testing.T) {
	for _, tc := range []struct {
		op, operation string
		limit         int
	}{
		{"commands.save", "", MaxCommandBytes},
		{"automation.human_call", "commands_create", MaxCommandBytes},
		{"automation.human_call", "commands_patch", MaxCommandBytes},
		{"automation.human_call", "settings_patch", MaxRequestBytes},
		{"roles.patch", "", MaxRequestBytes},
	} {
		m := Message{Type: Request, ID: "123", Op: tc.op}
		prefix := `{"operation":"` + tc.operation + `","operation_id":"example","arguments":{"text":"`
		suffix := `"}}`
		m.Payload = []byte(prefix + strings.Repeat("<", tc.limit-len(prefix)-len(suffix)) + suffix)
		h := header{Version, "test", 1, FromHost}
		encoded, err := encode(h, m)
		if err != nil {
			t.Fatalf("rejected full-sized %s/%s: %v", tc.op, tc.operation, err)
		}
		p, err := decode(encoded)
		if err != nil || len(p.Payload) != tc.limit {
			t.Fatal("request expanded during transport", len(p.Payload), err)
		}
		m.Payload = []byte(prefix + strings.Repeat("x", tc.limit-len(prefix)-len(suffix)+1) + suffix)
		if _, err := encode(h, m); !errors.Is(err, ErrTooLarge) {
			t.Errorf("%s/%s accepted oversized body: %v", tc.op, tc.operation, err)
		}
	}
}

func TestWireVersionIdentityAndDirection(t *testing.T) {
	h := header{Version, "valid", 2, FromHost}
	payload := `{"version":1,"session":"valid","epoch":2,"from":"host","type":"ready"}`
	for _, bad := range []string{
		strings.Replace(payload, `"version":1`, `"version":2`, 1),
		strings.Replace(payload, `"epoch":2`, `"epoch":1`, 1),
		strings.Replace(payload, "valid", "stale", 1),
		strings.Replace(payload, "host", "node", 1),
		strings.Replace(payload, "ready", "shutdown", 1),
		strings.Replace(payload, "ready", "\xff", 1),
		strings.Replace(payload, `"ready"`, `"ready","unknown":1`, 1),
		payload + "{}",
	} {
		var pipe bytes.Buffer
		if err := writeFrame(&pipe, []byte(bad)); err != nil {
			t.Fatal(err)
		}
		r := receiver{reader: &pipe, expect: h}
		if _, err := r.read(); err != ErrProtocol {
			t.Errorf("expected protocol rejection for %q: %v", bad, err)
		}
	}
	for _, n := range []uint32{0, MaxFrameBytes + 1} {
		var b [4]byte
		binary.LittleEndian.PutUint32(b[:], n)
		if _, err := readFrame(bytes.NewReader(b[:])); err != ErrProtocol {
			t.Fatal("invalid length", err)
		}
	}
	if _, _, err := AcceptHost(bytes.NewReader([]byte{2, 0, 0, 0, '{'}), io.Discard); err != io.ErrUnexpectedEOF {
		t.Fatal("missing truncated frame error", err)
	}
}

func TestChunkBoundaries(t *testing.T) {
	h := header{Version, "test", 1, FromNode}
	first := piece{Total: MaxFrameBytes + 1, Data: make([]byte, pieceBytes)}
	p := packet{header: h, Message: Message{Type: Chunk}, Part: &first}
	r := receiver{expect: h}
	if _, err := r.join(p); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []piece{
		first,
		{Total: first.Total, Offset: pieceBytes + 1, Data: first.Data},
		{Total: first.Total + 1, Offset: pieceBytes, Data: first.Data},
		{Total: MaxMessageBytes + 1, Offset: pieceBytes, Data: first.Data},
		{Total: first.Total, Offset: pieceBytes, Data: first.Data[:10]},
	} {
		p.Part = &bad
		if _, err := r.join(p); err != ErrProtocol {
			t.Errorf("accepted total=%d offset=%d bytes=%d", bad.Total, bad.Offset, len(bad.Data))
		}
	}
}

func TestResponseFailureFlagRoundTrip(t *testing.T) {
	h := header{Version, "reply", 1, FromNode}
	for _, op := range []string{"desktop.settings_get", "desktop.capture_get", "diagnostics.get"} {
		for _, failed := range []bool{false, true} {
			m := Message{Type: Response, ID: "reply", Op: op, Failed: failed, Payload: json.RawMessage(`{"error":"conflict","error_key":"err.management.busy"}`)}
			data, err := encode(h, m)
			if err != nil {
				t.Fatal(err)
			}
			var pipe bytes.Buffer
			if err := writeFrame(&pipe, data); err != nil {
				t.Fatal(err)
			}
			r := receiver{reader: &pipe, expect: h}
			got, err := r.read()
			if err != nil || got.Failed != failed || !bytes.Equal(got.Payload, m.Payload) {
				t.Fatalf("%s: %+v %v", op, got, err)
			}
		}
	}
	if Validate(Message{Type: Request, ID: "reply", Op: "node.info", Failed: true}, FromHost) != ErrProtocol {
		t.Fatal("request accepted a response failure marker")
	}
}
