import type {WorkerInfo, WorkerInteraction, WorkerResultPageResponse, WorkerTurnListItem} from "./workers.d.ts";
import type {NavigationTarget} from "./navigation.d.ts";
import type {Appearance, WindowAction, WindowState, Layout} from "./window-state.d.ts";

export type ManagementDomain = "nodes" | "commands" | "workers" | "settings" | "roles" | "harnesses" | "transfers";
export type ManagementOperation = keyof typeof import("../web/platform/admin-transport.mjs").operations;
export type RequestBody = Record<string, unknown>;

export type PickMode = "file" | "multiple" | "folder";
export interface FileItem {
  ref_id: string;
  name: string;
  size: number;
  directory: boolean;
}
export interface PickResult {
  cancelled?: boolean;
  items?: FileItem[];
}
export interface PickScriptResult {
  cancelled?: boolean;
  path?: string;
}
export interface Failure {
  error?: string;
  error_key?: string;
  error_args?: Record<string, unknown>;
  code?: string;
  status?: number;
}
export type HostResponse = {type: "response"; id: string; op?: ManagementOperation} & (
  | {failed: true; payload: Failure}
  | {failed?: false; payload: unknown}
);
export type DropResult = {drop_ref_id: string; items: FileItem[]} | Failure;

export interface EditorRequest {
  node_id: string;
  request: {
    id: string;
    action: "list" | "get" | "update" | "commit";
    editor?: string;
    expected_revision?: string;
    operation_id?: string;
    content?: unknown;
  };
}
export interface EditorReply {
  id: string;
  data?: unknown;
  error?: string;
}

export type DragEvent =
  | {type: "native_drag_enter" | "native_drag_over" | "native_drag_leave"}
  | {type: "native_drop_staged"; payload: DropResult};

export type HostEvent =
  | {type: "initialize"; payload: WindowState}
  | {type: "appearance"; payload: Appearance}
  | {type: "activate"; payload: NavigationTarget}
  | {type: "changed"; payload: {domain: ManagementDomain}}
  | {type: "editor_request"; id: string; payload: EditorRequest}
  | {type: "close_request" | "shutdown"}
  | {type: "window_state"; payload: {maximized: boolean}}
  | {type: "visibility"; payload: {visible: boolean}}
  | DragEvent;

// Logical page messages only. Protocol framing, direction, session and epoch
// belong to the native host, and the page cannot supply them.
export type PageMessage =
  | {type: "ready"; id: string}
  | {type: "request"; id: string; op: ManagementOperation; payload: RequestBody}
  | {type: "editor_reply"; id: string; payload: EditorReply}
  | {type: "window_action"; payload: {action: WindowAction} | {action:"layout";layout:Layout}}
  | {type: "window_action"; id: string; payload: {action:"open_chat"}}
  | {type: "close_decision"; payload: {allow: boolean}};

export interface CommandSummary {
  id: string;
  revision: string;
  name: string;
  aliases: string[] | null;
  description: string;
  allow_concurrent: boolean;
  notify_on_completion: boolean;
  timeout_seconds?: number;
}

export interface CommandRunState {
  active_count?: number;
  failed_count?: number;
  interrupted_count?: number;
  active_run_ids?: string[];
  run_id?: string;
  phase?: string;
  result?: string;
  reason?: string;
}

export interface CommandReceipt {
  command_id: string;
  revision?: string;
  deleted?: boolean;
  receipt: Record<string, unknown>;
}

export interface CursorPage<Item> {
  items: Item[];
  has_more: boolean;
  next_cursor: string;
}

type Cursor = {cursor?: string; limit?: number};
type Inputs = {
  "commands.list_page": {revision?: string; offset?: number; limit?: number};
  "commands.get": {id: string};
  "commands.state": {ids: string[]};
  "commands.save": {command: object; expected_revision?: string; operation_id: string};
  "commands.delete": {id: string; expected_revision: string; operation_id: string};
  "workers.list": Cursor & {include_closed?: boolean};
  "workers.interactions_list": Cursor;
  "workers.turns": Cursor & {worker_id: string; filter?: string};
  "workers.result": {turn_id: string; part?: "prompt" | "answer"; cursor?: number; max_bytes?: number};
  "files.pick": {mode?: PickMode};
  "shell.open_dir": {directory: "data" | "logs"};
};

type Results = {
  "commands.list_page": {revision: string; items: CommandSummary[]; total: number; next_offset?: number};
  "commands.get": CommandSummary & {graph?: object};
  "commands.state": {runs: Record<string, CommandRunState>; managed_available: boolean; notifications: unknown};
  "commands.save": CommandReceipt;
  "commands.delete": CommandReceipt;
  "commands.pick_script": PickScriptResult;
  "workers.list": CursorPage<WorkerInfo>;
  "workers.interactions_list": CursorPage<WorkerInteraction>;
  "workers.turns": CursorPage<WorkerTurnListItem>;
  "workers.result": WorkerResultPageResponse;
  "files.pick": PickResult;
  "shell.open_dir": {opened: boolean};
};

export type Input<Op extends ManagementOperation> = Op extends keyof Inputs ? Inputs[Op] : RequestBody;
export type Result<Op extends ManagementOperation> = Op extends keyof Results ? Results[Op] : unknown;

export interface DesktopBridge {
  ready(page: string): void;
  request<Op extends ManagementOperation>(op: Op, payload?: Input<Op>, signal?: AbortSignal): Promise<Result<Op>>;
  subscribe(receive: (event: HostEvent) => void): () => void;
  pickFiles(mode?: PickMode): Promise<PickResult>;
  pickCommandScript(): Promise<PickScriptResult>;
  windowAction(action: WindowAction): void;
  openChat(): Promise<void>;
  saveLayout(layout: Layout): void;
  startWindowDrag(): void;
  replyEditor(reply: EditorReply): void;
  closeDecision(allow: boolean): void;
  dispose(): void;
}

declare global {
  interface Window {
    webkit?: {
      messageHandlers?: {
        asterhandManagement?: {postMessage(message: PageMessage): void};
      };
    };
  }
}
