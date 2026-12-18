package workers

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/harnesses"
)

type ReplyInput struct {
	RejectWaitingApproval bool
	Actor                 string
	CheckCaller           func() error
	OperationID           string
	TurnID                string
	RequestID             string
	WorkspaceID           string
	Text                  string
	Answers               map[string][]string
	EscalateToHuman       bool
	DeferSeconds          int
	Note                  string
}

type ReplyResult struct {
	Turn       Turn
	RequestID  string
	Escalated  bool
	Deferred   bool
	EscalateAt *time.Time
}

type replyReceiptKey struct{ turnID, operationID string }
type replyReceipt struct {
	result ReplyResult
	saved  time.Time
}

// ReplyTurn lets caller A answer a waiting_input question via workers_reply,
// defer escalation while verifying code, or explicitly escalate it to human UI
// with an optional verification note. Caller A is strictly forbidden from
// approving waiting_approval requests (EXEC-HARNESS-09) or answering secret inputs.
func (s *Service) ReplyTurn(in ReplyInput) (Turn, bool, error) {
	res, err := s.ReplyTurnWithReceipt(in)
	return res.Turn, res.Escalated, err
}

func humanApprovalPending() error {
	return automation.Fail("human_approval_pending", "A human must respond to the pending approval")
}

func (s *Service) waitingApprovalLocked(t Turn) bool {
	if t.State == TurnWaitingApproval {
		return true
	}
	pending := s.pendingForTurnLocked(t.ID)
	return pending != nil && pending.Kind == InteractionApproval
}

func (s *Service) ReplyTurnWithReceipt(in ReplyInput) (ReplyResult, error) {
	in.TurnID = strings.TrimSpace(in.TurnID)
	if in.TurnID == "" {
		return ReplyResult{}, automation.Fail("invalid_parameters", "turn_id is required")
	}
	s.mu.Lock()
	res, changed, err := s.replyTurnLocked(in)
	s.mu.Unlock()
	if changed {
		s.notifyWaiters(in.TurnID)
		s.notifyInteractionsChanged()
	}
	return res, err
}

func (s *Service) replyTurnLocked(in ReplyInput) (ReplyResult, bool, error) {
	t, err := s.store.GetTurn(in.TurnID)
	if errors.Is(err, ErrNotFound) {
		err = automation.Fail("not_found", "Turn not found")
	}
	if err != nil {
		return ReplyResult{}, false, err
	}
	if in.WorkspaceID != "" && t.WorkspaceID != in.WorkspaceID {
		if w, wErr := s.store.GetWorker(t.WorkerID); wErr != nil || !harnesses.WorkspaceIDMatchesRoot(w.WorkspaceID, w.WorkspaceRoot, in.WorkspaceID) {
			return ReplyResult{}, false, automation.Fail("workspace_mismatch", "Turn belongs to a different workspace")
		}
	}
	if in.RejectWaitingApproval && s.waitingApprovalLocked(t) {
		return ReplyResult{}, false, humanApprovalPending()
	}
	now := s.now().UTC()
	key := replyReceiptKey{in.TurnID, in.OperationID}
	if in.OperationID != "" {
		if receipt, ok := s.replyReceipts[key]; ok && now.Sub(receipt.saved) < 24*time.Hour {
			return receipt.result, false, nil
		}
		for k, receipt := range s.replyReceipts {
			if now.Sub(receipt.saved) >= 24*time.Hour {
				delete(s.replyReceipts, k)
			}
		}
		if len(s.replyReceipts) >= 4096 {
			return ReplyResult{}, false, automation.Fail("busy", "Worker reply receipt capacity is exhausted")
		}
	}
	pi, err := s.pendingReplyLocked(t, strings.TrimSpace(in.RequestID))
	if err != nil {
		return ReplyResult{}, false, err
	}
	if in.CheckCaller != nil {
		if err = in.CheckCaller(); err != nil {
			return ReplyResult{}, false, err
		}
	}
	res, err := s.applyReplyLocked(pi, in, now)
	if err != nil {
		return ReplyResult{}, false, err
	}
	res.Turn, _ = s.store.GetTurn(in.TurnID)
	res.Turn.PendingInteraction = s.pendingForTurnLocked(in.TurnID)
	if in.OperationID != "" {
		if s.replyReceipts == nil {
			s.replyReceipts = make(map[replyReceiptKey]replyReceipt)
		}
		s.replyReceipts[key] = replyReceipt{res, now}
	}
	return res, true, nil
}

func (s *Service) pendingReplyLocked(t Turn, id string) (*pendingInteraction, error) {
	if t.State != TurnWaitingInput && t.State != TurnWaitingApproval {
		return nil, automation.Fail("conflict", fmt.Sprintf("Turn is no longer waiting for input (current state: %s)", t.State))
	}
	if id == "" {
		if t.State == TurnWaitingApproval {
			return nil, automation.Fail("forbidden", "Caller cannot approve waiting_approval requests; human confirmation is required in desktop or Web UI")
		}
		ordered := s.pendingListForTurnLocked(t.ID)
		if len(ordered) > 0 {
			return ordered[0], nil
		}
	} else if pi := s.interactions[id]; pi != nil && !pi.isResolved() && pi.snapshot().TurnID == t.ID {
		return pi, nil
	}
	return nil, automation.Fail("not_found", "Pending input request not found")
}

func (s *Service) applyReplyLocked(pi *pendingInteraction, in ReplyInput, now time.Time) (ReplyResult, error) {
	snap := pi.snapshot()
	if snap.Kind != InteractionInput {
		return ReplyResult{}, automation.Fail("forbidden", "Caller cannot approve waiting_approval requests; human confirmation is required in desktop or Web UI")
	}
	if hasSecretQuestion(snap.Questions) {
		return ReplyResult{}, automation.Fail("forbidden", "Secret input questions require direct human entry in desktop or Web UI")
	}
	hasAnswer := strings.TrimSpace(in.Text) != "" || len(in.Answers) > 0
	if in.DeferSeconds > 0 && (in.EscalateToHuman || hasAnswer) {
		return ReplyResult{}, automation.Fail("invalid_parameters", "Cannot combine defer_seconds with escalation or answers")
	}
	actor := firstNonEmptyStr(in.Actor, "caller")
	res := ReplyResult{RequestID: snap.RequestID}
	if in.EscalateToHuman || in.DeferSeconds > 0 {
		err := s.updateReplyEscalationLocked(pi, in, now, actor, &res)
		return res, err
	}
	if !hasAnswer {
		return ReplyResult{}, automation.Fail("invalid_parameters", "Provide text, answers, defer_seconds, or escalate_to_human")
	}
	if err := validateInputReplyAnswers(snap.Questions, snap.ExplicitRequired, in.Text, in.Answers); err != nil {
		return ReplyResult{}, err
	}
	if !pi.claim() {
		return ReplyResult{}, automation.Fail("conflict", "Input request was already resolved")
	}
	delete(s.interactions, snap.RequestID)
	s.syncTurnInteractionStateLocked(in.TurnID, nil, "", resolvedInteractionProgress(InteractionInput, DecisionAnswer), now, true)
	pi.deliver(InteractionDecision{Decision: DecisionAnswer, Text: strings.TrimSpace(in.Text), Answers: in.Answers, Actor: actor})
	return res, nil
}

func (s *Service) updateReplyEscalationLocked(pi *pendingInteraction, in ReplyInput, now time.Time, actor string, res *ReplyResult) error {
	note := truncateSummary(strings.TrimSpace(in.Note), 1000)
	pi.mu.Lock()
	if pi.resolved || pi.view.VisibleToHuman && !in.EscalateToHuman {
		pi.mu.Unlock()
		return automation.Fail("conflict", "The question was already resolved or escalated")
	}
	if in.EscalateToHuman {
		pi.view.VisibleToHuman = true
		pi.view.EscalateAt = nil
		res.Escalated = true
	} else {
		if in.DeferSeconds < MinDeferSeconds || in.DeferSeconds > MaxDeferSeconds {
			pi.mu.Unlock()
			return automation.Fail("invalid_parameters", "defer_seconds is outside the permitted interval")
		}
		nextAt := now.Add(time.Duration(in.DeferSeconds) * time.Second)
		pi.view.ClaimedByCaller = true
		pi.view.DeferCount++
		pi.view.EscalateAt = &nextAt
		res.Deferred, res.EscalateAt = true, &nextAt
	}
	if note != "" {
		pi.view.EscalationNote = note
	}
	pi.mu.Unlock()

	kind, logMessage, progress := "input_escalated", actor+" escalated question to human", ""
	if actor == "caller" {
		logMessage = "Caller escalated question to human"
	}
	if res.Escalated {
		pi.stopEscalationTimer()
	} else {
		pi.resetEscalationTimer(time.Duration(in.DeferSeconds) * time.Second)
		kind, logMessage = "input_deferred", fmt.Sprintf("%s deferred human escalation by %ds", actor, in.DeferSeconds)
		if actor == "caller" {
			logMessage = fmt.Sprintf("Caller verifying question; deferred human escalation by %ds", in.DeferSeconds)
		}
		if head := s.pendingForTurnLocked(in.TurnID); head != nil && head.RequestID == res.RequestID {
			progress = logMessage
		}
	}
	if note != "" {
		logMessage += ": " + truncateSummary(note, 160)
	}
	s.syncTurnInteractionStateLocked(in.TurnID, nil, progress, "", now, false)
	s.appendInteractionLog(in.TurnID, kind, logMessage)
	return nil
}
