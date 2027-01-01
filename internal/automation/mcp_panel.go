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
	codexPanelResourceURI       = "ui://asterhand/codex/panel-v1.html"
	antigravityPanelResourceURI = "ui://asterhand/antigravity/panel-v1.html"
	panelContentType            = "text/html;profile=mcp-app"
	panelOperation              = "_desktop_worker_view"
	panelOpenNextStepPrefix     = "Call panel_open({}) once now to open the Asterhand side pane for this conversation, then "
)

type panelOpenMode int

const (
	panelOpenOnSendResult panelOpenMode = iota
	panelOpenViaEntrypointTool
)

// PanelHostInfo exposes connection-level host identity and interactive
// capabilities on panel_open and panel_read(action="workers") responses.
type PanelHostInfo struct {
	ID                 string `json:"id"`
	Name               string `json:"name"`
	ReviewAvailable    bool   `json:"review_available"`
	PreviewIncremental bool   `json:"preview_incremental,omitempty"`
}

type panelHostProfile struct {
	CallerID                        string
	HostName                        string
	ResourceURI                     string
	OpenMode                        panelOpenMode
	AllowApprovalForms              bool
	ListEntryWithoutUICapability    bool
	RequiresStatefulFormNegotiation bool
	RequiresInitializeForUI         bool
	EntryVisibility                 []string
	EntryDescription                string
	CompactOpenResponse             bool
	resourceMeta                    func() mcp.Meta
	entrypointMeta                  func() mcp.Meta
}

func lookupPanelHostProfile(callerID string) *panelHostProfile {
	switch callerID {
	case "codex":
		return &panelHostProfile{
			CallerID:                        "codex",
			HostName:                        "Codex",
			ResourceURI:                     codexPanelResourceURI,
			OpenMode:                        panelOpenOnSendResult,
			AllowApprovalForms:              true,
			ListEntryWithoutUICapability:    true,
			RequiresStatefulFormNegotiation: true,
			EntryVisibility:                 []string{"app"},
			resourceMeta: func() mcp.Meta {
				// A closed dispatch view must not offer an inline copy of the
				// side panel alongside a manually reopened thread entry.
				display := mcp.Meta{
					"availableDisplayModes": []string{"fullscreen"},
					"preferredDisplayMode":  "fullscreen",
				}
				return mcp.Meta{"openai/ui": display, "ui": display}
			},
			entrypointMeta: func() mcp.Meta {
				return mcp.Meta{"openai/ui": mcp.Meta{
					"entrypoints": []mcp.Meta{{"type": "thread"}},
				}}
			},
		}
	case "antigravity":
		return &panelHostProfile{
			CallerID:                        "antigravity",
			HostName:                        "Antigravity",
			ResourceURI:                     antigravityPanelResourceURI,
			OpenMode:                        panelOpenViaEntrypointTool,
			AllowApprovalForms:              false,
			ListEntryWithoutUICapability:    false,
			RequiresStatefulFormNegotiation: false,
			RequiresInitializeForUI:         true,
			EntryVisibility:                 []string{"model", "app"},
			EntryDescription:                "Open the read-only Asterhand collaboration side pane for this conversation (call with empty arguments {} once when instructed after workers_send or when the user asks to view the side pane).",
			CompactOpenResponse:             true,
			resourceMeta: func() mcp.Meta {
				return mcp.Meta{"ui": mcp.Meta{"prefersBorder": false}}
			},
			entrypointMeta: func() mcp.Meta {
				return mcp.Meta{"com.google.antigravity/ui": mcp.Meta{
					"entrypoints": []mcp.Meta{{
						"type":                 "aux_pane",
						"title":                "Asterhand",
						"hideFloatingComposer": true,
					}},
				}}
			},
		}
	default:
		return nil
	}
}

// Each MCP host serves one stdio connection. Permission (allowed), host profile
// & HTML availability (listed), and UI capability negotiation (active) are kept
// orthogonal so initialization order never drops the panel entry.
type desktopPanel struct {
	profile         *panelHostProfile
	html            func() string
	allowed         bool
	supported       bool
	forms           bool
	mountedTools    map[string]struct{}
	resourceMounted bool
	resourceURI     string
}

func (h *MCPHost) enablePanelNegotiation(panelHTML func(callerID string) string) {
	profile := lookupPanelHostProfile(h.callerID)
	if panelHTML == nil || profile == nil {
		return
	}
	html := func() string { return panelHTML(profile.CallerID) }
	if html() == "" {
		return
	}
	h.mu.Lock()
	h.panel.profile = profile
	h.panel.html = html
	h.syncPanelLocked()
	h.mu.Unlock()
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
			hasUI := caps != nil && caps.Extensions["io.modelcontextprotocol/ui"] != nil
			if discover && !hasUI && profile.RequiresInitializeForUI {
				return nil, &jsonrpc.Error{Code: jsonrpc.CodeMethodNotFound, Message: "Use initialize for desktop UI negotiation"}
			}
			if hasUI {
				forms := profile.AllowApprovalForms && caps.Elicitation != nil && (caps.Elicitation.Form != nil || caps.Elicitation.URL == nil)
				// Some hosts probe stateless server/discover first, which cannot
				// send elicitation/create. Negotiate initialize when forms exist.
				if discover && forms && profile.RequiresStatefulFormNegotiation {
					return nil, &jsonrpc.Error{Code: jsonrpc.CodeMethodNotFound, Message: "Use initialize for desktop forms"}
				}
				h.mu.Lock()
				h.panel.supported = true
				h.panel.forms = forms
				h.syncPanelLocked()
				h.mu.Unlock()
			}
			res, err := next(ctx, method, req)
			if err == nil && hasUI {
				// Advertise resources capability on UI-capable desktop connections even
				// when the panel toggle starts OFF, so hot-enabling later via AddResource
				// works without restarting the host app.
				ensurePanelResourceCapability(res)
			}
			return res, err
		}
	})
}

func ensurePanelResourceCapability(res mcp.Result) {
	switch r := res.(type) {
	case *mcp.InitializeResult:
		if r == nil {
			return
		}
		if r.Capabilities == nil {
			r.Capabilities = &mcp.ServerCapabilities{}
		}
		if r.Capabilities.Resources == nil {
			r.Capabilities.Resources = &mcp.ResourceCapabilities{ListChanged: true}
		}
	case *mcp.DiscoverResult:
		if r == nil {
			return
		}
		if r.Capabilities == nil {
			r.Capabilities = &mcp.ServerCapabilities{}
		}
		if r.Capabilities.Resources == nil {
			r.Capabilities.Resources = &mcp.ResourceCapabilities{ListChanged: true}
		}
	}
}

func (p *desktopPanel) active() bool {
	return p.allowed && p.profile != nil && p.html != nil && p.supported
}

func (h *MCPHost) resolvePanelHTML(ctx context.Context) (string, error) {
	h.mu.Lock()
	active, fallbackHTML := h.panel.active(), h.panel.html
	h.mu.Unlock()
	denied := Fail("forbidden", "Desktop panel is disabled")
	if !active {
		return "", denied
	}

	var html string
	if provider, ok := h.client.(PanelHTMLProvider); ok {
		doc, err := provider.FetchPanelHTML(ctx)
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if err == nil {
			html = doc.HTML
		} else {
			if err := h.checkPanelFallback(ctx, err); err != nil {
				return "", err
			}
			html = fallbackHTML()
		}
	} else {
		html = fallbackHTML()
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if ok, _ := h.panelActive(); !ok {
		return "", denied
	}
	return html, nil
}

// An older daemon can reject the route before authenticating the token.
// Only a successful capabilities call establishes current access in that case.
func (h *MCPHost) checkPanelFallback(ctx context.Context, fetchErr error) error {
	code := PublicError(fetchErr).Code
	switch {
	case isAuthDeniedCode(code):
		return fetchErr
	case code == "node_unavailable":
		return nil
	case code != "unsupported":
		return fetchErr
	}
	p, _, _, status := fetchLivePrincipal(ctx, h.client, h.callerID)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if status == principalAuthDenied || status == principalOnline && (!p.DesktopPanelEnabled || !p.AllowsToolset(ToolsetCollab)) {
		return Fail("forbidden", "Desktop panel is disabled")
	}
	if status != principalOnline {
		return Fail("invalid_response", "Could not verify desktop panel access")
	}
	return nil
}

func (h *MCPHost) panelActive() (bool, *panelHostProfile) {
	h.mu.Lock()
	defer h.mu.Unlock()
	active := h.panel.active()
	if !active {
		return false, nil
	}
	return true, h.panel.profile
}

func (h *MCPHost) panelHostInfo() (PanelHostInfo, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.panel.profile == nil {
		return PanelHostInfo{}, false
	}
	active := h.panel.active()
	return PanelHostInfo{
		ID:                 h.panel.profile.CallerID,
		Name:               h.panel.profile.HostName,
		ReviewAvailable:    active && h.panel.forms,
		PreviewIncremental: true,
	}, active
}

func (h *MCPHost) syncPanelLocked() {
	// Some hosts (Codex) build their New tab menu on a separate connection without
	// UI capabilities and need a directory-only entry; others (Antigravity) must
	// not advertise panel tools to non-UI headless CLI connections.
	listed := h.panel.allowed && h.panel.profile != nil && h.panel.html != nil &&
		(h.panel.profile.ListEntryWithoutUICapability || h.panel.supported)
	active := h.panel.active()

	desiredTools := map[string]struct{}{}
	if listed {
		desiredTools["panel_open"] = struct{}{}
	}
	if active {
		desiredTools["panel_read"] = struct{}{}
		desiredTools["panel_action"] = struct{}{}
		if h.panel.forms {
			desiredTools["panel_review"] = struct{}{}
		}
	}

	var toRemove []string
	for name := range h.panel.mountedTools {
		if _, keep := desiredTools[name]; !keep {
			toRemove = append(toRemove, name)
			delete(h.panel.mountedTools, name)
		}
	}
	if len(toRemove) > 0 {
		h.Server.RemoveTools(toRemove...)
	}

	if (!active || (h.panel.profile != nil && h.panel.resourceURI != h.panel.profile.ResourceURI)) && h.panel.resourceMounted {
		h.Server.RemoveResources(h.panel.resourceURI)
		h.panel.resourceMounted = false
		h.panel.resourceURI = ""
	}
	if active && !h.panel.resourceMounted {
		profile := h.panel.profile
		h.Server.AddResource(&mcp.Resource{URI: profile.ResourceURI, Name: "Asterhand", MIMEType: panelContentType},
			func(ctx context.Context, _ *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
				html, err := h.resolvePanelHTML(ctx)
				if err != nil {
					return nil, err
				}
				var meta mcp.Meta
				if profile.resourceMeta != nil {
					meta = profile.resourceMeta()
				}
				return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{
					URI: profile.ResourceURI, MIMEType: panelContentType, Text: html, Meta: meta,
				}}}, nil
			})
		h.panel.resourceMounted = true
		h.panel.resourceURI = profile.ResourceURI
	}

	if h.panel.mountedTools == nil {
		h.panel.mountedTools = map[string]struct{}{}
	}
	for _, name := range []string{"panel_open", "panel_read", "panel_action", "panel_review"} {
		if _, want := desiredTools[name]; !want {
			continue
		}
		if _, already := h.panel.mountedTools[name]; already {
			continue
		}
		h.addPanelToolLocked(name)
		h.panel.mountedTools[name] = struct{}{}
	}
}

func (h *MCPHost) addPanelToolLocked(name string) {
	profile := h.panel.profile
	visibility := []string{"app"}
	description := ""
	if name == "panel_open" && profile != nil {
		if len(profile.EntryVisibility) > 0 {
			visibility = append([]string(nil), profile.EntryVisibility...)
		}
		description = profile.EntryDescription
	}
	ui := mcp.Meta{"visibility": visibility}
	meta := mcp.Meta{"ui": ui}
	if name == "panel_open" && profile != nil {
		ui["resourceUri"] = profile.ResourceURI
		if profile.entrypointMeta != nil {
			for k, v := range profile.entrypointMeta() {
				meta[k] = v
			}
		}
	}
	h.Server.AddTool(&mcp.Tool{
		Name: name, Title: "Asterhand", Description: description, Meta: meta, InputSchema: panelInputSchema(name),
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: name == "panel_read" || name == "panel_open"},
	}, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return h.handlePanelTool(ctx, name, req), nil
	})
}

func panelInputSchema(name string) map[string]any {
	switch name {
	case "panel_open":
		return map[string]any{"type": "object", "properties": map[string]any{}, "additionalProperties": false}
	case "panel_read":
		return Schema[panelReadArgs]()
	case "panel_action":
		return Schema[panelActionArgs]()
	case "panel_review":
		return Schema[panelReviewArgs]()
	default:
		return map[string]any{"type": "object", "properties": map[string]any{}, "additionalProperties": false}
	}
}

var panelReadActions = []string{"workers", "turns", "detail", "logs", "result", "receipt"}
var panelWriteActions = []string{"steer", "send", "cancel", "reply"}

func (h *MCPHost) handlePanelTool(ctx context.Context, name string, req *mcp.CallToolRequest) *mcp.CallToolResult {
	failure := func(e *Error) *mcp.CallToolResult { return panelToolResult(Response{Version: APIVersion, Error: e}) }
	hostInfo, active := h.panelHostInfo()
	if name == "panel_open" && !active {
		return failure(Fail("forbidden", "Open the panel in a supported desktop host"))
	}
	hint := mcpSourceHint(h.callerID, req, nil)
	if hint == nil || hint.SessionID == "" || ValidateSourceHint(hint) != nil {
		return failure(&Error{Code: "thread_required", MessageKey: "err.desktop_panel.thread_required", Message: "Open the panel in the originating local conversation"})
	}
	ctx = WithSourceHint(ctx, hint)
	if name == "panel_review" {
		return panelToolResult(h.reviewApproval(ctx, req))
	}
	input, err := decodePanelToolInput(name, req.Params.Arguments)
	if err != nil {
		return failure(PublicError(err))
	}
	raw, err := json.Marshal(input)
	if err != nil {
		return failure(PublicError(err))
	}
	out, err := h.client.Call(ctx, panelOperation, "", raw)
	if err != nil {
		if name == "panel_action" {
			return panelToolResult(Response{Version: APIVersion, ID: input.OperationID, Error: Fail("result_unknown", "Check the original operation before continuing")})
		}
		return failure(PublicError(err))
	}
	if out.Error == nil && (input.Action == "open" || input.Action == "workers") {
		if info, ok := h.panelHostInfo(); ok {
			hostInfo = info
		}
		if input.Action == "open" && h.panelCompactOpenResponse() {
			out.Data = map[string]any{"opened": true, "host": hostInfo}
		} else {
			out.Data = withPanelHostInfo(out.Data, hostInfo)
		}
	}
	out.ID = input.OperationID
	return panelToolResult(out)
}

func (h *MCPHost) panelCompactOpenResponse() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.panel.profile != nil && h.panel.profile.CompactOpenResponse
}

func decodePanelToolInput(name string, raw json.RawMessage) (PanelRequest, error) {
	switch name {
	case "panel_open":
		if len(raw) > 0 {
			if _, err := Decode[Empty](raw); err != nil {
				return PanelRequest{}, err
			}
		}
		return PanelRequest{Action: "open"}, nil
	case "panel_read":
		args, err := Decode[panelReadArgs](raw)
		if err != nil {
			return PanelRequest{}, err
		}
		if !slices.Contains(panelReadActions, args.Action) {
			return PanelRequest{}, Fail("invalid_parameters", "Unsupported panel read action")
		}
		if args.PreviewMode.Set || args.PreviewCursor.Set {
			if args.Action != "detail" {
				return PanelRequest{}, Fail("invalid_parameters", "Preview parameters are only supported for detail action")
			}
		}
		if args.PreviewMode.Set && args.PreviewMode.Value != "incremental" && args.PreviewMode.Value != "skip" {
			return PanelRequest{}, Fail("invalid_parameters", "Unsupported preview mode")
		}
		if args.PreviewCursor.Set {
			if !args.PreviewMode.Set || args.PreviewMode.Value != "incremental" || args.PreviewCursor.Value == "" {
				return PanelRequest{}, Fail("invalid_parameters", "Preview cursor requires incremental preview mode and a non-empty cursor")
			}
		}
		return PanelRequest{
			Action:             args.Action,
			WorkerID:           args.WorkerID,
			TurnID:             args.TurnID,
			BeforeTurnID:       args.BeforeTurnID,
			AttentionOnly:      args.AttentionOnly,
			Cursor:             args.Cursor,
			Part:               args.Part,
			MaxBytes:           args.MaxBytes,
			Limit:              args.Limit,
			Tail:               args.Tail,
			AfterSeq:           args.AfterSeq,
			BeforeSeq:          args.BeforeSeq,
			AfterCommentarySeq: args.AfterCommentarySeq,
			PreviewMode:        args.PreviewMode.Value,
			PreviewCursor:      args.PreviewCursor.Value,
			OperationID:        args.OperationID,
			VisibleRequests:    args.VisibleRequests,
		}, nil
	case "panel_action":
		args, err := Decode[panelActionArgs](raw)
		if err != nil {
			return PanelRequest{}, err
		}
		if !slices.Contains(panelWriteActions, args.Action) || strings.TrimSpace(args.TurnID) == "" || strings.TrimSpace(args.OperationID) == "" {
			return PanelRequest{}, Fail("invalid_parameters", "Unsupported panel action or missing identity")
		}
		return PanelRequest{
			Action:      args.Action,
			TurnID:      args.TurnID,
			OperationID: args.OperationID,
			Text:        args.Text,
			RequestID:   args.RequestID,
			Answers:     args.Answers,
		}, nil
	default:
		return PanelRequest{}, Fail("invalid_parameters", "Unsupported panel tool")
	}
}

func withPanelHostInfo(data any, host PanelHostInfo) any {
	if m, ok := data.(map[string]any); ok {
		cp := make(map[string]any, len(m)+1)
		for k, v := range m {
			cp[k] = v
		}
		cp["host"] = host
		return cp
	}
	b, err := json.Marshal(data)
	if err != nil {
		return data
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil || m == nil {
		return data
	}
	m["host"] = host
	return m
}

func panelToolResult(out Response) *mcp.CallToolResult {
	// App results remain structured. Never duplicate a transcript in model text.
	status := "OK"
	if out.Error != nil {
		status = out.Error.Code
	}
	return &mcp.CallToolResult{StructuredContent: out, Content: []mcp.Content{&mcp.TextContent{Text: status}}, IsError: out.Error != nil}
}

// PanelRequest is the private node transport envelope for desktop panel calls.
// MCP tools expose separate, narrower schemas (panelReadArgs, panelActionArgs,
// panelReviewArgs) and never accept Review* fields from the iframe or model.
type PanelRequest struct {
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
	PreviewMode        string              `json:"preview_mode,omitempty"`
	PreviewCursor      string              `json:"preview_cursor,omitempty"`
	OperationID        string              `json:"operation_id,omitempty"`
	Text               string              `json:"text,omitempty"`
	RequestID          string              `json:"request_id,omitempty"`
	Answers            map[string][]string `json:"answers,omitempty"`
	VisibleRequests    []string            `json:"visible_requests,omitempty"`
	ReviewLocale       string              `json:"review_locale,omitempty"`
	ReviewRevision     string              `json:"review_revision,omitempty"`
	ReviewDecision     string              `json:"review_decision,omitempty"`
}

type panelReadArgs struct {
	Action             string         `json:"action" enum:"workers,turns,detail,logs,result,receipt"`
	WorkerID           string         `json:"worker_id,omitempty"`
	TurnID             string         `json:"turn_id,omitempty"`
	BeforeTurnID       string         `json:"before_turn_id,omitempty"`
	AttentionOnly      bool           `json:"attention_only,omitempty"`
	Cursor             string         `json:"cursor,omitempty"`
	Part               string         `json:"part,omitempty" enum:"answer,prompt"`
	MaxBytes           int            `json:"max_bytes,omitempty"`
	Limit              int            `json:"limit,omitempty"`
	Tail               bool           `json:"tail,omitempty"`
	AfterSeq           int64          `json:"after_seq,omitempty"`
	BeforeSeq          int64          `json:"before_seq,omitempty"`
	AfterCommentarySeq int64          `json:"after_commentary_seq,omitempty"`
	PreviewMode        OptionalString `json:"preview_mode,omitempty,omitzero" enum:"incremental,skip"`
	PreviewCursor      OptionalString `json:"preview_cursor,omitempty,omitzero"`
	OperationID        string         `json:"operation_id,omitempty"`
	VisibleRequests    []string       `json:"visible_requests,omitempty"`
}

type panelActionArgs struct {
	Action      string              `json:"action" enum:"steer,send,cancel,reply"`
	TurnID      string              `json:"turn_id"`
	OperationID string              `json:"operation_id"`
	Text        string              `json:"text,omitempty"`
	RequestID   string              `json:"request_id,omitempty"`
	Answers     map[string][]string `json:"answers,omitempty"`
}
