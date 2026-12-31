package app

import (
	"context"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/workers"
)

type workerCreateInput struct {
	HarnessID       string                    `json:"harness_id" enum:"antigravity,codex,claude-code,deepseek-harness" description:"Target worker harness identifier (antigravity, codex, claude-code, or deepseek-harness). Check harnesses_get for supported access modes and current readiness."`
	WorkspaceRoot   string                    `json:"workspace_root" description:"Absolute path to the local project directory"`
	Alias           string                    `json:"alias,omitempty" description:"Optional stable worker alias unique within the project (e.g. \"codex-reviewer\")"`
	AccessMode      string                    `json:"access_mode,omitempty" enum:"read_only,workspace_write" description:"Worker access mode: \"read_only\" (default) or \"workspace_write\" (requires enabling workspace write for the target harness in Asterhand settings)"`
	ApprovalMode    string                    `json:"approval_mode,omitempty" enum:"auto,ask_human,strict_deny" description:"Approval policy for writable workers: \"auto\" (default: uses harness native auto-approve when supported, falls back to ask_human otherwise), \"ask_human\" (routes escalations to Asterhand human popup/Web), or \"strict_deny\""`
	MemoryMode      automation.OptionalString `json:"memory_mode,omitempty,omitzero" enum:"default,disabled" description:"Cross-session memory policy. default inherits the harness behavior. disabled suppresses native auto-memory on supported harnesses, is a no-op on DeepSeek Harness, and is unavailable on Antigravity."`
	RoleHint        string                    `json:"role_hint,omitempty" description:"Optional role instructions passed to the worker (e.g. reviewer persona)"`
	Model           string                    `json:"model,omitempty" description:"Optional default model name for this worker"`
	ReasoningEffort string                    `json:"reasoning_effort,omitempty" description:"Optional default reasoning effort / thinking level (e.g. off, low, medium, high, xhigh, max)"`
	ServiceTier     automation.OptionalString `json:"service_tier,omitempty,omitzero" enum:"inherit,standard,fast" description:"Optional worker default speed tier. Omit or use inherit to keep the harness default. Check harnesses_list capabilities.service_tiers and harnesses_models supported_service_tiers. Fast may increase usage."`
	ContextSource   workerContextSourceInput  `json:"context_source,omitempty,omitzero" description:"Optional point-in-time read-only context snapshot frozen at worker creation and delivered once with the first workers_send turn"`
}

type workerSendInput struct {
	WorkerID         string                    `json:"worker_id" description:"Target worker identifier returned by workers_create or workers_list"`
	WorkspaceID      string                    `json:"workspace_id,omitempty" description:"Optional expected workspace_id to guard against cross-project mismatch"`
	Prompt           string                    `json:"prompt" description:"Task instruction or review prompt for this turn"`
	Model            string                    `json:"model,omitempty" description:"Optional per-turn model override (defaults to worker model)"`
	ReasoningEffort  string                    `json:"reasoning_effort,omitempty" description:"Optional per-turn reasoning effort / thinking level override (e.g. off, low, medium, high, xhigh, max)"`
	ServiceTier      automation.OptionalString `json:"service_tier,omitempty,omitzero" enum:"inherit,standard,fast" description:"Optional per-turn speed tier override (this turn only). Omit or use inherit to keep the worker default. Fast may increase usage."`
	ArtifactPaths    []string                  `json:"artifact_paths,omitempty" description:"Optional list of project-relative or absolute file paths within the project to highlight"`
	GitRef           string                    `json:"git_ref,omitempty" description:"Optional git commit/branch reference for context"`
	DiffBase         string                    `json:"diff_base,omitempty" description:"Optional git diff base reference for review context"`
	OutputContract   string                    `json:"output_contract,omitempty" description:"Optional expected output structure or format constraint"`
	WallClockSeconds automation.OptionalInt    `json:"wall_clock_seconds,omitempty,omitzero" description:"Optional per-turn wall-clock timeout in seconds (30..3600, default 1800)"`
}

type workerCancelInput struct {
	TurnID      string `json:"turn_id" description:"Specific active turn_id to cancel"`
	WorkspaceID string `json:"workspace_id,omitempty" description:"Optional expected workspace_id to guard against cross-project mismatch"`
}

type workerCloseInput struct {
	WorkerID    string `json:"worker_id" description:"Idle worker_id to close and archive"`
	WorkspaceID string `json:"workspace_id,omitempty" description:"Optional expected workspace_id to guard against cross-project mismatch"`
}

type workerResolveInput struct {
	TurnID string `json:"turn_id" description:"Turn identifier currently in reconciliation_required state"`
	Reason string `json:"reason" description:"Audit reason for manually closing the unresolved turn"`
}

func (a *App) registerWorkerCreate(r *automation.Registry) {
	automation.Register(r, automation.Definition{
		Name:          "workers_create",
		Description:   "Create a persistent coding harness worker bound to a project directory and stable alias (e.g. codex-reviewer); optional model, reasoning_effort, service_tier, memory_mode (default or disabled), and context_source (none, caller_session, or worker)",
		Role:          "execute",
		Toolset:       automation.ToolsetCollab,
		Write:         true,
		ScopeFamily:   automation.ScopeWorkers,
		DataSchema:    automation.Schema[workers.Worker](),
		Reconciler:    a.reconcileWorkerOp,
		TextProjector: automation.RichMCPText,
	}, func(v workerCreateInput) string { return v.HarnessID },
		func(p automation.Principal, v workerCreateInput) error { return scopeWorkers(p, v.HarnessID) },
		func(ctx context.Context, call automation.Call, v workerCreateInput) (automation.Outcome, error) {
			if a.Workers == nil {
				return automation.Outcome{}, automation.Fail("unavailable", "Workers service is unavailable")
			}
			if call.Principal.CallerID != "" && call.Principal.CollabCallerEpoch == 0 {
				return automation.Outcome{}, automation.Fail("unauthorized", "Caller collaboration epoch is missing")
			}
			ctxSpec, err := resolveWorkerContextSource(call, v)
			if err != nil {
				return automation.Outcome{}, err
			}
			w, err := a.Workers.Create(ctx, workers.CreateInput{
				OperationID:       call.Identity.ID,
				OperationKey:      call.Identity.NativeID(),
				ActorID:           call.Principal.ID,
				CallerID:          call.Principal.CallerID,
				CollabCallerEpoch: call.Principal.CollabCallerEpoch,
				HarnessID:         v.HarnessID,
				WorkspaceRoot:     v.WorkspaceRoot,
				Alias:             v.Alias,
				AccessMode:        v.AccessMode,
				ApprovalMode:      v.ApprovalMode,
				MemoryMode:        v.MemoryMode.Value,
				MemoryModeSet:     v.MemoryMode.Set,
				RoleHint:          v.RoleHint,
				Model:             v.Model,
				ReasoningEffort:   v.ReasoningEffort,
				ServiceTier:       v.ServiceTier.Value,
				ServiceTierSet:    v.ServiceTier.Set,
				ContextSource:     ctxSpec,
			})
			if err != nil {
				return automation.Outcome{}, err
			}
			return automation.Outcome{
				Accepted: true,
				Data:     fitWorkerViewBudget(w),
				Summary:  buildWorkerCreateReceiptSummary(w, w.CreateContextSummary),
			}, nil
		})
}

func (a *App) registerWorkerSend(r *automation.Registry) {
	automation.Register(r, automation.Definition{
		Name:          "workers_send",
		Description:   "Dispatch a new turn to an existing worker (optional per-turn model, reasoning_effort, and service_tier overrides) and return turn_id immediately; follow up with workers_wait(turn_id). At most one active workspace_write turn is allowed per physical worktree (concurrent writes return worktree_busy); read_only turns may run concurrently",
		Role:          "execute",
		Toolset:       automation.ToolsetCollab,
		Write:         true,
		ScopeFamily:   automation.ScopeWorkers,
		DataSchema:    automation.Schema[workers.Turn](),
		Reconciler:    a.reconcileWorkerOp,
		TextProjector: automation.RichMCPText,
	}, func(v workerSendInput) string { return v.WorkerID },
		func(p automation.Principal, v workerSendInput) error { return scopeWorkers(p, v.WorkerID) },
		func(ctx context.Context, call automation.Call, v workerSendInput) (automation.Outcome, error) {
			if a.Workers == nil {
				return automation.Outcome{}, automation.Fail("unavailable", "Workers service is unavailable")
			}
			if call.Principal.CallerID != "" && call.Principal.CollabCallerEpoch == 0 {
				return automation.Outcome{}, automation.Fail("unauthorized", "Caller collaboration epoch is missing")
			}
			wallSec, err := optionalIntRange(v.WallClockSeconds, "wall_clock_seconds", 0, workers.MinWallClockSeconds, workers.MaxWallClockSeconds)
			if err != nil {
				return automation.Outcome{}, err
			}
			t, err := a.Workers.Send(ctx, workers.SendInput{
				OperationID:         call.Identity.ID,
				PanelThread:         panelThread(call),
				OperationKey:        call.Identity.NativeID(),
				ActorID:             call.Principal.ID,
				CallerID:            call.Principal.CallerID,
				CollabCallerEpoch:   call.Principal.CollabCallerEpoch,
				WorkerID:            v.WorkerID,
				ExpectedWorkspaceID: v.WorkspaceID,
				Prompt:              v.Prompt,
				Model:               v.Model,
				ReasoningEffort:     v.ReasoningEffort,
				ServiceTier:         v.ServiceTier.Value,
				ServiceTierSet:      v.ServiceTier.Set,
				ArtifactPaths:       v.ArtifactPaths,
				GitRef:              v.GitRef,
				DiffBase:            v.DiffBase,
				OutputContract:      v.OutputContract,
				WallClockSeconds:    wallSec,
			})
			if err != nil {
				return automation.Outcome{}, err
			}
			summary := map[string]any{"worker_id": t.WorkerID, "turn_id": t.ID, "workspace_id": t.WorkspaceID, "state": t.State}
			if t.ContextNotice != "" {
				summary["context_notice"] = t.ContextNotice
			}
			if t.ServiceTier != "" {
				summary["service_tier"] = t.ServiceTier
			}
			return automation.Outcome{
				Accepted:  true,
				OpenPanel: t.OpenPanel(),
				Data:      fitTurnViewBudget(t, workerViewMaxPayloadJSONBytes),
				Summary:   summary,
			}, nil
		})
}

func (a *App) registerWorkerCancel(r *automation.Registry) {
	automation.Register(r, automation.Definition{
		Name:          "workers_cancel",
		Description:   "Cancel a specific active worker turn by explicit turn_id",
		Role:          "execute",
		Toolset:       automation.ToolsetCollab,
		Write:         true,
		Control:       true,
		ScopeFamily:   automation.ScopeWorkers,
		DataSchema:    automation.Schema[workers.Turn](),
		TextProjector: automation.RichMCPText,
	}, func(v workerCancelInput) string { return v.TurnID },
		func(p automation.Principal, v workerCancelInput) error { return scopeWorkers(p, v.TurnID) },
		func(ctx context.Context, call automation.Call, v workerCancelInput) (automation.Outcome, error) {
			if a.Workers == nil {
				return automation.Outcome{}, automation.Fail("unavailable", "Workers service is unavailable")
			}
			t, err := a.Workers.Cancel(ctx, v.TurnID, v.WorkspaceID)
			if err != nil {
				return automation.Outcome{}, err
			}
			return automation.Outcome{
				Accepted: true,
				Data:     fitTurnViewBudget(t, workerViewMaxPayloadJSONBytes),
				Summary:  map[string]any{"worker_id": t.WorkerID, "turn_id": t.ID, "state": t.State},
			}, nil
		})
}

func (a *App) registerWorkerClose(r *automation.Registry) {
	automation.Register(r, automation.Definition{
		Name:          "workers_close",
		Description:   "Close and archive an idle worker and release its resident process",
		Role:          "execute",
		Toolset:       automation.ToolsetCollab,
		Write:         true,
		Batch:         true,
		ScopeFamily:   automation.ScopeWorkers,
		DataSchema:    automation.Schema[workers.Worker](),
		TextProjector: automation.RichMCPText,
	}, func(v workerCloseInput) string { return v.WorkerID },
		func(p automation.Principal, v workerCloseInput) error { return scopeWorkers(p, v.WorkerID) },
		func(ctx context.Context, call automation.Call, v workerCloseInput) (automation.Outcome, error) {
			if a.Workers == nil {
				return automation.Outcome{}, automation.Fail("unavailable", "Workers service is unavailable")
			}
			w, err := a.Workers.CloseWorker(ctx, v.WorkerID, v.WorkspaceID)
			if err != nil {
				return automation.Outcome{}, err
			}
			a.notifyWorkers()
			return automation.Outcome{
				Accepted: true,
				Data:     fitWorkerViewBudget(w),
				Summary:  map[string]any{"worker_id": w.ID, "state": w.State},
			}, nil
		})
}

func (a *App) registerWorkerResolve(r *automation.Registry) {
	automation.Register(r, automation.Definition{
		Name:          "workers_resolve",
		Description:   "Explicitly resolve a reconciliation_required turn with an audit reason without faking success",
		Role:          "execute",
		Toolset:       automation.ToolsetCollab,
		Write:         true,
		Control:       true,
		ScopeFamily:   automation.ScopeWorkers,
		DataSchema:    automation.Schema[workers.Turn](),
		TextProjector: automation.RichMCPText,
	}, func(v workerResolveInput) string { return v.TurnID },
		func(p automation.Principal, v workerResolveInput) error { return scopeWorkers(p, v.TurnID) },
		func(ctx context.Context, call automation.Call, v workerResolveInput) (automation.Outcome, error) {
			if a.Workers == nil {
				return automation.Outcome{}, automation.Fail("unavailable", "Workers service is unavailable")
			}
			t, err := a.Workers.ResolveTurn(v.TurnID, call.Principal.ID, v.Reason)
			if err != nil {
				return automation.Outcome{}, err
			}
			return automation.Outcome{
				Accepted: true,
				Data:     fitTurnViewBudget(t, workerViewMaxPayloadJSONBytes),
				Summary:  map[string]any{"worker_id": t.WorkerID, "turn_id": t.ID, "state": t.State},
			}, nil
		})
}
