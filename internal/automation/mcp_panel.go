package automation

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	panelResourceURI = "ui://asterhand/codex/agy-v1.html"
	panelContentType = "text/html;profile=mcp-app"
	panelOperation   = "_desktop_worker_view"
)

// Each MCP host serves one stdio connection. Never infer the presence of a UI from
// --caller codex alone, since the interactive CLI shares the registration.
type desktopPanel struct {
	html                      func() string
	allowed, supported, forms bool
	listed, active            bool
}

func (h *MCPHost) enablePanelNegotiation(html func() string) {
	if html == nil || h.callerID != "codex" {
		return
	}
	h.panel.html = html
	// The initial principal has already been applied before stdio starts.
	h.syncPanelLocked()
	h.Server.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			var caps *mcp.ClientCapabilities
			var discover bool
			switch r := req.(type) {
			case *mcp.ServerRequest[*mcp.InitializeParams]:
				caps = r.Params.Capabilities
			case *mcp.ServerRequest[*mcp.DiscoverParams]:
				caps = r.ClientCapabilities()
				discover = true
			}
			if caps != nil && caps.Extensions["io.modelcontextprotocol/ui"] != nil {
				forms := caps.Elicitation != nil && (caps.Elicitation.Form != nil || caps.Elicitation.URL == nil)
				// Codex probes server/discover first. Its stateless protocol does
				// not permit elicitation/create. Negotiate initialize for desktop
				// clients with forms so the decision stays on one server RPC.
				if discover && forms {
					return nil, &jsonrpc.Error{Code: jsonrpc.CodeMethodNotFound, Message: "Use initialize for desktop forms"}
				}
				h.mu.Lock()
				h.panel.supported = true
				h.panel.forms = forms
				h.syncPanelLocked()
				h.mu.Unlock()
			}
			return next(ctx, method, req)
		}
	})
}

func (h *MCPHost) panelActive() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.panel.active
}

func (h *MCPHost) syncPanelLocked() {
	// Codex builds the New tab menu on a separate connection without UI
	// capabilities. Advertise only the app entry there, never the callbacks.
	listed := h.panel.allowed && h.panel.html != nil
	if listed != h.panel.listed {
		h.panel.listed = listed
		if listed {
			h.addPanelTool("panel_open")
		} else {
			h.Server.RemoveTools("panel_open")
		}
	}
	enabled := listed && h.panel.supported
	if enabled == h.panel.active {
		return
	}
	h.panel.active = enabled
	if !enabled {
		h.Server.RemoveTools("panel_read", "panel_action", "panel_review")
		h.Server.RemoveResources(panelResourceURI)
		return
	}
	html := h.panel.html
	h.Server.AddResource(&mcp.Resource{URI: panelResourceURI, Name: "Asterhand", MIMEType: panelContentType}, func(context.Context, *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		display := mcp.Meta{"availableDisplayModes": []string{"inline", "fullscreen"}, "preferredDisplayMode": "fullscreen"}
		return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{
			URI: panelResourceURI, MIMEType: panelContentType, Text: html(), Meta: mcp.Meta{"openai/ui": display},
		}}}, nil
	})
	h.addPanelTool("panel_read")
	h.addPanelTool("panel_action")
	if h.panel.forms {
		h.addPanelTool("panel_review")
	}
}

func (h *MCPHost) addPanelTool(name string) {
	ui := mcp.Meta{"visibility": []string{"app"}}
	meta := mcp.Meta{"ui": ui}
	if name == "panel_open" {
		ui["resourceUri"] = panelResourceURI
		meta["openai/ui"] = mcp.Meta{"entrypoints": []mcp.Meta{{"type": "thread"}}}
	}
	h.Server.AddTool(&mcp.Tool{Name: name, Title: "Asterhand", Meta: meta, InputSchema: panelInputSchema(name),
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: name == "panel_read" || name == "panel_open"}},
		func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return h.handlePanelTool(ctx, name, req), nil
		})
}

func panelInputSchema(name string) map[string]any {
	if name == "panel_open" {
		return map[string]any{"type": "object", "properties": map[string]any{}, "additionalProperties": false}
	}
	if name == "panel_review" {
		return Schema[panelReviewArgs]()
	}
	schema := Schema[panelArguments]()
	fields := schema["properties"].(map[string]any)
	actions := panelReadActions
	if name == "panel_action" {
		actions = panelWriteActions
	}
	fields["action"] = map[string]any{"type": "string", "enum": actions}
	return schema
}

var panelReadActions = []string{"workers", "turns", "detail", "logs", "result", "receipt"}
var panelWriteActions = []string{"steer", "send", "cancel", "reply"}

func (h *MCPHost) handlePanelTool(ctx context.Context, name string, req *mcp.CallToolRequest) *mcp.CallToolResult {
	failure := func(e *Error) *mcp.CallToolResult { return panelToolResult(Response{Version: APIVersion, Error: e}) }
	if name == "panel_open" && !h.panelActive() {
		return failure(Fail("forbidden", "Open the panel in Codex Desktop"))
	}
	hint := mcpSourceHint(h.callerID, req, nil)
	if hint == nil || hint.SessionID == "" || ValidateSourceHint(hint) != nil {
		return failure(Fail("thread_required", "Open the panel in the originating local conversation"))
	}
	ctx = WithSourceHint(ctx, hint)
	if name == "panel_review" {
		return panelToolResult(h.reviewApproval(ctx, req))
	}
	raw := req.Params.Arguments
	if name == "panel_open" {
		raw = json.RawMessage(`{"action":"open"}`)
	}
	input, err := Decode[panelArguments](raw)
	if err != nil {
		return failure(PublicError(err))
	}
	if !input.forTool(name) {
		return failure(Fail("invalid_parameters", "Unsupported panel action"))
	}
	out, err := h.client.Call(ctx, panelOperation, "", raw)
	if err != nil {
		if name == "panel_action" {
			return panelToolResult(Response{Version: APIVersion, ID: input.OperationID, Error: Fail("result_unknown", "Check the original operation before continuing")})
		}
		return failure(PublicError(err))
	}
	if input.Action == "detail" && out.Error == nil {
		if data, ok := out.Data.(map[string]any); ok {
			h.mu.Lock()
			data["review_available"] = h.panel.active && h.panel.forms
			h.mu.Unlock()
		}
	}
	out.ID = input.OperationID
	return panelToolResult(out)
}

func panelToolResult(out Response) *mcp.CallToolResult {
	// App results remain structured. Never duplicate a transcript in model text.
	status := "OK"
	if out.Error != nil {
		status = out.Error.Code
	}
	return &mcp.CallToolResult{StructuredContent: out, Content: []mcp.Content{&mcp.TextContent{Text: status}}, IsError: out.Error != nil}
}

// The managed transport adds the private form fields only to the node call.
// No MCP tool accepts this envelope from the iframe or the model.
type PanelRequest struct {
	panelArguments
	ReviewLocale   string `json:"review_locale,omitempty"`
	ReviewRevision string `json:"review_revision,omitempty"`
	ReviewDecision string `json:"review_decision,omitempty"`
}

type panelArguments struct {
	Action             string              `json:"action"`
	WorkerID           string              `json:"worker_id,omitempty"`
	TurnID             string              `json:"turn_id,omitempty"`
	BeforeTurnID       string              `json:"before_turn_id,omitempty"`
	AttentionOnly      bool                `json:"attention_only,omitempty"`
	Cursor             string              `json:"cursor,omitempty"`
	Part               string              `json:"part,omitempty"`
	MaxBytes           int                 `json:"max_bytes,omitempty"`
	Limit              int                 `json:"limit,omitempty"`
	Tail               bool                `json:"tail,omitempty"`
	AfterSeq           int64               `json:"after_seq,omitempty"`
	BeforeSeq          int64               `json:"before_seq,omitempty"`
	AfterCommentarySeq int64               `json:"after_commentary_seq,omitempty"`
	OperationID        string              `json:"operation_id,omitempty"`
	Text               string              `json:"text,omitempty"`
	RequestID          string              `json:"request_id,omitempty"`
	Answers            map[string][]string `json:"answers,omitempty"`
	VisibleRequests    []string            `json:"visible_requests,omitempty"`
}

func (input panelArguments) forTool(name string) bool {
	switch name {
	case "panel_open":
		return input.Action == "open"
	case "panel_read":
		return slices.Contains(panelReadActions, input.Action)
	case "panel_action":
		return slices.Contains(panelWriteActions, input.Action) && strings.TrimSpace(input.OperationID) != ""
	default:
		return false
	}
}
