package automation

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/operations"
	"github.com/jackgan90/Asterhand/internal/store"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestSourceHintValidationAndIsolation(t *testing.T) {
	if err := ValidateSourceHint(nil); err != nil {
		t.Fatalf("nil hint must pass: %v", err)
	}
	valid := &SourceHint{
		SessionID: "01a229df-096f-7551-a597-38be386bea0a",
		TurnID:    "turn_123",
		CallID:    "call_abc.1",
		Origin:    SourceHintOriginMCPMeta,
	}
	if err := ValidateSourceHint(valid); err != nil {
		t.Fatalf("valid hint rejected: %v", err)
	}
	badCases := []*SourceHint{
		{SessionID: "abc", Origin: ""},
		{SessionID: "abc", Origin: "unknown"},
		{SessionID: "../escape", Origin: SourceHintOriginCLIEnv},
		{SessionID: `C:\Users\x`, Origin: SourceHintOriginCLIEnv},
		{TurnID: "a/b", Origin: SourceHintOriginMCPMeta},
		{CallID: string(make([]byte, 129)), Origin: SourceHintOriginMCPMeta},
	}
	for i, tc := range badCases {
		if err := ValidateSourceHint(tc); err == nil {
			t.Fatalf("case %d: expected validation error for %+v", i, tc)
		}
	}
}

func TestCLISourceHintStrictCallerWhitelist(t *testing.T) {
	env := map[string]string{
		"ANTIGRAVITY_CONVERSATION_ID": "ag-conv-111",
		"ANTIGRAVITY_APP_DATA_DIR":    `C:\Users\fake\.gemini\antigravity`,
		"CODEX_THREAD_ID":             "codex-thread-222",
		"CODEX_TOOL_CALL_ID":          "call_999",
		"CLAUDE_CODE_SESSION_ID":      "claude-sess-333",
	}
	getenv := func(k string) string { return env[k] }
	callerArgs := []byte(`{"harness_id":"claude-code","workspace_root":"F:/proj","context_source":{"mode":"caller_session"}}`)
	workerArgs := []byte(`{"harness_id":"claude-code","workspace_root":"F:/proj","context_source":{"mode":"worker","source_worker_id":"wkr_1"}}`)

	// Non-caller_session mode must not read any env var.
	if h := cliSourceHint("codex", workerArgs, getenv); h != nil {
		t.Fatalf("expected nil hint for worker mode, got %+v", h)
	}
	// Nested Antigravity -> Codex must ignore ANTIGRAVITY_CONVERSATION_ID.
	codexHint := cliSourceHint("codex", callerArgs, getenv)
	if codexHint == nil || codexHint.SessionID != "codex-thread-222" || codexHint.CallID != "call_999" || codexHint.Origin != SourceHintOriginCLIEnv {
		t.Fatalf("unexpected codex CLI hint: %+v", codexHint)
	}
	// Codex without CODEX_THREAD_ID must NOT fall back to ANTIGRAVITY_CONVERSATION_ID.
	noCodexEnv := func(k string) string {
		if k == "ANTIGRAVITY_CONVERSATION_ID" {
			return "ag-conv-111"
		}
		return ""
	}
	if h := cliSourceHint("codex", callerArgs, noCodexEnv); h != nil {
		t.Fatalf("nested env leaked into codex hint: %+v", h)
	}
	claudeHint := cliSourceHint("claude-code", callerArgs, getenv)
	if claudeHint == nil || claudeHint.SessionID != "claude-sess-333" || claudeHint.Origin != SourceHintOriginCLIEnv {
		t.Fatalf("unexpected claude CLI hint: %+v", claudeHint)
	}
	agHint := cliSourceHint("antigravity", callerArgs, getenv)
	if agHint == nil || agHint.SessionID != "ag-conv-111" || agHint.Origin != SourceHintOriginCLIEnv {
		t.Fatalf("unexpected antigravity CLI hint: %+v", agHint)
	}
}

func TestMCPSourceHintRules(t *testing.T) {
	env := map[string]string{
		"ANTIGRAVITY_CONVERSATION_ID": "ag-env-must-be-ignored-by-mcp",
		"CLAUDE_CODE_SESSION_ID":      "claude-mcp-sess-1",
	}
	getenv := func(k string) string { return env[k] }

	// Antigravity MCP MUST reject missing conversation IDs even when env is non-empty!
	reqNoMeta := &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{}}
	if h := mcpSourceHint("antigravity", reqNoMeta, getenv); h != nil {
		t.Fatalf("antigravity MCP must not read process env, got %+v", h)
	}
	// Antigravity prefers antigravity.google/conversation_id over legacy conversationId.
	reqWithPrimary := &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{
		Meta: mcp.Meta{
			"antigravity.google/conversation_id": "75615d8c-f7e3-4668-910f-37e8d4168c02",
			"conversationId":                     "legacy-fallback-id",
		},
	}}
	if h := mcpSourceHint("antigravity", reqWithPrimary, getenv); h == nil || h.SessionID != "75615d8c-f7e3-4668-910f-37e8d4168c02" || h.Origin != SourceHintOriginMCPMeta {
		t.Fatalf("unexpected antigravity primary _meta hint: %+v", h)
	}
	// Legacy conversationId fallback remains supported.
	reqWithMeta := &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{
		Meta: mcp.Meta{"conversationId": "ag-meta-conv-42"},
	}}
	if h := mcpSourceHint("antigravity", reqWithMeta, getenv); h == nil || h.SessionID != "ag-meta-conv-42" || h.Origin != SourceHintOriginMCPMeta {
		t.Fatalf("unexpected antigravity MCP _meta hint: %+v", h)
	}

	// Claude MCP reads injected CLAUDE_CODE_SESSION_ID.
	if h := mcpSourceHint("claude-code", reqNoMeta, getenv); h == nil || h.SessionID != "claude-mcp-sess-1" || h.Origin != SourceHintOriginMCPEnv {
		t.Fatalf("unexpected claude MCP hint: %+v", h)
	}

	// Codex MCP reads threadId, turn_id (JSON string or map), and callId.
	codexReq := &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{
		Meta: mcp.Meta{
			"threadId":              "codex-tid-1",
			"callId":                "call_xyz",
			"x-codex-turn-metadata": `{"turn_id":"turn_abc","thread_id":"codex-tid-1"}`,
		},
	}}
	ch := mcpSourceHint("codex", codexReq, getenv)
	if ch == nil || ch.SessionID != "codex-tid-1" || ch.TurnID != "turn_abc" || ch.CallID != "call_xyz" || ch.Origin != SourceHintOriginMCPMeta {
		t.Fatalf("unexpected codex MCP hint: %+v", ch)
	}
}

func TestRegistryCollabCallerEpochScopedToCollabAndSourceHintExcludedFromDigest(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "ops.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	var currentEpoch uint64 = 1
	collabEnabled := true
	reg := NewRegistry("node-1", "inst-1", st)
	reg.Authorize = func(token string) (Principal, error) {
		if token != "tok-caller" {
			return Principal{}, Fail("forbidden", "revoked")
		}
		ts := map[string]bool{ToolsetGeneral: true}
		if collabEnabled {
			ts[ToolsetCollab] = true
		}
		return Principal{
			ID:                "harness:codex",
			Name:              "Managed harness codex",
			CallerID:          "codex",
			Roles:             []string{"read", "execute"},
			Scopes:            map[string][]string{"workers": {"*"}, "commands": {"*"}},
			Toolsets:          ts,
			CollabCallerEpoch: currentEpoch,
		}, nil
	}

	type emptyArg struct{}
	var seenHints []*SourceHint
	var createCalls int
	Register(reg, Definition{
		Name: "workers_create", Role: "execute", Toolset: ToolsetCollab, Write: true,
	}, nil, nil, func(ctx context.Context, call Call, v emptyArg) (Outcome, error) {
		createCalls++
		seenHints = append(seenHints, call.SourceHint)
		return Outcome{Data: map[string]string{"worker_id": "wkr_1"}, Summary: map[string]string{"worker_id": "wkr_1"}, Accepted: true}, nil
	})
	Register(reg, Definition{
		Name: "general_op", Role: "read", Toolset: ToolsetGeneral,
	}, nil, nil, func(ctx context.Context, call Call, v emptyArg) (Outcome, error) {
		// Simulate disabling collab (bumping CollabCallerEpoch) mid-flight while general stays enabled!
		collabEnabled = false
		currentEpoch = 2
		return Outcome{Data: map[string]bool{"ok": true}}, nil
	})
	Register(reg, Definition{
		Name: "collab_read", Role: "read", Toolset: ToolsetCollab,
	}, nil, nil, func(ctx context.Context, call Call, v emptyArg) (Outcome, error) {
		// Simulate credential rotation bumping CollabCallerEpoch mid-flight.
		currentEpoch++
		return Outcome{Data: map[string]bool{"ok": true}}, nil
	})

	// 1. SourceHint must NOT affect operations.Hash, and replay (!fresh) must not re-invoke.
	opID := operations.NewIDFor("workers_create", time.Now())
	r1 := reg.Dispatch(context.Background(), "tok-caller", Request{
		Version: APIVersion, Node: "node-1", Operation: "workers_create", ID: opID,
		Arguments:  json.RawMessage(`{}`),
		SourceHint: &SourceHint{SessionID: "sess-A", Origin: SourceHintOriginMCPMeta},
	})
	if r1.Error != nil || createCalls != 1 || len(seenHints) != 1 || seenHints[0].SessionID != "sess-A" {
		t.Fatalf("first create failed: %+v", r1)
	}
	// Replay with different SourceHint (or nil) succeeds via cached receipt without re-invoking.
	r2 := reg.Dispatch(context.Background(), "tok-caller", Request{
		Version: APIVersion, Node: "node-1", Operation: "workers_create", ID: opID,
		Arguments:  json.RawMessage(`{}`),
		SourceHint: &SourceHint{SessionID: "sess-B", Origin: SourceHintOriginCLIEnv},
	})
	if r2.Error != nil || createCalls != 1 {
		t.Fatalf("replay with changed SourceHint must reuse receipt without conflict: %+v calls=%d", r2, createCalls)
	}

	// 2. Bumping CollabCallerEpoch mid-flight rejects a collab operation.
	rCollab := reg.Dispatch(context.Background(), "tok-caller", Request{
		Version: APIVersion, Node: "node-1", Operation: "collab_read", Arguments: json.RawMessage(`{}`),
	})
	if rCollab.Error == nil || rCollab.Error.Code != "forbidden" {
		t.Fatalf("expected forbidden on collab epoch change, got %+v", rCollab)
	}

	// 3. Disabling collab (bumping CollabCallerEpoch) while general remains enabled MUST NOT drop in-flight general_op!
	rGen := reg.Dispatch(context.Background(), "tok-caller", Request{
		Version: APIVersion, Node: "node-1", Operation: "general_op", Arguments: json.RawMessage(`{}`),
	})
	if rGen.Error != nil {
		t.Fatalf("general_op must not be rejected when only collab epoch changes: %+v", rGen)
	}
}
