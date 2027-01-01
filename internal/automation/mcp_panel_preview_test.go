package automation

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestPanelReadSchemaAndPreviewParamValidation(t *testing.T) {
	readSchema := panelInputSchema("panel_read")
	props, _ := readSchema["properties"].(map[string]any)
	for _, field := range []string{"preview_mode", "preview_cursor"} {
		if _, ok := props[field]; !ok {
			t.Fatalf("panel_read schema missing %s: %+v", field, props)
		}
	}

	// Valid detail calls: legacy omitted, incremental without cursor, incremental with cursor, skip.
	for _, tc := range []struct {
		name     string
		raw      string
		wantMode string
		wantCur  string
	}{
		{"legacy_omitted", `{"action":"detail","turn_id":"t1"}`, "", ""},
		{"incremental_initial", `{"action":"detail","turn_id":"t1","preview_mode":"incremental"}`, "incremental", ""},
		{"incremental_cursor", `{"action":"detail","turn_id":"t1","preview_mode":"incremental","preview_cursor":"1:32768"}`, "incremental", "1:32768"},
		{"skip_mode", `{"action":"detail","turn_id":"t1","preview_mode":"skip"}`, "skip", ""},
	} {
		req, err := decodePanelToolInput("panel_read", json.RawMessage(tc.raw))
		if err != nil {
			t.Fatalf("%s unexpectedly failed: %v", tc.name, err)
		}
		if req.PreviewMode != tc.wantMode || req.PreviewCursor != tc.wantCur {
			t.Fatalf("%s got mode=%q cursor=%q, want mode=%q cursor=%q", tc.name, req.PreviewMode, req.PreviewCursor, tc.wantMode, tc.wantCur)
		}
	}

	// Invalid combinations including explicit empty strings and non-detail actions.
	for _, tc := range []struct {
		name string
		raw  string
	}{
		{"non_detail_mode", `{"action":"logs","turn_id":"t1","preview_mode":"incremental"}`},
		{"non_detail_empty_mode", `{"action":"logs","turn_id":"t1","preview_mode":""}`},
		{"non_detail_cursor", `{"action":"logs","turn_id":"t1","preview_cursor":"1:0"}`},
		{"non_detail_empty_cursor", `{"action":"logs","turn_id":"t1","preview_cursor":""}`},
		{"detail_empty_mode", `{"action":"detail","turn_id":"t1","preview_mode":""}`},
		{"detail_invalid_mode", `{"action":"detail","turn_id":"t1","preview_mode":"full"}`},
		{"detail_cursor_without_mode", `{"action":"detail","turn_id":"t1","preview_cursor":"1:10"}`},
		{"detail_empty_cursor_without_mode", `{"action":"detail","turn_id":"t1","preview_cursor":""}`},
		{"detail_empty_cursor_incremental", `{"action":"detail","turn_id":"t1","preview_mode":"incremental","preview_cursor":""}`},
		{"detail_cursor_with_skip", `{"action":"detail","turn_id":"t1","preview_mode":"skip","preview_cursor":"1:10"}`},
		{"detail_empty_cursor_with_skip", `{"action":"detail","turn_id":"t1","preview_mode":"skip","preview_cursor":""}`},
	} {
		if _, err := decodePanelToolInput("panel_read", json.RawMessage(tc.raw)); err == nil {
			t.Fatalf("%s expected invalid_parameters error, got nil", tc.name)
		} else if PublicError(err).Code != "invalid_parameters" {
			t.Fatalf("%s expected invalid_parameters, got %v", tc.name, err)
		}
	}
}

func TestPanelHostInfoAdvertisesPreviewIncrementalAndForwardsParams(t *testing.T) {
	var seen PanelRequest
	caller := &stubPanelCaller{
		fn: func(_ context.Context, _ string, _ string, raw json.RawMessage) (Response, error) {
			var req PanelRequest
			if err := json.Unmarshal(raw, &req); err != nil {
				t.Fatalf("unmarshal panel request: %v", err)
			}
			seen = req
			if req.Action == "workers" || req.Action == "open" {
				return Response{
					Version: APIVersion, Node: "node1", Instance: "inst1",
					Data: map[string]any{"workers": []any{}, "next_cursor": "", "preview_incremental": true},
				}, nil
			}
			return Response{
				Version: APIVersion, Node: "node1", Instance: "inst1",
				Data: map[string]any{"turn": map[string]any{"turn_id": req.TurnID, "state": "running"}},
			}, nil
		},
	}
	host := NewMCPHostWithCLIPath(caller, testPanelPrincipal("antigravity", true), nil, "")
	host.enablePanelNegotiation(func(string) string { return "<html></html>" })
	cs := connectInMemoryPanel(t, host, true, false)

	meta := mcp.Meta{"antigravity.google/conversation_id": "conv-preview-1"}
	workersRes, err := cs.CallTool(t.Context(), &mcp.CallToolParams{
		Meta: meta, Name: "panel_read", Arguments: map[string]any{"action": "workers"},
	})
	if err != nil || workersRes.IsError {
		t.Fatalf("panel_read(workers) failed: res=%+v err=%v", workersRes, err)
	}
	raw, _ := json.Marshal(workersRes.StructuredContent)
	var workersEnv struct {
		Data struct {
			PreviewIncremental bool          `json:"preview_incremental"`
			Host               PanelHostInfo `json:"host"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &workersEnv); err != nil {
		t.Fatalf("decode workers response: %v", err)
	}
	if !workersEnv.Data.PreviewIncremental || !workersEnv.Data.Host.PreviewIncremental {
		t.Fatalf("expected both node and host preview_incremental=true, got %+v", workersEnv.Data)
	}

	detailRes, err := cs.CallTool(t.Context(), &mcp.CallToolParams{
		Meta: meta, Name: "panel_read", Arguments: map[string]any{
			"action":         "detail",
			"turn_id":        "t1",
			"preview_mode":   "incremental",
			"preview_cursor": "2:4096",
		},
	})
	if err != nil || detailRes.IsError {
		t.Fatalf("panel_read(detail) failed: res=%+v err=%v", detailRes, err)
	}
	if seen.Action != "detail" || seen.PreviewMode != "incremental" || seen.PreviewCursor != "2:4096" {
		t.Fatalf("forwarded PanelRequest mismatch: %+v", seen)
	}
}
