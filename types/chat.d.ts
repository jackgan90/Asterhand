// Quick-input persistent chat domain types and ChatState slices.

import type {WebView2Bridge} from "./ipc.d.ts";

export interface TargetAddress {
  node_id: string;
  role_id: string;
}

export interface ChatToolApproval {
  id?: string;
  approval_id?: string;
  status?: string;
  reason?: string;
  command?: string;
  scope?: string;
  allow_always?: boolean;
  [key: string]: any;
}

export interface ChatActivity {
  id: string;
  turn_id?: string;
  tool_name?: string;
  name?: string;
  state: string;
  summary?: string;
  progress?: string;
  error?: string;
  approval?: ChatToolApproval | null;
  started_at?: string;
  updated_at?: string;
  [key: string]: any;
}

export interface ChatContentBlock {
  type: "text" | "tool" | "image" | "file" | string;
  id?: string;
  text?: string;
  truncated?: boolean;
  fragmentStart?: number;
  fragmentNext?: number;
  tool?: ChatActivity;
  image?: any;
  file?: any;
  [key: string]: any;
}

export interface ChatMessage {
  id: string;
  role: "user" | "assistant" | "system" | string;
  turn_id?: string;
  operation_id?: string;
  created_at?: string;
  transient?: boolean | "tool";
  truncated?: boolean;
  fragmentStart?: number;
  fragmentNext?: number;
  blocks: ChatContentBlock[];
  [key: string]: any;
}

export interface ChatTurn {
  id?: string;
  conversation_id: string;
  operation_id: string;
  delivery?: "queued" | "pending" | "accepted" | "rejected" | "unknown" | string;
  run?: "pending" | "running" | "completed" | "cancelled" | "failed" | "interrupted" | "unknown" | string;
  persistence?: "saved" | "unknown" | string;
  assistant_message_id?: string;
  author_node_id?: string;
  updated_at?: string;
  [key: string]: any;
}

export interface ConversationMeta {
  id: string;
  title?: string;
  title_pending?: boolean;
  state?: string;
  unread?: boolean;
  active?: boolean;
  activity_seq?: number;
  role_archived?: boolean;
  access_closed?: boolean;
  shared?: boolean;
  source_node_id?: string;
  [key: string]: any;
}

export interface ChatHistoryPage {
  messages?: ChatMessage[];
  cursor?: string;
  next_offset?: number;
  has_more?: boolean;
  reset?: boolean;
}

export interface ChatWindowSnapshot {
  messages: ChatMessage[];
  cursor: string;
  next: number;
  hasMore: boolean;
}

export interface ChatAttachment {
  id: string;
  name?: string;
  kind?: "image" | "file" | string;
  mime?: string;
  size?: number;
  [key: string]: any;
}

export interface ChatDraftSnapshot {
  text: string;
  revision: number;
}

export interface ChatPendingOperation {
  operation_id: string;
  conversation_id: string;
}

export type ChatLastStatus =
  | {kind: "key"; key: string; args?: Record<string, unknown>}
  | {kind: "error"; err: any; fallbackKey: string}
  | {kind: "turn"; suffixKey: string};

export interface SelectConversationOptions {
  userAction?: boolean;
  approvalID?: string;
}

export interface ConversationSelectionSlice {
  selected: string;
  epoch: number;
  destinationEpoch: number;
  explicitTarget: boolean;
  quick: boolean;
  focusApproval: string;
  bumpEpoch(): number;
  bumpDestination(): number;
  matchesEpoch(version: number): boolean;
  matchesTopic(id: string, version: number): boolean;
  matchesDestination(version: number): boolean;
  clearFocusApproval(): void;
  resetForNewDraft(): number;
  selectConversation(id: string, options?: SelectConversationOptions): number;
}

export interface SubmissionStateSlice {
  sending: boolean;
  sendingOperation: string;
  stoppingOperation: string;
  createOperation: string;
  creatingRequest: Promise<string> | null;
  nodeBusy: boolean;
  canSend: boolean;
  executionMode: string;
  activityOffset: number;
  activityOp: string;
  beginSend(operationID: string): void;
  finishSend(): void;
  ensureCreateOperation(factory?: () => string): string;
  clearCreateOperation(): void;
  syncActivityOp(op: string): void;
  advanceActivityOffset(next: number | undefined): void;
  resetForNewDraft(): void;
  resetForConversationSwitch(): void;
  resetForDestinationSwitch(): void;
  resetForDispose(): void;
}

export interface HistoryStateSlice {
  loaded: boolean;
  loadingVersion: number;
  readingOlder: boolean;
  refreshNeeded: boolean;
  jumpLatest: boolean;
  restoring: boolean;
  changedDuringRead: number;
  pendingPreview: string;
  preview: boolean;
  beginRead(version: number): void;
  finishRead(version: number): void;
  isReading(version: number): boolean;
  isIdle(): boolean;
  markChangedDuringRead(version: number): void;
  consumeChangedDuringRead(version: number): boolean;
  clearPendingPreview(): void;
  markRestored(): void;
  resetTopicView(): void;
  resetForNewDraft(): void;
  resetForConversationSwitch(options?: {sending?: boolean}): void;
  resetForAccessDenied(): void;
  resetForDispose(): void;
}

export interface DraftStateSlice {
  inNewDraft: boolean;
  expanded: boolean;
  visible: boolean;
  ready: boolean;
  started: boolean;
  turn: ChatTurn | null;
  pending: ChatPendingOperation | null;
  lastStatus: ChatLastStatus;
  setStatusKey(key: string, args?: Record<string, unknown>): void;
  setStatusError(err: any, fallbackKey?: string): void;
  setStatusTurn(suffixKey?: string): void;
  markReady(): void;
  resetForNewDraft(): void;
  resetForConversationSwitch(): void;
  resetForDestinationSwitch(): void;
  resetForAccessDenied(): void;
  hideForReuse(): void;
  showFromReuse(): void;
  resetForDispose(): void;
}

export interface MediaStateSlice {
  operation: string;
  trackOperation(operationID: string): void;
  consumeOperation(operationID: string): boolean;
  reset(): void;
}

export interface ConnectionStateSlice {
  offline: boolean;
  denied: boolean;
  connecting: Promise<void> | null;
  markConnected(): boolean;
  markDenied(): void;
  clearDenied(): void;
  clearConnecting(): void;
  resetTopicView(): void;
  resetForDestinationSwitch(): void;
  resetForDispose(): void;
}

export interface ChatState {
  readonly selection: ConversationSelectionSlice;
  readonly submission: SubmissionStateSlice;
  readonly history: HistoryStateSlice;
  readonly draft: DraftStateSlice;
  readonly media: MediaStateSlice;
  readonly connection: ConnectionStateSlice;
  resetForNewDraft(): number;
  resetForConversationSwitch(id: string, options?: SelectConversationOptions): number;
  resetForDestinationSwitch(): number;
  resetForAccessDenied(): void;
  resetTopicView(): void;
  hideForReuse(): void;
  showFromReuse(): void;
  dispose(): void;
}

export interface ChatEditorAdapter {
  dispose(): void;
  post(kind: string, extra?: Record<string, any>): void;
  liveState(): ChatDraftSnapshot | null;
  replaceLive(text: string): void;
  onNavigate(key: (event: KeyboardEvent) => boolean, changed: (value: string | null, prior?: string) => void): void;
  restoreDraft(text: string): void;
  onSubmit(callback: (...args: any[]) => void): void;
  snapshot(options?: {imageEdit?: boolean}): ChatDraftSnapshot | null;
  stageSubmission(operation: string, snapshot: ChatDraftSnapshot): boolean;
  restoreSubmission(operation: string): boolean;
  clearIfRevision(expected: number): boolean;
  setExpanded(value: boolean): void;
  prepareReveal?(id: string): void;
  commandSubmit?(): boolean;
}

export interface ChatPanelHandle {
  relocalize(): void;
  dispose(): void;
  liveTarget?(): Record<string, any>;
  submitLive?(id: string, conversation: string): Promise<string>;
}

export type ChatBridge = WebView2Bridge;
