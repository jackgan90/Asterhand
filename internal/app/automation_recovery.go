package app

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/jackgan90/Asterhand/internal/operations"
	"github.com/jackgan90/Asterhand/internal/store"
	"github.com/jackgan90/Asterhand/internal/workers"
)

// Positive domain evidence repairs an interrupted journal publication. Absence
// of a receipt is never interpreted as permission to execute again.
func (a *App) reconcileAutomationOperation(receipt operations.Receipt) (operations.Receipt, error) {
	return a.reconcileAutomationOperationContext(context.Background(), receipt)
}

func (a *App) reconcileAutomationOperationContext(ctx context.Context, receipt operations.Receipt) (operations.Receipt, error) {
	if receipt.Terminal() || a == nil || a.Automation == nil || a.Automation.Registry == nil {
		return receipt, nil
	}
	return a.Automation.Registry.ReconcileReceipt(ctx, receipt)
}

func (a *App) finishReconciledReceipt(receipt operations.Receipt, summary any, completedState *operations.State) (operations.Receipt, error) {
	if summary == nil {
		return receipt, nil
	}
	receipt.State, receipt.Accepted, receipt.Result = "completed", true, compactResult(summary)
	if err := a.Store.Finish(receipt, time.Now()); err != nil {
		if errors.Is(err, operations.ErrConflict) {
			latest, lErr := a.Store.Lookup(receipt.Actor, receipt.Node, receipt.ID)
			if lErr == nil && latest.Terminal() && completedState != nil {
				completedState.Complete = true
				completedState.Updated = time.Now().UnixMilli()
				_ = a.Store.SaveAutomationState(*completedState)
			}
			return latest, lErr
		}
		return receipt, err
	}
	if completedState != nil {
		completedState.Complete = true
		completedState.Updated = time.Now().UnixMilli()
		_ = a.Store.SaveAutomationState(*completedState)
	}
	return receipt, nil
}

func (a *App) reconcileNodeChatSend(ctx context.Context, receipt operations.Receipt) (operations.Receipt, error) {
	ref := a.recoverNodeChatContext(ctx, receipt)
	if ref == nil {
		return receipt, nil
	}
	return a.finishReconciledReceipt(receipt, ref, nil)
}

func (a *App) reconcileRoleCreate(_ context.Context, receipt operations.Receipt) (operations.Receipt, error) {
	ref := a.recoverRoleCreate(receipt)
	if ref == nil {
		return receipt, nil
	}
	return a.finishReconciledReceipt(receipt, ref, nil)
}

func (a *App) reconcileDraftCommit(_ context.Context, receipt operations.Receipt) (operations.Receipt, error) {
	return a.reconcileEditorCommit(receipt)
}

func (a *App) reconcileSettingsPatch(_ context.Context, receipt operations.Receipt) (operations.Receipt, error) {
	if err := a.Input.ConfirmCaptureOperation(receipt.Identity); err != nil {
		return receipt, err
	}
	return a.Store.Lookup(receipt.Actor, receipt.Node, receipt.ID)
}

func (a *App) reconcileWorkspaceOp(_ context.Context, receipt operations.Receipt) (operations.Receipt, error) {
	files, _, err := a.workspaceByID(receipt.Target)
	if err != nil {
		return receipt, nil
	}
	op, err := files.Operation(receipt.NativeID())
	if receipt.Name == "workspace_operations_resolve" {
		op, err = files.Resolution(receipt.NativeID())
	}
	if err != nil || op.State == "started" || op.State == "unknown" {
		return receipt, nil
	}
	return a.finishReconciledReceipt(receipt, map[string]string{"activity_id": op.ID, "state": op.State}, nil)
}

func (a *App) reconcileConversationOp(_ context.Context, receipt operations.Receipt) (operations.Receipt, error) {
	conv, turn, err := a.Chat.OperationStatus(receipt.NativeID())
	if errors.Is(err, store.ErrNotFound) {
		return receipt, nil
	}
	if err != nil {
		return receipt, err
	}
	var summary any
	if receipt.Name == "conversations_create" && conv != nil {
		summary = map[string]any{"turn_operation_id": receipt.NativeID(), "conversation_id": conv.ID, "state": conv.State}
	} else if receipt.Name == "conversations_send" && turn != nil {
		summary = map[string]any{"conversation_id": turn.Conversation, "turn_operation_id": receipt.NativeID(), "delivery": turn.Delivery, "turn_id": turn.ID}
	}
	return a.finishReconciledReceipt(receipt, summary, nil)
}

func (a *App) reconcileWorkerOp(_ context.Context, receipt operations.Receipt) (operations.Receipt, error) {
	if a.Workers == nil {
		return receipt, nil
	}
	s, found, err := a.Workers.OperationLookup(receipt.Name, receipt.NativeID())
	if err != nil {
		return receipt, err
	}
	if !found && strings.Contains(receipt.ID, "_") {
		s, found, err = a.Workers.LegacyOperationLookup(receipt.Name, receipt.ID, receipt.Actor, receipt.Target)
		if err != nil {
			return receipt, err
		}
	}
	if !found {
		return receipt, nil
	}
	return a.finishReconciledReceipt(receipt, s, nil)
}

func (a *App) reconcileAutomationStateOp(_ context.Context, receipt operations.Receipt) (operations.Receipt, error) {
	state, err := a.Store.AutomationState(receipt.Identity)
	if errors.Is(err, store.ErrNotFound) {
		return receipt, nil
	}
	if err != nil {
		return receipt, err
	}
	if receipt.Name == "diagnostics_run" {
		return a.finishReconciledReceipt(receipt, map[string]string{"operation_id": receipt.ID, "state": "running"}, nil)
	}
	return a.finishReconciledReceipt(receipt, map[string]string{"batch_id": state.ID}, nil)
}

func (a *App) reconcileDesktopShortcut(_ context.Context, receipt operations.Receipt) (operations.Receipt, error) {
	state, err := a.Store.AutomationState(receipt.Identity)
	if errors.Is(err, store.ErrNotFound) {
		return receipt, nil
	}
	if err != nil {
		return receipt, err
	}
	var desired struct {
		Enabled bool `json:"enabled"`
	}
	if err = json.Unmarshal(state.Data, &desired); err != nil {
		return receipt, nil
	}
	st := a.shortcutStatus()
	if !st.Supported || !st.Available || st.Conflict || st.Enabled != desired.Enabled {
		return receipt, nil
	}
	return a.finishReconciledReceipt(receipt, map[string]bool{"enabled": st.Enabled, "conflict": false}, nil)
}

func (a *App) reconcileAutoStart(_ context.Context, receipt operations.Receipt) (operations.Receipt, error) {
	state, err := a.Store.AutomationState(receipt.Identity)
	if errors.Is(err, store.ErrNotFound) {
		return receipt, nil
	}
	if err != nil {
		return receipt, err
	}
	var desired struct {
		Enabled bool   `json:"enabled"`
		Phase   string `json:"phase"`
		Code    string `json:"code"`
	}
	if err = json.Unmarshal(state.Data, &desired); err != nil {
		return receipt, nil
	}
	if desired.Phase == "rejected" {
		code := desired.Code
		if code == "" {
			code = "rejected"
		}
		receipt.State, receipt.Accepted, receipt.Code = "rejected", false, code
		if fErr := a.Store.Finish(receipt, time.Now()); fErr != nil {
			if errors.Is(fErr, operations.ErrConflict) {
				return a.Store.Lookup(receipt.Actor, receipt.Node, receipt.ID)
			}
			return receipt, fErr
		}
		return receipt, nil
	}
	if receipt.State == "prepared" && desired.Phase != "applied" && desired.Phase != "partial" && state.Instance == a.Automation.Registry.Instance {
		return receipt, nil
	}
	st := a.autoStartStatus()
	if !st.Supported || !st.Available || st.Conflict || st.DisabledByOS || st.Enabled != desired.Enabled {
		return receipt, nil
	}
	return a.finishReconciledReceipt(receipt, map[string]bool{"enabled": st.Enabled, "conflict": false, "disabled_by_os": false}, &state)
}

func (a *App) workerServiceHooks() workers.ServiceHooks {
	return workers.ServiceHooks{
		ActiveTurnsChanged:       func() { a.notifyRefresh("harnesses") },
		BeforePruneTerminalTurns: a.reconcileReceiptsBeforeTurnPrune,
		ReadOnlyCommandRunner:    appReadOnlyCommandRunner{},
	}
}

// reconcileReceiptsBeforeTurnPrune reconciles pending non-terminal workers_send
// receipts using the expiring turn summaries before 30-day summary pruning runs.
// Any turn whose matching receipt cannot yet be persisted as terminal is
// returned in keepTurnIDs so its summary stays available for future recovery.
func (a *App) reconcileReceiptsBeforeTurnPrune(svc *workers.Service, expired []workers.Turn, now time.Time) ([]string, error) {
	if a == nil || a.Store == nil || svc == nil || len(expired) == 0 {
		return nil, nil
	}
	pending, err := a.Store.Pending()
	if err != nil {
		return nil, err
	}
	if len(pending) == 0 {
		return nil, nil
	}
	expiredIDs := make(map[string]bool, len(expired))
	for _, t := range expired {
		expiredIDs[t.ID] = true
	}
	keepSet := map[string]bool{}
	for _, r := range pending {
		if r.Terminal() || r.Name != "workers_send" {
			continue
		}
		summary, found, err := svc.OperationLookup(r.Name, r.NativeID())
		if err != nil {
			return nil, err
		}
		if !found && strings.Contains(r.ID, "_") {
			summary, found, err = svc.LegacyOperationLookup(r.Name, r.ID, r.Actor, r.Target)
			if err != nil {
				return nil, err
			}
		}
		if !found {
			continue
		}
		m, _ := summary.(map[string]any)
		turnID, _ := m["turn_id"].(string)
		reconciled := r
		reconciled.State, reconciled.Accepted, reconciled.Result = "completed", true, compactResult(summary)
		if fErr := a.Store.Finish(reconciled, now); fErr != nil {
			if errors.Is(fErr, operations.ErrConflict) {
				if latest, lErr := a.Store.Lookup(r.Actor, r.Node, r.ID); lErr == nil && latest.Terminal() {
					continue
				}
			}
			if turnID != "" && expiredIDs[turnID] {
				keepSet[turnID] = true
			}
		}
	}
	if len(keepSet) == 0 {
		return nil, nil
	}
	keep := make([]string, 0, len(keepSet))
	for id := range keepSet {
		keep = append(keep, id)
	}
	return keep, nil
}
