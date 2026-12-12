package workers

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

func (s *acpSession) awaitPromptResponse(ch <-chan rpcReply, active *acpActiveTurn) {
	s.mu.Lock()
	curID := active.currentPromptID
	s.mu.Unlock()
	rep := s.waitPromptWithSteer(curID, ch, active)
	raw, err, localClose := rep.result, rep.err, rep.localClose

	s.mu.Lock()
	if s.active == active {
		s.active = nil
	}
	commentary := append([]NativeItem(nil), active.commentaryItems...)
	answerText := strings.TrimSpace(active.answerBuf.String())
	blockedCode := active.blockedCode
	blockedMsg := active.blockedMsg
	interrupted := active.interrupted
	s.mu.Unlock()

	var (
		stopReason   string
		unmarshalErr error
	)
	if err == nil {
		var resp struct {
			StopReason string `json:"stopReason"`
		}
		unmarshalErr = json.Unmarshal(raw, &resp)
		stopReason = strings.TrimSpace(resp.StopReason)
		if unmarshalErr == nil && isValidACPAcceptedStopReason(stopReason) {
			s.emitAcceptedFor(active)
		}
	}

	if blockedCode != "" {
		items := buildACPItems(commentary, active.turnID, answerText, "partial_answer")
		active.finish(TurnOutcome{
			State:        blockedCode,
			NativeTurnID: active.turnID,
			Items:        items,
			ErrorCode:    blockedCode,
			ErrorMessage: blockedMsg,
			LocalClose:   localClose,
		})
		return
	}
	if err != nil {
		items := buildACPItems(commentary, active.turnID, answerText, "partial_answer")
		if interrupted {
			active.finish(TurnOutcome{
				State:        TurnInterrupted,
				NativeTurnID: active.turnID,
				Items:        items,
				ErrorCode:    "cancelled",
				ErrorMessage: "Interrupted",
				LocalClose:   localClose,
			})
			return
		}
		errCode := s.acpErrorPrefix() + "_turn_failed"
		if errors.Is(err, errAgyLoginRequired) {
			errCode = "login_required"
		}
		active.finish(TurnOutcome{
			State:        TurnFailed,
			NativeTurnID: active.turnID,
			Items:        items,
			ErrorCode:    errCode,
			ErrorMessage: err.Error(),
			LocalClose:   localClose,
		})
		return
	}

	if unmarshalErr != nil || stopReason == "" {
		items := buildACPItems(commentary, active.turnID, answerText, "partial_answer")
		active.finish(TurnOutcome{
			State:        TurnFailed,
			NativeTurnID: active.turnID,
			Items:        items,
			ErrorCode:    s.acpErrorPrefix() + "_invalid_response",
			ErrorMessage: "ACP prompt response missing valid stopReason",
		})
		return
	}
	s.finishPromptWithStopReason(active, commentary, answerText, stopReason, interrupted)
}

func (s *acpSession) finishPromptWithStopReason(active *acpActiveTurn, commentary []NativeItem, answerText, stopReason string, interrupted bool) {
	if stopReason == "cancelled" || interrupted {
		items := buildACPItems(commentary, active.turnID, answerText, "partial_answer")
		active.finish(TurnOutcome{
			State:        TurnInterrupted,
			NativeTurnID: active.turnID,
			Items:        items,
			ErrorCode:    "cancelled",
			ErrorMessage: "Interrupted",
		})
		return
	}
	if stopReason != "end_turn" {
		items := buildACPItems(commentary, active.turnID, answerText, "partial_answer")
		harness := "DeepSeek"
		if s.adapter != nil && s.adapter.agy != nil {
			harness = "Antigravity"
		}
		state, code, msg := classifyACPStopReason(harness, stopReason)
		active.finish(TurnOutcome{
			State:        state,
			NativeTurnID: active.turnID,
			Items:        items,
			ErrorCode:    code,
			ErrorMessage: msg,
		})
		return
	}

	items := buildACPItems(commentary, active.turnID, answerText, "final_answer")
	if answerText != "" && active.onEvent != nil {
		item := items[len(items)-1]
		active.onEvent(AdapterEvent{
			Kind:    "item",
			ItemID:  item.ItemID,
			Phase:   "final_answer",
			Summary: truncateSummary(answerText, 160),
			Item:    &item,
		})
	}
	active.finish(TurnOutcome{
		State:        TurnCompleted,
		NativeTurnID: active.turnID,
		Items:        items,
	})
}

func (s *acpSession) emitAcceptedFor(active *acpActiveTurn) {
	if active == nil {
		return
	}
	s.mu.Lock()
	if active.acceptedSent || active.onEvent == nil || active.sessionID == "" {
		s.mu.Unlock()
		return
	}
	active.acceptedSent = true
	ev := AdapterEvent{
		Kind:            "turn_accepted",
		NativeSessionID: active.sessionID,
		AttemptTurnID:   active.attemptTurnID,
	}
	fn := active.onEvent
	s.mu.Unlock()
	fn(ev)
}

func isValidACPAcceptedStopReason(stopReason string) bool {
	switch stopReason {
	case "end_turn", "max_tokens", "max_turn_requests", "refusal", "cancelled":
		return true
	default:
		return false
	}
}

func classifyACPStopReason(harness, stopReason string) (state, code, msg string) {
	switch stopReason {
	case "max_tokens":
		return TurnInterrupted, "max_tokens", harness + " stopped before completing because the output token limit (max_tokens) was reached; partial output was preserved."
	case "max_turn_requests":
		return TurnInterrupted, "max_turn_requests", harness + " stopped before completing because the maximum number of model requests for this turn (max_turn_requests) was reached; partial output was preserved."
	case "refusal":
		return TurnFailed, "refusal", harness + " refused to complete this turn (refusal); any partial output was preserved."
	default:
		if harness == "Antigravity" {
			return TurnInterrupted, "antigravity_unknown_stop_reason", "Antigravity returned an unrecognized stop reason. Any partial output was preserved."
		}
		return TurnInterrupted, stopReason, fmt.Sprintf("%s stopped before completing the turn (stop_reason=%s); any partial output was preserved.", harness, stopReason)
	}
}

func buildACPItems(commentary []NativeItem, turnID, text, phase string) []NativeItem {
	items := append([]NativeItem(nil), commentary...)
	if text == "" {
		return items
	}
	return append(items, NativeItem{
		ItemID: turnID + "_answer",
		Type:   "agentMessage",
		Phase:  phase,
		Text:   text,
	})
}
