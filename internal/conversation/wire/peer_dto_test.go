package wire

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/prompt"
)

func structFieldMap(t reflect.Type) map[string]reflect.StructField {
	out := make(map[string]reflect.StructField)
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if f.Anonymous && f.Type.Kind() == reflect.Struct {
			for name, nested := range structFieldMap(f.Type) {
				out[name] = nested
			}
			continue
		}
		out[f.Name] = f
	}
	return out
}

func TestRequestFieldClassificationAndPeerTagParity(t *testing.T) {
	localOnlyRequestFields := map[string]bool{
		"RelationNode": true,
		"Membership":   true,
		"JoinShared":   true,
		"RememberRole": true,
		"ImagePrompt":  true,
		"ImageAppend":  true,
		"DraftSlot":    true,
		"ApprovalID":   true,
		"Decision":     true,
	}

	callCtxFields := structFieldMap(reflect.TypeOf(CallContext{}))
	if len(callCtxFields) != 12 {
		t.Fatalf("expected 12 CallContext fields, got %d", len(callCtxFields))
	}
	for name, f := range callCtxFields {
		if tag := f.Tag.Get("json"); tag != "-" {
			t.Errorf("CallContext.%s must have json:\"-\", got %q", name, tag)
		}
	}

	peerFields := structFieldMap(reflect.TypeOf(PeerRequest{}))
	reqFields := structFieldMap(reflect.TypeOf(Request{}))

	for name, rf := range reqFields {
		_, inCallCtx := callCtxFields[name]
		_, inPeer := peerFields[name]
		isLocalOnly := localOnlyRequestFields[name]

		buckets := 0
		if inCallCtx {
			buckets++
		}
		if inPeer {
			buckets++
		}
		if isLocalOnly {
			buckets++
		}
		if buckets == 0 {
			t.Errorf("Request.%s is unclassified: add it to PeerRequest (if cross-node safe), CallContext (if in-process json:\"-\"), or localOnlyRequestFields in this test", name)
			continue
		}
		if buckets > 1 {
			t.Errorf("Request.%s belongs to multiple categories (callCtx=%v peer=%v localOnly=%v)", name, inCallCtx, inPeer, isLocalOnly)
			continue
		}
		if inPeer {
			pf := peerFields[name]
			if pf.Type != rf.Type {
				t.Errorf("PeerRequest.%s type %v != Request.%s type %v", name, pf.Type, name, rf.Type)
			}
			if pf.Tag.Get("json") != rf.Tag.Get("json") {
				t.Errorf("PeerRequest.%s json tag %q != Request.%s json tag %q", name, pf.Tag.Get("json"), name, rf.Tag.Get("json"))
			}
		}
	}
	for name := range peerFields {
		if _, ok := reqFields[name]; !ok {
			t.Errorf("PeerRequest.%s does not exist on Request", name)
		}
	}
	for name := range localOnlyRequestFields {
		if _, ok := reqFields[name]; !ok {
			t.Errorf("localOnlyRequestFields contains unknown field %s", name)
		}
	}
}

func TestResponseFieldClassificationAndPeerTagParity(t *testing.T) {
	// Every field in Response MUST be explicitly classified as either
	// cross-node allowed (present in PeerResponse) or local-only below.
	localOnlyResponseFields := map[string]bool{
		"PendingApprovals":  true,
		"Nodes":             true,
		"HistoryTargets":    true,
		"FormerSources":     true,
		"LastLocalRole":     true,
		"RoleSyncAlerts":    true,
		"GenerationEnabled": true,
		"DraftQuality":      true,
		"DraftImages":       true,
		"ExecutionMode":     true,
		"Prompt":            true,
	}

	peerFields := structFieldMap(reflect.TypeOf(PeerResponse{}))
	respFields := structFieldMap(reflect.TypeOf(Response{}))

	for name, rf := range respFields {
		_, inPeer := peerFields[name]
		isLocalOnly := localOnlyResponseFields[name]
		if !inPeer && !isLocalOnly {
			t.Errorf("Response.%s is unclassified: explicitly add it to PeerResponse (if safe for cross-node peers) or localOnlyResponseFields in this test", name)
			continue
		}
		if inPeer && isLocalOnly {
			t.Errorf("Response.%s cannot be both in PeerResponse and localOnlyResponseFields", name)
			continue
		}
		if inPeer {
			pf := peerFields[name]
			if pf.Type != rf.Type {
				t.Errorf("PeerResponse.%s type %v != Response.%s type %v", name, pf.Type, name, rf.Type)
			}
			if pf.Tag.Get("json") != rf.Tag.Get("json") {
				t.Errorf("PeerResponse.%s json tag %q != Response.%s json tag %q", name, pf.Tag.Get("json"), name, rf.Tag.Get("json"))
			}
		}
	}
	for name := range peerFields {
		if _, ok := respFields[name]; !ok {
			t.Errorf("PeerResponse.%s does not exist on Response", name)
		}
	}
	for name := range localOnlyResponseFields {
		if _, ok := respFields[name]; !ok {
			t.Errorf("localOnlyResponseFields contains unknown field %s", name)
		}
	}
}

func fullTestRequest() Request {
	scope := "pair-scope-value"
	return Request{
		CallContext: CallContext{
			Source:           "peer.pair",
			PollStartup:      true,
			Include:          func(string) bool { return true },
			Grant:            "secret-grant",
			AuthSource:       "auth-peer.pair",
			AuthGrant:        "auth-grant",
			ApprovalRevision: "rev-9",
			ImageOwner:       "owner-1",
			DesktopScope:     &scope,
			DesktopSession:   "desk-sess-1",
			DesktopActive:    func() bool { return true },
			RestoreSlot:      "slot-1",
		},
		ActivitySeq:     42,
		RelationNode:    "node_relation_123456",
		Membership:      "former",
		JoinShared:      true,
		Automation:      true,
		RememberRole:    true,
		DelegationDepth: 1,
		SourceRole:      DefaultRole,
		DelegationID:    "delegation_1234567890",
		ImagePrompt:     "secret local prompt",
		ImageIDs:        []string{"img_1234567890abcdef"},
		Quality:         "high",
		Transfer:        &ImageTransfer{ID: "img_1234567890abcdef", Variant: "preview", Offset: 64},
		ImageAppend:     &ImageAppend{ID: "append_1234567890123", Quality: "auto"},
		DraftSlot:       "new",
		Action:          "enqueue",
		Target:          Target{Node: "node_1234567890abcdef", Role: DefaultRole},
		Conversation:    "conv_1234567890abcdef",
		Operation:       "oper_1234567890abcdef",
		Text:            "hello peer",
		Message:         "mess_1234567890abcdef",
		Offset:          10,
		Cursor:          "cur-1",
		DraftRevision:   7,
		ApprovalID:      "appr_1234567890abcdef",
		Decision:        "allow_once",
	}
}

func TestPeerRequestProjectionJSONEquivalenceAndZeroLeakage(t *testing.T) {
	full := fullTestRequest()

	// Direct Request JSON must never leak CallContext.
	rawReq, err := json.Marshal(full)
	if err != nil {
		t.Fatalf("marshal full Request: %v", err)
	}
	var rawReqMap map[string]any
	if err := json.Unmarshal(rawReq, &rawReqMap); err != nil {
		t.Fatalf("unmarshal rawReqMap: %v", err)
	}
	for _, forbidden := range []string{"Source", "PollStartup", "Include", "Grant", "AuthSource", "AuthGrant", "ApprovalRevision", "ImageOwner", "DesktopScope", "DesktopSession", "DesktopActive", "RestoreSlot", "CallContext"} {
		if _, leaked := rawReqMap[forbidden]; leaked {
			t.Fatalf("Request JSON leaked CallContext field %q", forbidden)
		}
	}

	peerReq := full.ToPeerRequest()
	peerBytes, err := json.Marshal(peerReq)
	if err != nil {
		t.Fatalf("marshal PeerRequest: %v", err)
	}
	roundTripReq := peerReq.ToRequest()
	reqBytes, err := json.Marshal(roundTripReq)
	if err != nil {
		t.Fatalf("marshal projected Request: %v", err)
	}
	if string(peerBytes) != string(reqBytes) {
		t.Fatalf("PeerRequest JSON differs from projected Request JSON:\npeer: %s\nreq:  %s", peerBytes, reqBytes)
	}

	var peerMap map[string]any
	if err := json.Unmarshal(peerBytes, &peerMap); err != nil {
		t.Fatalf("unmarshal peerMap: %v", err)
	}
	for _, forbidden := range []string{
		"relation_node_id", "membership", "join_shared", "remember_role",
		"image_prompt", "image_append", "draft_slot", "approval_id", "decision",
	} {
		if _, leaked := peerMap[forbidden]; leaked {
			t.Fatalf("PeerRequest JSON leaked local-only field %q", forbidden)
		}
	}

	var decoded PeerRequest
	if err := json.Unmarshal(peerBytes, &decoded); err != nil {
		t.Fatalf("unmarshal PeerRequest: %v", err)
	}
	if !reflect.DeepEqual(decoded, peerReq) {
		t.Fatalf("PeerRequest round-trip mismatch:\ngot:  %+v\nwant: %+v", decoded, peerReq)
	}
	// Mutating projected slice/pointer must not alias original Request.
	peerReq.ImageIDs[0] = "mutated"
	peerReq.Transfer.Offset = 999
	if full.ImageIDs[0] == "mutated" || full.Transfer.Offset == 999 {
		t.Fatal("ToPeerRequest aliased mutable fields of Request")
	}
}

func TestPeerResponseProjectionJSONEquivalenceAndZeroLeakage(t *testing.T) {
	now := time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC)
	target := Target{Node: "node_1234567890abcdef", Role: DefaultRole}
	conv := Conversation{ID: "conv_1234567890abcdef", Target: target, State: "ready", CreatedAt: now, UpdatedAt: now}
	turn := Turn{ID: "turn_1234567890abcdef", Operation: "oper_1234567890abcdef", Conversation: conv.ID, Delivery: "accepted", Run: "running", Persistence: "pending", StartedAt: now, UpdatedAt: now}

	full := Response{
		Inbox:               &Inbox{UnreadCount: 1, Latest: &conv},
		PendingApprovals:    []PendingApproval{{Approval: "appr-1", Target: target}},
		ConversationVersion: "ver-1",
		Nodes:               []NodeChoice{{Node: target.Node, Name: "local"}},
		HistoryTargets:      []NodeChoice{{Node: target.Node, Name: "archived"}},
		FormerSources:       map[string]string{"old-node": "Old"},
		LastLocalRole:       DefaultRole,
		RoleSyncAlerts:      []RoleSyncAlert{{RoleID: DefaultRole, Status: "drift"}},
		Results:             &ResultPage{Items: []ResultMessage{{ID: "res_1", Conversation: conv.ID, Kind: "peer", Text: "ok", Sequence: 1, CreatedAt: now}}, Next: 1},
		GenerationEnabled:   true,
		Media:               &ImageResult{ID: "img_1", Next: 10, Done: true},
		DraftQuality:        "high",
		DraftImages:         []Image{{ID: "img_draft_1", Name: "draft.png"}},
		Activities:          &ToolActivityPage{Items: []ToolActivity{{ID: "act-1", Turn: turn.ID, Tool: "read", State: "completed"}}, Next: 1},
		ExecutionMode:       "ask",
		Connection:          "connected",
		Queue:               &QueueState{Revision: 3, Entries: []QueueItem{{Operation: turn.Operation, Conversation: conv.ID, Kind: "send", State: "queued"}}, Limit: 8},
		QueueItem:           &QueueItem{Operation: turn.Operation, Conversation: conv.ID, Kind: "send", State: "queued"},
		Prompt:              prompt.Application{Revision: "rev-1", Mode: prompt.Replace, State: prompt.Applied, Reason: "local"},
		Target:              target,
		Capabilities:        Capabilities{History: true, Streaming: true, Cancellation: true, DurableReceipts: true},
		CanSend:             true,
		RoleArchived:        true,
		Busy:                true,
		ActiveConversation:  conv.ID,
		Conversations:       []Conversation{conv},
		Conversation:        &conv,
		Turn:                &turn,
		Live:                &Message{ID: "msg-live", Role: "assistant", Blocks: []Block{{Type: "text", Text: "hi"}}},
		Page:                &Page{Messages: []Message{{ID: "msg-1", Role: "user", Blocks: []Block{{Type: "text", Text: "hello"}}}}, Cursor: "c1"},
		Fragment:            &Fragment{Message: "msg-1", Text: "hello", Offset: 0, Next: 5},
		Error:               &Error{Code: "unavailable", Message: "offline"},
	}

	peerResp := full.ToPeerResponse()
	peerBytes, err := json.Marshal(peerResp)
	if err != nil {
		t.Fatalf("marshal PeerResponse: %v", err)
	}

	var peerMap map[string]any
	if err := json.Unmarshal(peerBytes, &peerMap); err != nil {
		t.Fatalf("unmarshal peerMap: %v", err)
	}
	for _, forbidden := range []string{
		"pending_approvals", "nodes", "history_targets", "former_sources",
		"last_local_role_id", "role_sync_alerts", "generation_enabled",
		"draft_quality", "draft_images", "execution_mode", "prompt",
	} {
		if _, leaked := peerMap[forbidden]; leaked {
			t.Fatalf("PeerResponse JSON leaked local-only field %q", forbidden)
		}
	}

	// Decoding PeerResponse JSON into Response must match peerResp.ToResponse()
	// and keep every local-only field at its zero value.
	var decodedIntoResp Response
	if err := json.Unmarshal(peerBytes, &decodedIntoResp); err != nil {
		t.Fatalf("unmarshal peerBytes into Response: %v", err)
	}
	converted := peerResp.ToResponse()
	if !reflect.DeepEqual(decodedIntoResp, converted) {
		t.Fatalf("Response decoded from PeerResponse JSON differs from ToResponse():\ngot:  %+v\nwant: %+v", decodedIntoResp, converted)
	}
	if len(converted.PendingApprovals) != 0 || len(converted.Nodes) != 0 || len(converted.HistoryTargets) != 0 ||
		len(converted.FormerSources) != 0 || converted.LastLocalRole != "" || len(converted.RoleSyncAlerts) != 0 ||
		converted.GenerationEnabled || converted.DraftQuality != "" || len(converted.DraftImages) != 0 ||
		converted.ExecutionMode != "" || converted.Prompt != (prompt.Application{}) {
		t.Fatalf("ToResponse retained local-only fields: %+v", converted)
	}

	// Verify exact JSON byte parity of resp.ToPeerResponse().ToResponse() for both
	// full success responses and error responses: real local Prompt content must
	// never leak while the wire format retains the legacy zero "prompt" object.
	assertProjectedResponseByteParity(t, "success_response", full)
}

func TestPeerResponseErrorByteParityAndPromptZeroing(t *testing.T) {
	errOnly := Response{
		Target: Target{Node: "node-b", Role: "default"},
		Prompt: prompt.Application{Revision: "rev-secret", Mode: prompt.Replace, State: prompt.Applied, Reason: "secret-local"},
		Error:  &Error{Code: "forbidden", Message: "denied", MessageKey: "err.peer.chat_denied"},
	}
	assertProjectedResponseByteParity(t, "error_response", errOnly)
}

func assertProjectedResponseByteParity(t *testing.T, name string, source Response) {
	t.Helper()
	t.Run(name, func(t *testing.T) {
		legacy := source
		legacy.PendingApprovals = nil
		legacy.Nodes = nil
		legacy.HistoryTargets = nil
		legacy.FormerSources = nil
		legacy.LastLocalRole = ""
		legacy.RoleSyncAlerts = nil
		legacy.GenerationEnabled = false
		legacy.DraftQuality = ""
		legacy.DraftImages = nil
		legacy.ExecutionMode = ""
		legacy.Prompt = prompt.Application{}

		gotBytes, err := json.Marshal(source.ToPeerResponse().ToResponse())
		if err != nil {
			t.Fatalf("marshal projected Response: %v", err)
		}
		wantBytes, err := json.Marshal(legacy)
		if err != nil {
			t.Fatalf("marshal legacy Response: %v", err)
		}
		if string(gotBytes) != string(wantBytes) {
			t.Fatalf("projected Response JSON differs from legacy byte format:\ngot:  %s\nwant: %s", gotBytes, wantBytes)
		}
		var decoded map[string]any
		if err := json.Unmarshal(gotBytes, &decoded); err != nil {
			t.Fatalf("unmarshal gotBytes: %v", err)
		}
		promptField, ok := decoded["prompt"].(map[string]any)
		if !ok {
			t.Fatalf("expected legacy zero prompt object in wire JSON, got: %s", gotBytes)
		}
		if promptField["mode"] != "" || promptField["state"] != "" || len(promptField) != 2 {
			t.Fatalf("wire prompt field leaked non-zero local data: %#v", promptField)
		}
	})
}
