package hostipc

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/editors"
	commandswire "github.com/jackgan90/Asterhand/internal/localcommands/wire"
	notifwire "github.com/jackgan90/Asterhand/internal/notifications/wire"
)

const (
	testSession = "session-1234567890"
	testID      = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
)

type v1GoldenCase struct {
	name     string
	kind     Kind
	fromHost bool
	bothDirs bool
	rawJSON  string
}

const compatBaseJSON = `"version":1,"session":"` + testSession + `"`

var goldenV1Cases = []v1GoldenCase{
	// Lifecycle & appearance
	{
		name:     "initialize_full",
		kind:     Initialize,
		fromHost: false,
		rawJSON:  `{` + compatBaseJSON + `,"kind":"initialize","epoch":1,"revision":3,"text":"draft","theme":"star","locale":"zh-CN","home":"C:/home","app_version":"1.2.3","source":"abc123","recovered":true}`,
	},
	{
		name:     "initialize_minimal_no_locale",
		kind:     Initialize,
		fromHost: false,
		rawJSON:  `{` + compatBaseJSON + `,"kind":"initialize","epoch":1,"theme":"frost","home":"C:/home","app_version":"1.2.3","source":"abc123"}`,
	},
	{
		name:     "ready",
		kind:     Ready,
		fromHost: true,
		rawJSON:  `{` + compatBaseJSON + `,"kind":"ready","app_version":"1.2.3","source":"abc123","runtime":"webview2"}`,
	},
	{
		name:     "theme",
		kind:     Theme,
		fromHost: false,
		rawJSON:  `{` + compatBaseJSON + `,"kind":"theme","request":4,"theme":"frost"}`,
	},
	{
		name:     "locale",
		kind:     Locale,
		fromHost: false,
		rawJSON:  `{` + compatBaseJSON + `,"kind":"locale","request":5,"locale":"en-US"}`,
	},
	{
		name:     "state",
		kind:     State,
		fromHost: true,
		rawJSON:  `{` + compatBaseJSON + `,"kind":"state","request":6,"code":"ok","visible":true}`,
	},
	{
		name:     "failure",
		kind:     Failure,
		fromHost: true,
		rawJSON:  `{` + compatBaseJSON + `,"kind":"failure","code":"init_failed"}`,
	},
	{
		name:     "quit",
		kind:     Quit,
		fromHost: false,
		rawJSON:  `{` + compatBaseJSON + `,"kind":"quit"}`,
	},

	// Draft editor & snapshots
	{
		name:     "toggle",
		kind:     Toggle,
		fromHost: false,
		rawJSON:  `{` + compatBaseJSON + `,"kind":"toggle","request":7,"visible":true}`,
	},
	{
		name:     "snapshot",
		kind:     Snapshot,
		fromHost: false,
		rawJSON:  `{` + compatBaseJSON + `,"kind":"snapshot","request":8,"revision":2}`,
	},
	{
		name:     "snapshot_done",
		kind:     SnapshotDone,
		fromHost: true,
		rawJSON:  `{` + compatBaseJSON + `,"kind":"snapshot_done","request":8,"sequence":4,"epoch":1,"revision":2}`,
	},
	{
		name:     "edit",
		kind:     Edit,
		fromHost: true,
		rawJSON:  `{` + compatBaseJSON + `,"kind":"edit","sequence":2,"epoch":1,"revision":1,"text":"hello"}`,
	},
	{
		name:     "edit_empty_text",
		kind:     Edit,
		fromHost: true,
		rawJSON:  `{` + compatBaseJSON + `,"kind":"edit","sequence":3,"epoch":1}`,
	},
	{
		name:     "accepted",
		kind:     Accepted,
		fromHost: false,
		rawJSON:  `{` + compatBaseJSON + `,"kind":"accepted","sequence":2,"epoch":1,"revision":5}`,
	},

	// Strict navigation, completion, and activation diagnostics
	{
		name:     "open_quick_input",
		kind:     OpenQuickInput,
		fromHost: false,
		rawJSON:  `{` + compatBaseJSON + `,"kind":"quick_input","request":9}`,
	},
	{
		name:     "review_approvals",
		kind:     ReviewApprovals,
		fromHost: false,
		rawJSON:  `{` + compatBaseJSON + `,"kind":"review_approvals","request":10}`,
	},
	{
		name:     "open_workspace",
		kind:     OpenWorkspace,
		fromHost: false,
		rawJSON:  `{` + compatBaseJSON + `,"kind":"open_workspace","request":11}`,
	},
	{
		name:     "open_inbox",
		kind:     OpenInbox,
		fromHost: false,
		rawJSON:  `{` + compatBaseJSON + `,"kind":"open_inbox","request":12}`,
	},
	{
		name:     "reply_completed",
		kind:     ReplyCompleted,
		fromHost: false,
		rawJSON:  `{` + compatBaseJSON + `,"kind":"reply_completed"}`,
	},
	{
		name:     "activation_progress",
		kind:     ActivationProgress,
		fromHost: true,
		rawJSON:  `{` + compatBaseJSON + `,"kind":"activation_progress","request":13,"activation":{"received_us":10,"first_show":true,"samples":[{"stage":"shown","at_us":20,"visible":true}]}}`,
	},

	// Chat bridge
	{
		name:     "chat_call",
		kind:     ChatCall,
		fromHost: true,
		rawJSON:  `{` + compatBaseJSON + `,"kind":"chat_call","sequence":1,"epoch":1,"revision":2,"chat_id":"` + testID + `","chat":{"action":"hello","target":{"node_id":"","role_id":""}}}`,
	},
	{
		name:     "chat_result",
		kind:     ChatResult,
		fromHost: false,
		rawJSON:  `{` + compatBaseJSON + `,"kind":"chat_result","chat_id":"` + testID + `","chat_reply":{"response":{"prompt":{"mode":"","state":""},"target":{"node_id":"","role_id":""},"capabilities":{"history":false,"streaming":false,"cancellation":false,"durable_receipts":false},"can_send":false,"busy":false},"selected":"` + testID + `"}}`,
	},
	{
		name:     "chat_changed",
		kind:     ChatChanged,
		fromHost: false,
		rawJSON:  `{` + compatBaseJSON + `,"kind":"chat_changed","chat_id":"` + testID + `"}`,
	},
	{
		name:     "chat_changed_empty",
		kind:     ChatChanged,
		fromHost: false,
		rawJSON:  `{` + compatBaseJSON + `,"kind":"chat_changed"}`,
	},

	// Local commands & log window
	{
		name:     "command_call_list",
		kind:     CommandCall,
		fromHost: true,
		rawJSON:  `{` + compatBaseJSON + `,"kind":"command_call","epoch":1,"command_request_id":"` + testID + `","command":{"action":"list"}}`,
	},
	{
		name:     "command_call_logs_with_anchor",
		kind:     CommandCall,
		fromHost: true,
		rawJSON:  `{` + compatBaseJSON + `,"kind":"command_call","epoch":1,"command_request_id":"` + testID + `","command":{"action":"logs","command_id":"` + testID + `"},"window_anchor":{"x":120,"y":-40}}`,
	},
	{
		name:     "command_result",
		kind:     CommandResult,
		fromHost: false,
		rawJSON:  `{` + compatBaseJSON + `,"kind":"command_result","command_request_id":"` + testID + `","command_reply":{"started":true}}`,
	},
	{
		name:     "open_log",
		kind:     OpenLog,
		fromHost: false,
		rawJSON:  `{` + compatBaseJSON + `,"kind":"open_log","request":14,"run_id":"` + testID + `","window_id":"` + testID + `","window_anchor":{"x":10,"y":20}}`,
	},
	{
		name:     "open_log_no_run_or_anchor",
		kind:     OpenLog,
		fromHost: false,
		rawJSON:  `{` + compatBaseJSON + `,"kind":"open_log","request":15,"window_id":"` + testID + `"}`,
	},
	{
		name:     "log_progress",
		kind:     LogProgress,
		fromHost: true,
		rawJSON:  `{` + compatBaseJSON + `,"kind":"log_progress","log_event":{"id":"` + testID + `","stage":"window_shown","elapsed_ms":42,"code":"ok"}}`,
	},

	// Live editors
	{
		name:     "editor_call",
		kind:     EditorCall,
		fromHost: false,
		rawJSON:  `{` + compatBaseJSON + `,"kind":"editor_call","request":16,"editor":{"node_id":"node-1","request":{"id":"cmd-1","action":"list"}}}`,
	},
	{
		name:     "editor_result",
		kind:     EditorResult,
		fromHost: true,
		rawJSON:  `{` + compatBaseJSON + `,"kind":"editor_result","request":16,"editor_reply":{"id":"cmd-1","data":{"ok":true}}}`,
	},

	// Notifications
	{
		name:     "notification_frame",
		kind:     NotificationFrame,
		fromHost: false,
		rawJSON:  `{` + compatBaseJSON + `,"kind":"notification_frame","notifications":{"revision":1,"cards":[],"theme":"star","locale":"en-US"}}`,
	},
	{
		name:     "notification_event",
		kind:     NotificationEvent,
		fromHost: true,
		rawJSON:  `{` + compatBaseJSON + `,"kind":"notification_event","notification":{"kind":"dismiss","id":1}}`,
	},

	// Screen capture (bidirectional)
	{
		name:     "capture_from_host",
		kind:     Capture,
		fromHost: true,
		bothDirs: true,
		rawJSON:  `{` + compatBaseJSON + `,"kind":"capture","capture":{"op":"end","id":"capture-12345","focus":{"initial":"editor","verified":"editor","recovery":"restored"}}}`,
	},
	{
		name:     "capture_from_parent",
		kind:     Capture,
		fromHost: false,
		bothDirs: true,
		rawJSON:  `{` + compatBaseJSON + `,"kind":"capture","capture":{"op":"screen","id":"capture-12345"}}`,
	},
	{
		name:     "capture_bidirectional_cancel_host",
		kind:     Capture,
		fromHost: true,
		bothDirs: true,
		rawJSON:  `{` + compatBaseJSON + `,"kind":"capture","capture":{"op":"cancel","id":"capture-12345"}}`,
	},
	{
		name:     "capture_bidirectional_cancel_parent",
		kind:     Capture,
		fromHost: false,
		bothDirs: true,
		rawJSON:  `{` + compatBaseJSON + `,"kind":"capture","capture":{"op":"cancel","id":"capture-12345"}}`,
	},
}

func frameRaw(body []byte) *bytes.Buffer {
	var buf bytes.Buffer
	_ = binary.Write(&buf, binary.LittleEndian, uint32(len(body)))
	buf.Write(body)
	return &buf
}

func unframeBody(t *testing.T, framed []byte) []byte {
	t.Helper()
	if len(framed) < 4 {
		t.Fatalf("short frame: %d bytes", len(framed))
	}
	size := binary.LittleEndian.Uint32(framed[:4])
	if int(size) != len(framed)-4 {
		t.Fatalf("length prefix %d != body length %d", size, len(framed)-4)
	}
	return framed[4:]
}

func decodeJSONMap(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal json %s: %v", raw, err)
	}
	return out
}

func TestCompatV1GoldenRoundTripAllKinds(t *testing.T) {
	covered := make(map[Kind]bool, len(kindValidators))
	for _, tc := range goldenV1Cases {
		covered[tc.kind] = true
		t.Run(tc.name, func(t *testing.T) {
			got, err := Read(frameRaw([]byte(tc.rawJSON)), tc.fromHost)
			if err != nil {
				t.Fatalf("Read(%s, fromHost=%v) error: %v", tc.name, tc.fromHost, err)
			}
			if got.Kind != tc.kind {
				t.Fatalf("Kind = %q, want %q", got.Kind, tc.kind)
			}
			if err := got.Validate(tc.fromHost); err != nil {
				t.Fatalf("Validate(%s, fromHost=%v) error: %v", tc.name, tc.fromHost, err)
			}
			var out bytes.Buffer
			if err := Write(&out, got, tc.fromHost); err != nil {
				t.Fatalf("Write(%s, fromHost=%v) error: %v", tc.name, tc.fromHost, err)
			}
			gotBody := unframeBody(t, out.Bytes())
			wantMap := decodeJSONMap(t, []byte(tc.rawJSON))
			gotMap := decodeJSONMap(t, gotBody)
			if !reflect.DeepEqual(wantMap, gotMap) {
				t.Fatalf("flat v1 wire mismatch:\nwant: %s\ngot:  %s", tc.rawJSON, gotBody)
			}
		})
	}
	if len(covered) != len(kindValidators) {
		for k := range kindValidators {
			if !covered[k] {
				t.Errorf("kind %q missing from golden v1 cases", k)
			}
		}
	}
}

func TestCompatV1WrongDirectionRejected(t *testing.T) {
	seen := make(map[Kind]bool)
	for _, tc := range goldenV1Cases {
		if tc.bothDirs || seen[tc.kind] {
			continue
		}
		seen[tc.kind] = true
		t.Run(string(tc.kind), func(t *testing.T) {
			msg, err := Read(frameRaw([]byte(tc.rawJSON)), tc.fromHost)
			if err != nil {
				t.Fatalf("valid read failed: %v", err)
			}
			if err := msg.Validate(!tc.fromHost); err != ErrProtocol {
				t.Fatalf("Validate(wrong dir) = %v, want ErrProtocol", err)
			}
			var buf bytes.Buffer
			if err := Write(&buf, msg, !tc.fromHost); err != ErrProtocol || buf.Len() != 0 {
				t.Fatalf("Write(wrong dir) = %v (len=%d), want ErrProtocol", err, buf.Len())
			}
			if _, err := Read(frameRaw([]byte(tc.rawJSON)), !tc.fromHost); err != ErrProtocol {
				t.Fatalf("Read(wrong dir) = %v, want ErrProtocol", err)
			}
		})
	}
	// Capture direction-specific operations.
	for _, tc := range []struct {
		name     string
		fromHost bool
		packet   CapturePacket
	}{
		{"host_only_hidden_from_parent", false, CapturePacket{Op: "hidden", ID: "capture-12345"}},
		{"host_only_prepared_from_parent", false, CapturePacket{Op: "prepared", ID: "capture-12345"}},
		{"host_only_record_ready_from_parent", false, CapturePacket{Op: "record_ready", ID: "capture-12345", Token: testID}},
		{"parent_only_screen_from_host", true, CapturePacket{Op: "screen", ID: "capture-12345"}},
		{"parent_only_hide_from_host", true, CapturePacket{Op: "hide", ID: "capture-12345"}},
		{"parent_only_record_progress_from_host", true, CapturePacket{Op: "record_progress", ID: "capture-12345", Token: testID, Total: 100, Offset: 10}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := Message{Version: Version, Session: testSession, Kind: Capture, Capture: &tc.packet}
			if err := m.Validate(tc.fromHost); err != ErrProtocol {
				t.Fatalf("Capture %s accepted: %v", tc.name, err)
			}
		})
	}
}

type fieldMutator struct {
	name   string
	bit    fieldMask
	mutate func(*Message)
}

func allFieldMutators() []fieldMutator {
	return []fieldMutator{
		{"Capture", fieldCapture, func(m *Message) { m.Capture = &CapturePacket{Op: "cancel", ID: "capture-12345"} }},
		{"Notifications", fieldNotifications, func(m *Message) {
			m.Notifications = &notifwire.Snapshot{Revision: 1, Theme: "star", Locale: "en-US"}
		}},
		{"Notification", fieldNotification, func(m *Message) { m.Notification = &notifwire.Event{Kind: "hover"} }},
		{"RunID", fieldRunID, func(m *Message) { m.RunID = testID }},
		{"Request", fieldRequest, func(m *Message) { m.Request = 99 }},
		{"Sequence", fieldSequence, func(m *Message) { m.Sequence = 99 }},
		{"Epoch", fieldEpoch, func(m *Message) { m.Epoch = 99 }},
		{"Revision", fieldRevision, func(m *Message) { m.Revision = 99 }},
		{"Text", fieldText, func(m *Message) { m.Text = "payload" }},
		{"Theme", fieldTheme, func(m *Message) { m.Theme = "star" }},
		{"Locale", fieldLocale, func(m *Message) { m.Locale = "en-US" }},
		{"Home", fieldHome, func(m *Message) { m.Home = "C:/home" }},
		{"AppVersion", fieldAppVersion, func(m *Message) { m.AppVersion = "1.0.0" }},
		{"Source", fieldSource, func(m *Message) { m.Source = "src" }},
		{"Runtime", fieldRuntime, func(m *Message) { m.Runtime = "rt" }},
		{"Code", fieldCode, func(m *Message) { m.Code = "err_code" }},
		{"Visible", fieldVisible, func(m *Message) { m.Visible = true }},
		{"Recovered", fieldRecovered, func(m *Message) { m.Recovered = true }},
		{"ChatID", fieldChatID, func(m *Message) { m.ChatID = testID }},
		{"Chat", fieldChat, func(m *Message) { m.Chat = &wire.Request{Action: "hello"} }},
		{"ChatReply", fieldChatReply, func(m *Message) { m.ChatReply = &ChatReply{} }},
		{"CommandID", fieldCommandID, func(m *Message) { m.CommandID = testID }},
		{"Command", fieldCommand, func(m *Message) { m.Command = &commandswire.Request{Action: "list"} }},
		{"CommandReply", fieldCommandReply, func(m *Message) { m.CommandReply = &commandswire.Response{} }},
		{"WindowID", fieldWindowID, func(m *Message) { m.WindowID = testID }},
		{"Anchor", fieldAnchor, func(m *Message) { m.Anchor = &WindowAnchor{X: 1, Y: 2} }},
		{"LogEvent", fieldLogEvent, func(m *Message) {
			m.LogEvent = &LogWindowEvent{ID: testID, Stage: "window_shown", ElapsedMS: 1}
		}},
		{"Activation", fieldActivation, func(m *Message) {
			m.Activation = &ActivationTrace{ReceivedMicros: 1, Samples: []ActivationSample{{Stage: ActivationShown, AtMicros: 2}}}
		}},
		{"Editor", fieldEditor, func(m *Message) {
			m.Editor = &EditorRequest{Node: "node-1", Command: editors.Command{ID: "cmd-1", Action: "list"}}
		}},
		{"EditorReply", fieldEditorReply, func(m *Message) { m.EditorReply = &editors.Reply{ID: "cmd-1"} }},
	}
}

func TestCompatV1PresentFieldsCoversAllMessageFields(t *testing.T) {
	msgType := reflect.TypeOf(Message{})
	const envelopeFields = 3 // Version, Session, Kind
	mutators := allFieldMutators()
	if len(mutators) != msgType.NumField()-envelopeFields {
		t.Fatalf("mutator count %d != Message non-envelope fields %d", len(mutators), msgType.NumField()-envelopeFields)
	}
	var seen fieldMask
	for _, fm := range mutators {
		if _, ok := msgType.FieldByName(fm.name); !ok {
			t.Fatalf("Message struct missing field %q", fm.name)
		}
		var m Message
		fm.mutate(&m)
		mask := presentFields(m)
		if mask != fm.bit || mask == 0 || seen&mask != 0 {
			t.Fatalf("field %q produced mask %b, want unique bit %b", fm.name, mask, fm.bit)
		}
		seen |= mask
	}
}

func TestCompatV1ForeignFieldMatrix(t *testing.T) {
	mutators := allFieldMutators()
	tested := make(map[Kind]bool, len(kindValidators))
	for _, tc := range goldenV1Cases {
		if tested[tc.kind] {
			continue
		}
		tested[tc.kind] = true
		spec := kindValidators[tc.kind]
		t.Run(string(tc.kind), func(t *testing.T) {
			base, err := Read(frameRaw([]byte(tc.rawJSON)), tc.fromHost)
			if err != nil {
				t.Fatalf("base golden invalid: %v", err)
			}
			for _, fm := range mutators {
				if spec.allowed&fm.bit != 0 {
					continue
				}
				m := base
				fm.mutate(&m)
				if err := m.Validate(tc.fromHost); err != ErrProtocol {
					t.Fatalf("kind %q accepted foreign field %s", tc.kind, fm.name)
				}
			}
		})
	}
	if len(tested) != len(kindValidators) {
		t.Fatalf("tested %d kinds, want %d", len(tested), len(kindValidators))
	}
}

func TestCompatV1ConditionalAnchorAndOptionalFields(t *testing.T) {
	anchor := &WindowAnchor{X: 100, Y: 200}
	for _, action := range []string{"list", "status", "stop", "settings", "launch"} {
		req := &commandswire.Request{Action: action, ID: testID}
		if action == "list" {
			req.ID = ""
		}
		if action == "stop" {
			req.RunID = testID
		}
		if action == "launch" {
			req.Revision, req.Sequence = testID, 1
		}
		m := Message{Version: Version, Session: testSession, Kind: CommandCall, Epoch: 1, CommandID: testID, Command: req, Anchor: anchor}
		if m.Validate(true) != ErrProtocol {
			t.Fatalf("CommandCall(%s) accepted Anchor", action)
		}
	}
	logsCall := Message{
		Version: Version, Session: testSession, Kind: CommandCall, Epoch: 1, CommandID: testID,
		Command: &commandswire.Request{Action: "logs", ID: testID}, Anchor: anchor,
	}
	if err := logsCall.Validate(true); err != nil {
		t.Fatalf("CommandCall(logs) with valid Anchor failed: %v", err)
	}
	logsCall.Anchor = &WindowAnchor{X: (1 << 24) + 1}
	if logsCall.Validate(true) != ErrProtocol {
		t.Fatal("CommandCall(logs) accepted out-of-bounds Anchor")
	}
	// Verify baseline-accepted optional control fields stay accepted.
	for _, tc := range []struct {
		name     string
		fromHost bool
		msg      Message
	}{
		{"state_visible_and_code", true, Message{Version: Version, Session: testSession, Kind: State, Request: 1, Visible: true, Code: "ready"}},
		{"toggle_visible", false, Message{Version: Version, Session: testSession, Kind: Toggle, Request: 2, Visible: true}},
		{"failure_code_and_request", true, Message{Version: Version, Session: testSession, Kind: Failure, Request: 3, Code: "boom"}},
		{"accepted_revision", false, Message{Version: Version, Session: testSession, Kind: Accepted, Epoch: 1, Sequence: 2, Revision: 3}},
		{"snapshot_done_revision", true, Message{Version: Version, Session: testSession, Kind: SnapshotDone, Request: 4, Epoch: 1, Sequence: 2, Revision: 3}},
	} {
		if err := tc.msg.Validate(tc.fromHost); err != nil {
			t.Fatalf("%s rejected: %v", tc.name, err)
		}
	}
}

func TestCompatV1OversizedChatResultDegradation(t *testing.T) {
	target := wire.Target{Node: testID, Role: wire.DefaultRole}
	meta := wire.Image{ID: "file_1234567890abcdef", Name: strings.Repeat("&", 200), Kind: "file", Format: "file", SHA256: strings.Repeat("a", 64)}
	row := wire.Message{Role: "user", ID: "message-1234567890"}
	for range wire.MaxImages {
		row.Blocks = append(row.Blocks, wire.Block{Type: "file", Image: &meta})
	}
	page := &wire.Page{}
	for range 50 {
		page.Messages = append(page.Messages, row)
	}
	reply := &ChatReply{Selected: testID, Response: wire.Response{Target: target, Page: page}}
	msg := Message{Version: Version, Session: testSession, Kind: ChatResult, ChatID: testID, ChatReply: reply}

	var pipe bytes.Buffer
	if err := Write(&pipe, msg, false); err != nil {
		t.Fatalf("oversized ChatResult page degradation failed: %v", err)
	}
	if reply.Response.Page != page {
		t.Fatal("Write mutated caller's ChatReply.Response.Page")
	}
	got, err := Read(&pipe, false)
	if err != nil {
		t.Fatalf("Read degraded ChatResult failed: %v", err)
	}
	if got.ChatReply == nil || got.ChatReply.Selected != testID || got.ChatReply.Response.Target != target {
		t.Fatalf("degraded ChatResult lost metadata: %+v", got.ChatReply)
	}
	if got.ChatReply.Response.Page != nil || got.ChatReply.Response.Error == nil ||
		got.ChatReply.Response.Error.Code != "unavailable" ||
		got.ChatReply.Response.Error.MessageKey != "err.chatbridge.page_oversized" {
		t.Fatalf("unexpected degraded error response: %+v", got.ChatReply.Response)
	}

	// Non-page oversized ChatResult must fail without writing any bytes.
	nonPage := Message{
		Version: Version, Session: testSession, Kind: ChatResult, ChatID: testID,
		ChatReply: &ChatReply{ClearImageIDs: make([]string, 4000)},
	}
	for i := range nonPage.ChatReply.ClearImageIDs {
		nonPage.ChatReply.ClearImageIDs[i] = testID
	}
	var out bytes.Buffer
	if err := Write(&out, nonPage, false); err != ErrProtocol || out.Len() != 0 {
		t.Fatalf("oversized non-page ChatResult = (%v, %d bytes), want (ErrProtocol, 0)", err, out.Len())
	}

	// Oversized non-ChatResult must also fail without writing any bytes.
	bigCmd := Message{
		Version: Version, Session: testSession, Kind: CommandResult, CommandID: testID,
		CommandReply: &commandswire.Response{Log: json.RawMessage(`"` + strings.Repeat("x", MaxFrameBytes) + `"`)},
	}
	if err := Write(&out, bigCmd, false); err != ErrProtocol || out.Len() != 0 {
		t.Fatalf("oversized CommandResult = (%v, %d bytes), want (ErrProtocol, 0)", err, out.Len())
	}
}

func TestCompatV1FramingAndEnvelopeSafety(t *testing.T) {
	// Valid paired surrogate roundtrips.
	pairedJSON := `{"version":1,"session":"` + testSession + `","kind":"edit","epoch":1,"sequence":1,"text":"\ud83d\ude00"}`
	got, err := Read(frameRaw([]byte(pairedJSON)), true)
	if err != nil || got.Text != "😀" {
		t.Fatalf("paired surrogate failed: text=%q err=%v", got.Text, err)
	}

	// Framing & JSON decode rejections.
	badFrames := []struct {
		name     string
		fromHost bool
		raw      []byte
	}{
		{"unpaired_high_surrogate", true, []byte(`{"version":1,"session":"` + testSession + `","kind":"edit","epoch":1,"sequence":1,"text":"\ud800"}`)},
		{"unpaired_low_surrogate", true, []byte(`{"version":1,"session":"` + testSession + `","kind":"edit","epoch":1,"sequence":1,"text":"\udc00"}`)},
		{"reversed_surrogate_pair", true, []byte(`{"version":1,"session":"` + testSession + `","kind":"edit","epoch":1,"sequence":1,"text":"\udc00\ud800"}`)},
		{"truncated_unicode_escape", true, []byte(`{"version":1,"session":"` + testSession + `","kind":"edit","epoch":1,"sequence":1,"text":"\u123"}`)},
		{"invalid_utf8", true, append([]byte(`{"version":1,"session":"`+testSession+`","kind":"edit","epoch":1,"sequence":1,"text":"`), 0xff, '"', '}')},
		{"unknown_json_field", true, []byte(`{"version":1,"session":"` + testSession + `","kind":"state","extra":1}`)},
		{"trailing_object", true, []byte(`{"version":1,"session":"` + testSession + `","kind":"state"}{}`)},
		{"trailing_number", true, []byte(`{"version":1,"session":"` + testSession + `","kind":"state"} 1`)},
		{"trailing_null", true, []byte(`{"version":1,"session":"` + testSession + `","kind":"state"} null`)},
	}
	for _, tc := range badFrames {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Read(frameRaw(tc.raw), tc.fromHost); err != ErrProtocol {
				t.Fatalf("Read(%s) = %v, want ErrProtocol", tc.name, err)
			}
		})
	}

	// Zero-length and oversized frame headers.
	for _, size := range []uint32{0, MaxFrameBytes + 1} {
		var hdr bytes.Buffer
		_ = binary.Write(&hdr, binary.LittleEndian, size)
		if _, err := Read(&hdr, true); err != ErrProtocol {
			t.Fatalf("Read(size=%d) = %v, want ErrProtocol", size, err)
		}
	}

	// Stage 1 global envelope & string length bounds.
	badMsgs := []struct {
		name     string
		fromHost bool
		msg      Message
	}{
		{"bad_version", true, Message{Version: 2, Session: testSession, Kind: State}},
		{"short_session", true, Message{Version: Version, Session: strings.Repeat("s", 15), Kind: State}},
		{"long_session", true, Message{Version: Version, Session: strings.Repeat("s", 65), Kind: State}},
		{"unknown_kind", true, Message{Version: Version, Session: testSession, Kind: "unknown"}},
		{"carriage_return_text", true, Message{Version: Version, Session: testSession, Kind: Edit, Epoch: 1, Sequence: 1, Text: "a\rb"}},
		{"oversized_text", true, Message{Version: Version, Session: testSession, Kind: Edit, Epoch: 1, Sequence: 1, Text: strings.Repeat("a", MaxTextBytes+1)}},
		{"oversized_home", false, Message{Version: Version, Session: testSession, Kind: Initialize, Epoch: 1, Home: strings.Repeat("h", 32769), AppVersion: "1", Source: "s", Theme: "star"}},
		{"oversized_app_version", true, Message{Version: Version, Session: testSession, Kind: Ready, AppVersion: strings.Repeat("v", 65), Source: "s", Runtime: "r"}},
		{"oversized_source", true, Message{Version: Version, Session: testSession, Kind: Ready, AppVersion: "1", Source: strings.Repeat("s", 65), Runtime: "r"}},
		{"oversized_runtime", true, Message{Version: Version, Session: testSession, Kind: Ready, AppVersion: "1", Source: "s", Runtime: strings.Repeat("r", 65)}},
		{"oversized_code", true, Message{Version: Version, Session: testSession, Kind: Failure, Code: strings.Repeat("c", 65)}},
		{"oversized_locale", false, Message{Version: Version, Session: testSession, Kind: Locale, Request: 1, Locale: strings.Repeat("l", 33)}},
	}
	for _, tc := range badMsgs {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.msg.Validate(tc.fromHost); err != ErrProtocol {
				t.Fatalf("Validate(%s) = %v, want ErrProtocol", tc.name, err)
			}
		})
	}
}

func TestCompatV1ExplicitForbiddenCombinations(t *testing.T) {
	cases := []struct {
		name     string
		fromHost bool
		msg      Message
	}{
		{
			"Toggle+Home", false,
			Message{Version: Version, Session: testSession, Kind: Toggle, Request: 1, Home: "/h"},
		},
		{
			"Ready+Text", true,
			Message{Version: Version, Session: testSession, Kind: Ready, AppVersion: "1", Source: "s", Runtime: "r", Text: "x"},
		},
		{
			"Capture+Request", true,
			Message{Version: Version, Session: testSession, Kind: Capture, Request: 1, Capture: &CapturePacket{Op: "editing", ID: testID}},
		},
		{
			"CommandCall_non_logs+Anchor", true,
			Message{Version: Version, Session: testSession, Kind: CommandCall, Epoch: 1, CommandID: testID, Command: &commandswire.Request{Action: "list"}, Anchor: &WindowAnchor{X: 1, Y: 2}},
		},
		{
			"NotificationFrame+Notification", false,
			Message{Version: Version, Session: testSession, Kind: NotificationFrame, Notifications: &notifwire.Snapshot{Revision: 1, Theme: "star", Locale: "en-US"}, Notification: &notifwire.Event{Kind: "hover"}},
		},
		{
			"ChatResult+Chat", false,
			Message{Version: Version, Session: testSession, Kind: ChatResult, ChatID: testID, ChatReply: &ChatReply{}, Chat: &wire.Request{Action: "hello"}},
		},
		{
			"OpenQuickInput+Theme", false,
			Message{Version: Version, Session: testSession, Kind: OpenQuickInput, Request: 1, Theme: "star"},
		},
		{
			"ReplyCompleted+Request", false,
			Message{Version: Version, Session: testSession, Kind: ReplyCompleted, Request: 1},
		},
		{
			"Initialize+Runtime", false,
			Message{Version: Version, Session: testSession, Kind: Initialize, Epoch: 1, Home: "/h", Theme: "star", AppVersion: "1", Source: "s", Runtime: "1.0"},
		},
		{
			"Edit+Home", true,
			Message{Version: Version, Session: testSession, Kind: Edit, Epoch: 1, Sequence: 1, Text: "hi", Home: "/h"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.msg.Validate(tc.fromHost); err != ErrProtocol {
				t.Fatalf("Validate(%s) = %v, want ErrProtocol", tc.name, err)
			}
		})
	}
}
