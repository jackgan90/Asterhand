package app

import (
	"context"
	"fmt"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/harnesses"
	"github.com/jackgan90/Asterhand/internal/workers"
)

type workerSteerInput struct {
	TurnID      string `json:"turn_id" description:"Currently running turn_id returned by workers_send"`
	WorkspaceID string `json:"workspace_id,omitempty" description:"Optional expected workspace_id to guard against cross-project mismatch"`
	Text        string `json:"text" description:"Mid-turn steering guidance or correction to inject into the running turn"`
}

type workerSteerView struct {
	Turn         workers.Turn `json:"turn"`
	Steered      bool         `json:"steered"`
	DeliveryMode string       `json:"delivery_mode,omitempty"`
	NextStep     string       `json:"next_step,omitempty"`
}

type workerReplyInput struct {
	TurnID          string                 `json:"turn_id" description:"Turn identifier currently in waiting_input state"`
	RequestID       string                 `json:"request_id,omitempty" description:"Optional specific pending interaction request_id when multiple questions are queued in the same turn"`
	WorkspaceID     string                 `json:"workspace_id,omitempty" description:"Optional expected workspace_id to guard against cross-project mismatch"`
	Text            string                 `json:"text,omitempty" description:"Plain-text answer to the worker's business question (omit if using answers, defer_seconds, or escalate_to_human)"`
	Answers         map[string][]string    `json:"answers,omitempty" description:"Optional structured map of question_id to selected answer strings"`
	EscalateToHuman bool                   `json:"escalate_to_human,omitempty" description:"Set true when caller cannot decide and wants to escalate the question immediately to the human desktop/Web prompt"`
	DeferSeconds    automation.OptionalInt `json:"defer_seconds,omitempty,omitzero" description:"Defer automatic escalation to human UI by 30..300 seconds while caller verifies code or runs checks (repeatable; cannot combine with text/answers/escalate_to_human)"`
	Note            string                 `json:"note,omitempty" description:"Optional verification summary or decision context attached when deferring or escalating to the human UI"`
}

type workerReplyView struct {
	Turn       workers.Turn `json:"turn"`
	RequestID  string       `json:"request_id,omitempty"`
	Escalated  bool         `json:"escalated,omitempty"`
	Deferred   bool         `json:"deferred,omitempty"`
	EscalateAt *time.Time   `json:"escalate_at,omitempty"`
}

func (a *App) registerWorkerSteer(r *automation.Registry) {
	automation.Register(r, automation.Definition{
		Name:          "workers_steer",
		Description:   "Send guidance to an actively running worker with supports_steer=true (Codex turn/steer RPC; Antigravity ACP concurrent session/prompt; Claude Code stream-json stdin at the next tool boundary); never cancels or restarts turns on unsupported harnesses",
		Role:          "execute",
		Toolset:       automation.ToolsetCollab,
		Write:         true,
		Control:       true,
		ScopeFamily:   automation.ScopeWorkers,
		DataSchema:    automation.Schema[workerSteerView](),
		TextProjector: automation.RichMCPText,
	}, func(v workerSteerInput) string { return v.TurnID },
		func(p automation.Principal, v workerSteerInput) error { return scopeWorkers(p, v.TurnID) },
		func(ctx context.Context, call automation.Call, v workerSteerInput) (automation.Outcome, error) {
			if a.Workers == nil {
				return automation.Outcome{}, automation.Fail("unavailable", "Workers service is unavailable")
			}
			t, err := a.Workers.SteerTurn(ctx, workers.SteerInput{
				TurnID:      v.TurnID,
				WorkspaceID: v.WorkspaceID,
				Text:        v.Text,
				CheckCaller: call.Check,
			})
			if err != nil {
				return automation.Outcome{}, err
			}
			a.notifyWorkers()
			deliveryMode := "rpc"
			nextStep := fmt.Sprintf("Steering message injected into running turn. Continue calling workers_wait(turn_id=%q) to observe worker progress and response.", t.ID)
			if t.HarnessID == harnesses.HarnessClaudeCode {
				deliveryMode = "tool_boundary"
				nextStep = fmt.Sprintf("Steering message queued on Claude stream-json stdin (takes effect at the next tool boundary; if Claude has already entered final text generation with no remaining tool calls, check the final answer and follow up with workers_send if needed). Continue calling workers_wait(turn_id=%q).", t.ID)
			}
			if t.HarnessID == harnesses.HarnessAntigravity {
				deliveryMode = "native_rpc"
				nextStep = fmt.Sprintf("Antigravity accepted the mid-turn steer message on the active ACP turn. Continue calling workers_wait(turn_id=%q).", t.ID)
			}
			return automation.Outcome{
				Accepted: true,
				Data:     fitSteerViewBudget(workerSteerView{Turn: t, Steered: true, DeliveryMode: deliveryMode, NextStep: nextStep}),
				Summary:  map[string]any{"worker_id": t.WorkerID, "turn_id": t.ID, "state": t.State, "steered": true, "delivery_mode": deliveryMode},
			}, nil
		})
}

func (a *App) registerWorkerReply(r *automation.Registry) {
	automation.Register(r, automation.Definition{
		Name:          "workers_reply",
		Description:   "Answer a worker turn's waiting_input business question, defer human escalation (defer_seconds=30..300) while verifying code, or escalate to human UI with an optional verification note (cannot approve waiting_approval)",
		Role:          "execute",
		Toolset:       automation.ToolsetCollab,
		Write:         true,
		Control:       true,
		ScopeFamily:   automation.ScopeWorkers,
		DataSchema:    automation.Schema[workerReplyView](),
		TextProjector: automation.RichMCPText,
	}, func(v workerReplyInput) string { return v.TurnID },
		func(p automation.Principal, v workerReplyInput) error { return scopeWorkers(p, v.TurnID) },
		func(ctx context.Context, call automation.Call, v workerReplyInput) (automation.Outcome, error) {
			if a.Workers == nil {
				return automation.Outcome{}, automation.Fail("unavailable", "Workers service is unavailable")
			}
			deferSec, err := optionalIntRange(v.DeferSeconds, "defer_seconds", 0, workers.MinDeferSeconds, workers.MaxDeferSeconds)
			if err != nil {
				return automation.Outcome{}, err
			}
			res, err := a.Workers.ReplyTurnWithReceipt(workers.ReplyInput{
				OperationID:     call.Identity.NativeID(),
				TurnID:          v.TurnID,
				RequestID:       v.RequestID,
				WorkspaceID:     v.WorkspaceID,
				Text:            v.Text,
				Answers:         v.Answers,
				EscalateToHuman: v.EscalateToHuman,
				DeferSeconds:    deferSec,
				Note:            v.Note,
			})
			if err != nil {
				return automation.Outcome{}, err
			}
			summary := map[string]any{
				"worker_id":  res.Turn.WorkerID,
				"turn_id":    res.Turn.ID,
				"request_id": res.RequestID,
				"state":      res.Turn.State,
				"escalated":  res.Escalated,
				"deferred":   res.Deferred,
			}
			if res.EscalateAt != nil {
				summary["escalate_at"] = res.EscalateAt.UTC()
			}
			return automation.Outcome{
				Accepted: true,
				Data: fitReplyViewBudget(workerReplyView{
					Turn:       res.Turn,
					RequestID:  res.RequestID,
					Escalated:  res.Escalated,
					Deferred:   res.Deferred,
					EscalateAt: res.EscalateAt,
				}),
				Summary: summary,
			}, nil
		})
}
