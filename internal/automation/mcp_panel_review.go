package automation

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// The App can ask to open a form, but cannot supply its description, options
// or decision. Both node calls use the same thread from the host request.
type panelReviewArgs struct {
	TurnID    string `json:"turn_id"`
	RequestID string `json:"request_id"`
	Locale    string `json:"locale"`
}

func (h *MCPHost) reviewApproval(ctx context.Context, req *mcp.CallToolRequest) Response {
	args, err := Decode[panelReviewArgs](req.Params.Arguments)
	if err != nil || args.TurnID == "" || args.RequestID == "" || !i18n.ValidLocale(args.Locale) {
		return Response{Version: APIVersion, Error: Fail("invalid_parameters", "A pending approval and supported locale are required")}
	}
	input := PanelRequest{
		panelArguments: panelArguments{Action: "review", TurnID: args.TurnID, RequestID: args.RequestID},
		ReviewLocale:   args.Locale,
	}
	prompt := h.callPanelReview(ctx, input)
	if prompt.Error != nil {
		return prompt
	}
	data, _ := prompt.Data.(map[string]any)
	message, _ := data["message"].(string)
	revision, _ := data["revision"].(string)
	if message == "" || revision == "" {
		return Response{Version: APIVersion, Error: Fail("invalid_response", "Approval details unavailable")}
	}

	// No node request or worker lock stays open while the person reads the form.
	formCtx, cancel := context.WithTimeout(ctx, 50*time.Second)
	defer cancel()
	form := approvalForm(args.Locale, message)
	reply, err := req.Session.Elicit(formCtx, form)
	decision, dismissed := approvalChoice(args.Locale, reply)
	if err != nil || formCtx.Err() != nil || decision == "" {
		// A host may decline automatically without showing a form. Leave
		// the popup fallback enabled unless a person dismissed the form.
		unavailable := err != nil || formCtx.Err() != nil || !dismissed
		return Response{Version: APIVersion, Data: map[string]any{"status": "pending", "unavailable": unavailable}}
	}
	input.ReviewRevision = revision
	input.ReviewDecision = decision
	return h.callPanelReview(ctx, input)
}

func (h *MCPHost) callPanelReview(ctx context.Context, input PanelRequest) Response {
	raw, err := json.Marshal(input)
	if err != nil {
		return Response{Version: APIVersion, Error: PublicError(err)}
	}
	out, err := h.client.Call(ctx, panelOperation, "", raw)
	if err != nil {
		return Response{Version: APIVersion, Error: PublicError(err)}
	}
	return out
}

func approvalForm(locale, message string) *mcp.ElicitParams {
	// A required choice without a default keeps a host's generic decline
	// separate from the user's explicit decision to deny the AGY request.
	return &mcp.ElicitParams{
		Mode: "form", Message: message,
		RequestedSchema: map[string]any{
			"type": "object", "required": []string{"decision"},
			"properties": map[string]any{
				"decision": map[string]any{
					"type": "string", "title": i18n.T(locale, "web.codex_panel.review_choice"),
					"enum": []string{
						i18n.T(locale, "web.codex_panel.review_later"),
						i18n.T(locale, "common.worker_action.deny"),
						i18n.T(locale, "common.worker_action.allow_once"),
					},
				},
			},
		},
	}
}

func approvalChoice(locale string, reply *mcp.ElicitResult) (decision string, dismissed bool) {
	if reply == nil || reply.Action != "accept" || len(reply.Content) != 1 {
		return "", reply != nil && reply.Action == "cancel"
	}
	switch reply.Content["decision"] {
	case i18n.T(locale, "web.codex_panel.review_later"):
		// Some hosts have no cancel button. Dismiss without deciding.
		return "", true
	case i18n.T(locale, "common.worker_action.deny"):
		return "deny", false
	case i18n.T(locale, "common.worker_action.allow_once"):
		return "allow_once", false
	}
	return "", false
}
