package wire

import (
	"slices"
	"testing"
)

func TestActionRegistryCompletenessAndHelpers(t *testing.T) {
	all := AllActions()
	if len(all) != 32 {
		t.Fatalf("expected 32 registered actions, got %d", len(all))
	}

	wantPeer := []string{
		"cancel", "connect", "connection", "enqueue", "file_read", "history",
		"image_read", "inbox", "list", "mark_read", "message", "peer_hello",
		"prepare", "queue", "queue_item", "reconcile", "results", "select",
	}
	wantMutates := []string{
		"approve_tool", "cancel", "create", "enqueue", "file_sync", "file_upload",
		"image_discard", "image_draft", "image_generate", "image_upload", "prepare", "submit",
	}
	wantDeleteReads := []string{
		"activities", "file_read", "history", "image_read", "list",
		"message", "reconcile", "results", "select",
	}

	var gotPeer, gotMutates, gotDeleteReads []string
	for _, meta := range all {
		looked, ok := LookupAction(meta.Name)
		if !ok || looked != meta {
			t.Fatalf("LookupAction(%q) = (%+v, %v), want %+v", meta.Name, looked, ok, meta)
		}
		if IsPeerAction(meta.Name) != meta.PeerAllowed {
			t.Fatalf("IsPeerAction(%q) mismatch", meta.Name)
		}
		if ActionMutatesRole(meta.Name) != meta.MutatesRole {
			t.Fatalf("ActionMutatesRole(%q) mismatch", meta.Name)
		}
		if meta.PeerAllowed {
			gotPeer = append(gotPeer, meta.Name)
		}
		if meta.MutatesRole {
			gotMutates = append(gotMutates, meta.Name)
		}
		if meta.AllowDuringRoleDelete {
			gotDeleteReads = append(gotDeleteReads, meta.Name)
		}
	}
	if !slices.Equal(gotPeer, wantPeer) {
		t.Fatalf("peer actions = %v, want %v", gotPeer, wantPeer)
	}
	if !slices.Equal(gotMutates, wantMutates) {
		t.Fatalf("mutating actions = %v, want %v", gotMutates, wantMutates)
	}
	if !slices.Equal(gotDeleteReads, wantDeleteReads) {
		t.Fatalf("deleting-role read actions = %v, want %v", gotDeleteReads, wantDeleteReads)
	}
	if _, ok := LookupAction("unknown_action"); ok {
		t.Fatal("unknown_action unexpectedly found")
	}
	if IsPeerAction("unknown_action") || ActionMutatesRole("unknown_action") {
		t.Fatal("unknown_action must return false for helper predicates")
	}
}

func TestAllowPeerRequestRules(t *testing.T) {
	node := "node_1234567890abcdef"
	conv := "conv_1234567890abcdef"
	op := "oper_1234567890abcdef"
	img := "imag_1234567890abcdef"
	fileID := "file_1234567890abcdef"
	target := Target{Node: node, Role: DefaultRole}

	cases := []struct {
		name string
		req  Request
		want bool
	}{
		{"peer_hello", Request{Action: "peer_hello", Target: target}, true},
		{"peer_hello_remember_denied", Request{Action: "peer_hello", Target: target, RememberRole: true}, false},
		{"list_plain", Request{Action: "list", Target: target}, true},
		{"list_relation_denied", Request{Action: "list", Target: target, RelationNode: node}, false},
		{"list_membership_denied", Request{Action: "list", Target: target, Membership: "former"}, false},
		{"enqueue_with_images", Request{Action: "enqueue", Target: target, Conversation: conv, Operation: op, ImageIDs: []string{img}, Quality: "high", Automation: true}, true},
		{"enqueue_join_shared_denied", Request{Action: "enqueue", Target: target, Conversation: conv, Operation: op, JoinShared: true}, false},
		{"cancel_with_op", Request{Action: "cancel", Target: target, Conversation: conv, Operation: op}, true},
		{"cancel_without_op_denied", Request{Action: "cancel", Target: target, Conversation: conv}, false},
		{"image_read_with_conv", Request{Action: "image_read", Target: target, Conversation: conv, Transfer: &ImageTransfer{ID: img, Variant: "preview"}}, true},
		{"image_read_without_conv_denied", Request{Action: "image_read", Target: target, Transfer: &ImageTransfer{ID: img, Variant: "preview"}}, false},
		{"file_read_with_conv", Request{Action: "file_read", Target: target, Conversation: conv, Transfer: &ImageTransfer{ID: fileID, Variant: "file"}}, true},
		{"file_sync_denied", Request{Action: "file_sync", Target: target, Conversation: conv, Transfer: &ImageTransfer{ID: fileID}}, false},
		{"activities_denied", Request{Action: "activities", Target: target, Conversation: conv}, false},
		{"approve_tool_denied", Request{Action: "approve_tool", Target: target, Conversation: conv, Operation: op}, false},
		{"pending_approvals_denied", Request{Action: "pending_approvals", Target: target}, false},
		{"hello_denied", Request{Action: "hello"}, false},
		{"submit_denied", Request{Action: "submit", Target: target, Conversation: conv, Operation: op, Text: "hi"}, false},
		{"image_append_denied", Request{Action: "peer_hello", Target: target, ImageAppend: &ImageAppend{ID: op, Quality: "auto"}}, false},
	}
	for _, tc := range cases {
		if got := AllowPeerRequest(tc.req); got != tc.want {
			t.Errorf("%s: AllowPeerRequest = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestActionMetaSupportsCapabilities(t *testing.T) {
	noCaps := Capabilities{}
	histOnly := Capabilities{History: true}
	full := Capabilities{History: true, DurableReceipts: true, Cancellation: true}

	for _, action := range []string{"create", "prepare", "submit", "enqueue"} {
		meta, _ := LookupAction(action)
		if meta.SupportsCapabilities(histOnly) || !meta.SupportsCapabilities(full) {
			t.Fatalf("%s capability check mismatch", action)
		}
	}
	for _, action := range []string{"history", "message"} {
		meta, _ := LookupAction(action)
		if meta.SupportsCapabilities(noCaps) || !meta.SupportsCapabilities(histOnly) {
			t.Fatalf("%s capability check mismatch", action)
		}
	}
	cancelMeta, _ := LookupAction("cancel")
	if cancelMeta.SupportsCapabilities(histOnly) || !cancelMeta.SupportsCapabilities(Capabilities{Cancellation: true}) {
		t.Fatal("cancel capability check mismatch")
	}
}

func TestValidateUsesActionMetaErrorKeys(t *testing.T) {
	node := "node_1234567890abcdef"
	conv := "conv_1234567890abcdef"
	op := "oper_1234567890abcdef"
	target := Target{Node: node, Role: DefaultRole}

	cases := []struct {
		name string
		req  Request
		code string
		key  string
	}{
		{"unknown_with_target", Request{Action: "bogus", Target: target}, "unsupported", "err.conv.unsupported_action"},
		{"unknown_without_target", Request{Action: "bogus"}, "invalid_target", "err.conv.wire.invalid_target"},
		{"hello_with_target", Request{Action: "hello", Target: target}, "invalid_request", "err.conv.wire.hello_has_target"},
		{"inbox_empty_role_ok", Request{Action: "inbox", Target: Target{Node: node}}, "", ""},
		{"list_empty_role_rejected", Request{Action: "list", Target: Target{Node: node}}, "invalid_target", "err.conv.wire.invalid_target"},
		{"extra_operation_id", Request{Action: "history", Target: target, Conversation: conv, Operation: op}, "invalid_request", "err.conv.wire.extra_op_id"},
		{"extra_cursor", Request{Action: "list", Target: target, Cursor: "abc"}, "invalid_request", "err.conv.wire.extra_fields"},
		{"slash_command_blocked", Request{Action: "enqueue", Target: target, Conversation: conv, Operation: op, Text: "/help"}, "command_not_allowed", "err.conv.wire.slash_not_allowed"},
		{"discard_quality_rejected", Request{Action: "image_discard", Target: target, ImageIDs: []string{op}, Quality: "high"}, "invalid_request", "err.conv.wire.extra_fields"},
	}
	for _, tc := range cases {
		err := tc.req.Validate()
		if tc.code == "" {
			if err != nil {
				t.Errorf("%s: unexpected error %v", tc.name, err)
			}
			continue
		}
		if err == nil {
			t.Errorf("%s: expected error %s/%s, got nil", tc.name, tc.code, tc.key)
			continue
		}
		pub := PublicError(err)
		if pub.Code != tc.code || pub.MessageKey != tc.key {
			t.Errorf("%s: got %s/%s, want %s/%s", tc.name, pub.Code, pub.MessageKey, tc.code, tc.key)
		}
	}
}
