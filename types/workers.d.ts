// Coding collaborators (Workers) domain types for Web panel & desktop action surface.

import type {SessionProvider} from "./settings.d.ts";

export type WorkerState = "idle" | "running" | "reconciliation_required" | "closed" | string;
export type WorkerAccessMode = "read_only" | "workspace_write" | string;
export type WorkerApprovalMode = "auto" | "ask_human" | "strict_deny" | string;
export type WorkerMemoryMode = "default" | "disabled" | string;
export type WorkerServiceTier = "standard" | "fast" | string;

export interface WorkerContextSnapshot {
  status?: "pending" | "dispatched" | "delivered" | "delivery_uncertain" | "expired" | string;
  source?: string;
  source_kind?: string;
  window_count?: number;
  bytes?: number;
  truncated?: boolean;
  warnings?: string[];
  [key: string]: any;
}

export interface WorkerVCSSnapshot {
  vcs: string;
  branch?: string;
  head_commit?: string;
  dirty_baseline?: boolean;
  external_changes_possible?: boolean;
  staged_count?: number;
  unstaged_count?: number;
  untracked_count?: number;
  changed_count?: number;
  changed_count_lower_bound?: boolean;
  changed_files?: string[];
}

export interface WorkerInfo {
  worker_id: string;
  workspace_id?: string;
  workspace_root: string;
  worktree_key?: string;
  alias?: string;
  harness_id: string;
  access_mode: WorkerAccessMode;
  approval_mode?: WorkerApprovalMode;
  effective_approval_mode?: WorkerApprovalMode;
  memory_mode?: WorkerMemoryMode;
  session_auto_approve?: boolean;
  protection_level?: string;
  role_hint?: string;
  model?: string;
  reasoning_effort?: string;
  service_tier?: WorkerServiceTier;
  state: WorkerState;
  session_epoch?: number;
  native_session_id?: string;
  native_defaults_captured?: boolean;
  native_default_model?: string;
  native_default_reasoning_effort?: string;
  active_turn_id?: string;
  last_turn_seq?: number;
  operation_id?: string;
  actor_id?: string;
  created_at?: string;
  updated_at?: string;
  closed_at?: string | null;
  warnings?: string[];
  context_snapshot?: WorkerContextSnapshot | null;
  details_omitted?: string[];
}

export interface WorkerSummary {
  turn_count?: number;
  state_counts?: Record<string, number>;
  attention_count?: number;
  first_started_at?: string | null;
  last_finished_at?: string | null;
  turns_seconds?: number;
  wall_seconds?: number;
  partial?: boolean;
}

export interface WorkerTurnListItem {
  turn_id: string;
  service_tier?: WorkerServiceTier;
  worker_id?: string;
  turn_seq?: number;
  turn_seq_derived?: boolean;
  state?: string;
  prompt_preview?: string;
  prompt_bytes?: number;
  started_at?: string;
  finished_at?: string | null;
  elapsed_seconds?: number;
  answer_available?: boolean;
  result_bytes?: number;
  error_code?: string;
  error_code_truncated?: boolean;
  changed_files?: number;
  changed_files_lower_bound?: boolean;
}

export interface WorkerTurn extends WorkerTurnListItem {
  workspace_id?: string;
  harness_id?: string;
  session_epoch?: number;
  operation_id?: string;
  actor_id?: string;
  caller_id?: string;
  client_correlation_id?: string;
  native_session_id?: string;
  native_turn_id?: string;
  access_mode?: WorkerAccessMode;
  model?: string;
  reasoning_effort?: string;
  revocation_requested?: boolean;
  revocation_reason?: string;
  answer_source?: string;
  partial_output?: string;
  result_truncated?: boolean;
  progress?: string;
  error_message?: string;
  git_ref?: string;
  diff_base?: string;
  baseline_vcs?: WorkerVCSSnapshot | null;
  after_vcs?: WorkerVCSSnapshot | null;
  updated_at?: string;
  idle_seconds?: number;
  stream_events?: number;
  stream_bytes?: number;
  latest_commentary_seq?: number;
  pending_interaction?: WorkerInteraction | null;
  write_lock_retained?: boolean;
  write_lock_root?: string;
  write_lock_key?: string;
  write_lock_reason?: string;
  has_secret_input?: boolean;
  context_notice?: string;
}

export interface WorkerLogEntry {
  seq: number;
  timestamp?: string;
  kind?: string;
  item_id?: string;
  phase?: string;
  summary?: string;
  tool_status?: string;
  exit_code?: number;
  truncated?: boolean;
}

export interface WorkerActionItem {
  key: string;
  itemID: string;
  firstSeq: number;
  lastSeq: number;
  kind: string;
  kindSeq: number;
  kindPrimary: boolean;
  phase: string;
  phaseSeq: number;
  rawStatus: string;
  statusSeq: number;
  exitCode: number | null;
  exitCodeSeq: number;
  startedAt: string;
  startedAtSeq: number;
  updatedAt: string;
  updatedAtSeq: number;
  baseSummary: string;
  baseSummarySeq: number;
  baseSummaryPrimary: boolean;
  startSummary: string;
  startSummarySeq: number;
  resultSummary: string;
  resultSeq: number;
  failureSummary: string;
  failureSeq: number;
  failureExplicit: boolean;
  interactionBase: string;
  interactionBaseSeq: number;
  interactionProgress: string;
  interactionProgressSeq: number;
  interactionResult: string;
  interactionResultSeq: number;
  truncated: boolean;
  summary: string;
  rev: number;
  seenSeqs: Set<number>;
}

export interface WorkerActionPresentation {
  effectiveStatus: string;
  statusLabel: string;
  tone: string;
  exitCode: number | null;
  timeText: string;
  displaySummary: string;
}

export interface WorkerActionGroupSummary {
  count: number;
  active: number;
  failed: number;
  tone: string;
  key: string;
  activityKey: string;
  args: Record<string, string>;
}

export interface WorkerResultPageResponse {
  text?: string;
  complete?: boolean;
  expired?: boolean;
  next_cursor?: string;
  partial?: boolean;
  partial_output?: string;
  result_truncated?: boolean;
  total_bytes?: number;
}

export interface WorkerTextPageState {
  text: string;
  complete: boolean;
  reachedEnd: boolean;
  nextCursor: string;
  expired: boolean;
  isFallbackPreview: boolean;
  partial: boolean;
  partialOutput: string;
  resultTruncated: boolean;
  loading: boolean;
}

export interface WorkerOption {
  label?: string;
  value?: string;
  description?: string;
  [key: string]: any;
}

export interface WorkerQuestion {
  id?: string;
  question?: string;
  header?: string;
  is_secret?: boolean;
  required?: boolean;
  multiple?: boolean;
  options?: WorkerOption[];
  [key: string]: any;
}

export interface WorkerInteraction {
  request_id: string;
  worker_id?: string;
  worker_alias?: string;
  harness_id?: string;
  kind: "approval" | "question" | string;
  summary?: string;
  command?: string;
  workdir?: string;
  paths?: string[];
  read_paths?: string[];
  write_paths?: string[];
  network_requested?: boolean;
  network_target?: string;
  scope_incomplete?: boolean;
  reason?: string;
  tool_name?: string;
  workspace_root?: string;
  risk_level?: string;
  hard_redline?: boolean;
  outside_workspace?: boolean;
  allow_session_ok?: boolean;
  explicit_required?: boolean;
  escalation_note?: string;
  expires_at?: string;
  questions?: WorkerQuestion[];
  [key: string]: any;
}

export interface WorkerInteractionDecision {
  request_id: string;
  decision?: string;
  text?: string;
  answers?: Record<string, string[]>;
  [key: string]: any;
}

export interface WorkerTimelineQueryToken {
  epoch: number;
  filter: string;
  headSeq: number;
}

export interface WorkerTimelineController {
  readonly workerID: string;
  readonly root: HTMLElement;
  queryToken(): WorkerTimelineQueryToken;
  applyFirstPage(response: any, token: WorkerTimelineQueryToken): Promise<void>;
  render(force?: boolean): void;
  hasActive(): boolean;
  turnCount(): number;
  invalidateLocale(): void;
  dispose(): void;
}

export interface WorkersPanelOptions {
  api: (path: string, options?: RequestInit) => Promise<any>;
  post: (path: string, data?: any) => Promise<any>;
  listen: (target: EventTarget, event: string, handler: EventListenerOrEventListenerObject, options?: boolean | AddEventListenerOptions) => void;
  session: SessionProvider;
  notice?: (message: string) => void;
  confirm?: (message: string) => Promise<boolean>;
  desktop?: {
    list(includeClosed: boolean, active: () => boolean): Promise<WorkerInfo[]>;
    interactions(active: () => boolean): Promise<WorkerInteraction[]>;
    setCount(count: number): void;
  };
  copy?: (text: string) => Promise<void> | void;
  now?: () => number;
}

export interface WorkersPanelHandle {
  closeState(): import("./window-state.d.ts").CloseState;
  setVisible(visible: boolean): void;
  deactivate(): void;
  open(): Promise<void>;
  stop(): void;
  refreshIfOpen(): Promise<void>;
  relocalize(): void;
}

export interface PanelHostInfo {
  id: string;
  name: string;
  review_available: boolean;
  preview_incremental?: boolean;
}

export interface PanelWorkerView {
  worker_id: string;
  workspace_root: string;
  alias?: string;
  harness_id: string;
  access_mode: WorkerAccessMode;
  approval_mode?: WorkerApprovalMode;
  effective_approval_mode?: WorkerApprovalMode;
  session_auto_approve?: boolean;
  role_hint?: string;
  model?: string;
  reasoning_effort?: string;
  service_tier?: WorkerServiceTier;
  state: WorkerState;
  last_turn_seq?: number;
  active_turn_id?: string;
  supports_steer?: boolean;
  context_snapshot?: WorkerContextSnapshot | null;
  details_omitted?: string[];
}

export interface PanelWorkerEntry {
  worker: PanelWorkerView;
  summary?: WorkerSummary;
  latest: WorkerTurnListItem;
  unread?: boolean;
}

export interface PanelCommentary {
  seq: number;
  item_id?: string;
  text: string;
  truncated?: boolean;
}

export interface PanelActivity {
  preview?: string;
  preview_id?: string;
  preview_delta?: boolean;
  preview_cursor?: string;
  preview_has_more?: boolean;
  preview_truncated?: boolean;
  preview_revision?: number;
  commentaries?: PanelCommentary[];
}

export interface PanelTurnView {
  turn_id: string;
  worker_id: string;
  harness_id?: string;
  turn_seq?: number;
  state: string;
  model?: string;
  reasoning_effort?: string;
  service_tier?: WorkerServiceTier;
  elapsed_seconds?: number;
  started_at?: string;
  finished_at?: string | null;
  latest_commentary_seq?: number;
  error_code?: string;
  error_message?: string;
  progress?: string;
  baseline_vcs?: WorkerVCSSnapshot | null;
  after_vcs?: WorkerVCSSnapshot | null;
  answer_item_ids?: string[];
}

export interface PanelInteractionView extends WorkerInteraction {
  turn_id?: string;
  can_review?: boolean;
  details_truncated?: boolean;
  claimed_by_caller?: boolean;
  visible_to_human?: boolean;
  escalate_at?: string;
}

export interface PanelDetailView {
  turn: PanelTurnView;
  activity: PanelActivity;
  interactions?: PanelInteractionView[];
  has_secret_input?: boolean;
  interactions_truncated?: boolean;
}

export interface PanelTransport {
  connect(): Promise<void>;
  dispose(): void;
  collapseInline?(): void;
  read(args: Record<string, any>): Promise<any>;
  write(args: Record<string, any>): Promise<any>;
  review(args: {turn_id: string; request_id: string}): Promise<{status?: string; unavailable?: boolean}>;
}
