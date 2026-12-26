package app

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/operations"
	"github.com/jackgan90/Asterhand/internal/store"
	"github.com/jackgan90/Asterhand/internal/workers"
)

func (b *chatPlatformBridge) RecentChatResults(id string) ([]string, error) {
	rows, err := b.app.Store.RecentChatResults(id, 4)
	if err != nil {
		return nil, err
	}
	texts := make([]string, 0, len(rows))
	for _, row := range rows {
		var item conversation.ResultMessage
		if json.Unmarshal(row.Body, &item) != nil || item.Conversation != id {
			return nil, platformError("not_found")
		}
		texts = append(texts, platformPreview(item.Text, 1024))
	}
	return texts, nil
}

// The owner polls just its unresolved references, including references from
// before a restart. No notification preference or connected client is needed.
func (a *App) startChatResults(ctx context.Context) {
	a.shutdown.Add(1)
	go func() {
		defer a.shutdown.DoneTask()
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		var wg sync.WaitGroup
		defer wg.Wait()
		var active sync.Map
		slots := make(chan struct{}, 2)
		for {
			var watches []chatWork
			if err := a.Store.List(store.BucketChatWatch, &watches); err == nil {
				for _, w := range watches {
					if ctx.Err() != nil {
						return
					}
					if _, busy := active.Load(w.ID); busy {
						continue
					}
					ready := a.chatWorkFinished(&w)
					if ready == nil {
						continue
					}
					select {
					case slots <- struct{}{}:
						active.Store(w.ID, true)
						wg.Add(1)
						go func() {
							defer wg.Done()
							defer active.Delete(w.ID)
							defer func() { <-slots }()
							a.reportChatWork(ctx, w, *ready)
						}()
					default:
						// Keep the reference durable until a slot is free.
					}
				}
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}

type chatWorkFacts struct {
	state, details, answer string
}

func (a *App) chatWorkFinished(w *chatWork) *chatWorkFacts {
	if _, launching := a.chatLaunching.Load(w.ID); launching {
		return nil
	}
	// A launch or publication may have finished after the list snapshot.
	// Never recreate a removed watch or summarize an already published result.
	if err := a.Store.Get(store.BucketChatWatch, w.ID, w); err != nil {
		return nil
	}
	if w.Execution == "" && w.Text == "" {
		ok, err := a.recoverChatExecution(w)
		if err != nil {
			return nil
		}
		if !ok {
			return &chatWorkFacts{state: "unknown"}
		}
		if updated, err := a.Store.UpdateIfPresent(store.BucketChatWatch, w.ID, w); err != nil || !updated {
			return nil
		}
	}
	if w.Text != "" {
		return &chatWorkFacts{}
	}
	if w.Kind == "command" {
		return a.commandFacts(w)
	}
	return a.workerFacts(w)
}

func (a *App) commandFacts(w *chatWork) *chatWorkFacts {
	if a.Commands.LiveRun(w.Target, w.Execution) != nil {
		return nil
	}
	run, err := a.Commands.RunDetails(w.Target, w.Execution)
	if errors.Is(err, operations.ErrMissing) {
		return &chatWorkFacts{state: "unknown"}
	}
	if err != nil || run.Phase != "finished" {
		return nil
	}
	facts := &chatWorkFacts{state: run.Result}
	if run.Ended != nil {
		seconds := max(0, run.Ended.Sub(run.Started).Seconds())
		facts.details = i18n.T(i18n.Effective(), "chat.background.duration", map[string]string{"seconds": strconv.FormatFloat(seconds, 'f', 1, 64)})
	}
	if record := a.Commands.Run(w.Target, w.Execution); record != nil && len(record.Nodes) > 0 {
		failed := 0
		for _, n := range record.Nodes {
			if n.Result == "failed" {
				failed++
			}
		}
		facts.details += " " + i18n.T(i18n.Effective(), "chat.background.steps", map[string]string{"total": strconv.Itoa(len(record.Nodes)), "failed": strconv.Itoa(failed)})
	}
	return facts
}

func (a *App) workerFacts(w *chatWork) *chatWorkFacts {
	if time.Now().UnixMilli() < w.RetryAfter {
		return nil
	}
	turn, err := a.Workers.GetTurn(w.Execution, "")
	var domain *automation.Error
	if errors.As(err, &domain) && domain.Code == "not_found" {
		return &chatWorkFacts{state: "unknown"}
	}
	if err != nil {
		return nil
	}
	if turn.WorkerID != w.Target || turn.ActorID != chatPlatformActor || turn.OperationID != w.Operation {
		return &chatWorkFacts{state: "unknown"}
	}
	if turn.State == workers.TurnReconcile {
		return &chatWorkFacts{state: "unknown"}
	}
	if !workers.IsTurnTerminal(turn.State) {
		return nil
	}
	facts := &chatWorkFacts{state: turn.State}
	if turn.FinishedAt != nil && !turn.StartedAt.IsZero() {
		seconds := max(0, turn.FinishedAt.Sub(turn.StartedAt).Seconds())
		facts.details = i18n.T(i18n.Effective(), "chat.background.duration", map[string]string{"seconds": strconv.FormatFloat(seconds, 'f', 1, 64)})
	}
	if turn.State == workers.TurnCompleted && turn.AnswerAvailable {
		result, err := a.Workers.ReadResult(w.Execution, turn.WorkspaceID, 0, 4096)
		if err != nil {
			return a.unreadableWorkerResult(w, facts, time.Now())
		}
		if result.Expired {
			facts.details = i18n.T(i18n.Effective(), "chat.background.expired")
		}
		if !result.Partial && !result.Expired {
			facts.answer = result.Text
		}
	}
	return facts
}

// Persist the attempt before delaying so that a restart cannot reset the limit.
func (a *App) unreadableWorkerResult(w *chatWork, facts *chatWorkFacts, now time.Time) *chatWorkFacts {
	if w.ResultAttempts < 3 {
		w.ResultAttempts++
		w.RetryAfter = now.Add(time.Second << w.ResultAttempts).UnixMilli()
		if updated, err := a.Store.UpdateIfPresent(store.BucketChatWatch, w.ID, w); err == nil && updated {
			return nil
		}
		if err := a.Store.Get(store.BucketChatWatch, w.ID, &chatWork{}); err != nil {
			return nil
		}
	}
	facts.details = i18n.T(i18n.Effective(), "chat.background.unreadable")
	return facts
}

func (w chatWork) headline(state string) string {
	locale := i18n.Effective()
	label := strings.TrimSpace(w.Label)
	if label == "" {
		if w.Kind == "worker" {
			label = i18n.T(locale, "chat.background.worker")
		} else {
			label = i18n.T(locale, "chat.background.command")
		}
	}
	if w.Execution != "" {
		id := strings.TrimPrefix(w.Execution, "turn_")
		label = i18n.T(locale, "chat.background.identifier", map[string]string{"name": label, "id": platformPreview(id, 8)})
	}
	fields := map[string]string{"name": label}
	switch state {
	case "succeeded", workers.TurnCompleted:
		return i18n.T(locale, "chat.background.completed", fields)
	case workers.TurnFailed:
		return i18n.T(locale, "chat.background.failed", fields)
	case workers.TurnInterrupted, workers.TurnCancelled, workers.TurnCancelledRevoked:
		return i18n.T(locale, "chat.background.stopped", fields)
	case workers.TurnBlockedApproval, workers.TurnBlockedUserInput:
		return i18n.T(locale, "chat.background.blocked", fields)
	default:
		return i18n.T(locale, "chat.background.unknown", fields)
	}
}

func (a *App) reportChatWork(ctx context.Context, w chatWork, facts chatWorkFacts) {
	if w.Text == "" {
		headline := w.headline(facts.state)
		detail := strings.TrimSpace(facts.details)
		roleCfg, _ := a.Config.Get().Role(w.RoleID)
		if (w.Kind == "command" && detail != "" || facts.answer != "") && roleCfg.EffectiveToolsEnabled() {
			summaryCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
			summary := a.Chat.SummarizeBackgroundForRole(summaryCtx, w.RoleID, headline+"\n"+detail+"\n"+facts.answer)
			cancel()
			if summary != "" {
				detail = platformPreview(summary, 2048)
			}
		}
		if ctx.Err() != nil {
			return
		}
		w.Text = headline
		if detail != "" {
			w.Text += "\n\n" + detail
		}
		// Freeze model output before publication, ONLY if the watch still exists
		// (a deleted role/conversation must never have its watch recreated).
		if updated, err := a.Store.UpdateIfPresent(store.BucketChatWatch, w.ID, w); err != nil || !updated {
			return
		}
	}
	if err := a.Chat.AppendResult(conversation.ResultMessage{Conversation: w.Conversation, Turn: w.Turn, ID: w.ID, Kind: w.Kind, Text: w.Text}); err == nil {
		_ = a.Store.RemoveChatWatch(w.ID)
	}
}
