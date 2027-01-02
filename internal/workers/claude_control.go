package workers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

type claudeControlReply struct {
	err error
}

func (s *claudeSession) sendControl(ctx context.Context, req map[string]any) error {
	ch := make(chan claudeControlReply, 1)
	s.mu.Lock()
	if s.closed {
		err := s.closeErr
		if err == nil {
			err = errors.New("claude session closed")
		}
		s.mu.Unlock()
		return err
	}
	s.nextReq++
	reqID := fmt.Sprintf("ctrl_%d", s.nextReq)
	if s.pending == nil {
		s.pending = map[string]chan claudeControlReply{}
	}
	s.pending[reqID] = ch
	s.mu.Unlock()

	msg := map[string]any{
		"type":       "control_request",
		"request_id": reqID,
		"request":    req,
	}
	if err := s.writeJSON(msg); err != nil {
		s.mu.Lock()
		delete(s.pending, reqID)
		s.mu.Unlock()
		return err
	}

	select {
	case reply := <-ch:
		return reply.err
	case <-ctx.Done():
		s.mu.Lock()
		delete(s.pending, reqID)
		s.mu.Unlock()
		return ctx.Err()
	}
}

func (s *claudeSession) handleControlResponse(raw json.RawMessage) {
	var resp struct {
		Subtype   string `json:"subtype"`
		RequestID string `json:"request_id"`
		Error     string `json:"error"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil || resp.RequestID == "" {
		return
	}
	var err error
	if resp.Subtype == "error" || resp.Error != "" {
		err = errors.New(firstNonEmpty(resp.Error, "control request failed"))
	}
	s.mu.Lock()
	ch := s.pending[resp.RequestID]
	delete(s.pending, resp.RequestID)
	s.mu.Unlock()
	if ch != nil {
		ch <- claudeControlReply{err: err}
	}
}

type claudeCanUseToolMeta struct {
	ToolName       string
	DisplayName    string
	Description    string
	DecisionReason string
	BlockedPath    string
	ToolUseID      string
}

func (s *claudeSession) handleControlRequest(reqID string, raw json.RawMessage) {
	var req struct {
		Subtype        string          `json:"subtype"`
		ToolName       string          `json:"tool_name"`
		DisplayName    string          `json:"display_name"`
		Description    string          `json:"description"`
		DecisionReason string          `json:"decision_reason"`
		BlockedPath    string          `json:"blocked_path"`
		ToolUseID      string          `json:"tool_use_id"`
		Input          json.RawMessage `json:"input"`
	}
	_ = json.Unmarshal(raw, &req)
	if req.Subtype != "can_use_tool" {
		_ = s.writeJSON(map[string]any{
			"type": "control_response",
			"response": map[string]any{
				"subtype":    "error",
				"request_id": reqID,
				"error":      "unsupported control request",
			},
		})
		return
	}

	s.mu.Lock()
	active := s.active
	var handler InteractionHandler
	var turnCtx context.Context
	if active != nil {
		handler = active.onInteraction
		turnCtx = active.turnCtx
	}
	s.mu.Unlock()

	if handler != nil && active != nil {
		meta := claudeCanUseToolMeta{
			ToolName:       req.ToolName,
			DisplayName:    req.DisplayName,
			Description:    req.Description,
			DecisionReason: req.DecisionReason,
			BlockedPath:    req.BlockedPath,
			ToolUseID:      req.ToolUseID,
		}
		ireq := parseClaudeInteractionRequestWithMeta(meta, req.Input)
		if turnCtx == nil {
			turnCtx = context.Background()
		}
		go func() {
			dec, err := handler(turnCtx, ireq)
			if err != nil {
				dec = InteractionDecision{Decision: DecisionCancelTurn, Message: err.Error()}
			}
			respPayload, shouldInterrupt := buildClaudeInteractionReply(req.ToolName, req.Input, ireq, dec)
			if shouldInterrupt {
				s.mu.Lock()
				if s.active == active {
					if dec.Actor == "policy" {
						if ireq.Kind == InteractionInput {
							s.active.blockedCode = TurnBlockedUserInput
						} else {
							s.active.blockedCode = TurnBlockedApproval
						}
						s.active.blockedMsg = firstNonEmpty(dec.Message, "Blocked interactive request")
					} else {
						s.active.interrupted = true
					}
				}
				s.mu.Unlock()
			}
			_ = s.writeJSON(map[string]any{
				"type": "control_response",
				"response": map[string]any{
					"subtype":    "success",
					"request_id": reqID,
					"response":   respPayload,
				},
			})
			if shouldInterrupt {
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				defer cancel()
				_ = s.sendControl(ctx, map[string]any{"subtype": "interrupt"})
			}
		}()
		return
	}

	s.rejectUnhandledToolRequest(reqID, req.ToolName, req.Input)
}

// With no interaction handler, reply before interrupting so the CLI can finish its request.
func (s *claudeSession) rejectUnhandledToolRequest(reqID, toolName string, input json.RawMessage) {
	blockedCode := TurnBlockedApproval
	_, toolDesc := summarizeClaudeToolUse(toolName, input)
	blockedMsg := fmt.Sprintf("Claude Code requested interactive approval for %s, which is not supported in this milestone", firstNonEmpty(toolDesc, toolName, "tool"))
	if strings.EqualFold(toolName, "AskUserQuestion") {
		blockedCode = TurnBlockedUserInput
		blockedMsg = "Claude Code requested interactive user input, which is not supported in this milestone"
	}
	s.mu.Lock()
	if s.active != nil && s.active.blockedCode == "" {
		s.active.blockedCode = blockedCode
		s.active.blockedMsg = blockedMsg
	}
	s.mu.Unlock()
	s.emit(AdapterEvent{Kind: "system", Summary: blockedMsg})

	_ = s.writeJSON(map[string]any{
		"type": "control_response",
		"response": map[string]any{
			"subtype":    "success",
			"request_id": reqID,
			"response": map[string]any{
				"behavior":  "deny",
				"message":   blockedMsg,
				"interrupt": true,
			},
		},
	})
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = s.sendControl(ctx, map[string]any{"subtype": "interrupt"})
	}()
}
