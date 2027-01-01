import type {DesktopBridge, EditorReply, EditorRequest, ManagementDomain, DragEvent} from "./management-ipc.d.ts";
import type {CloseCheck} from "./window-state.d.ts";
import type {Navigation} from "./navigation.d.ts";

export interface LiveEditors {
  page: string;
  attach(): void;
  stop(): void;
  receive(message: EditorRequest, send: (response: {page: string; reply: EditorReply}) => void): Promise<void>;
  register(adapter: object): {invalidate(): void; dispose(): void};
}

export type ConfirmResult = "confirm" | "cancel" | "save";
export interface ConfirmOptions {
  messageKey: string;
  message?: string;
  args?: Record<string, unknown>;
  confirmKey?: string;
  save?: boolean;
}
export interface ConfirmService {
  choose(options: ConfirmOptions): Promise<ConfirmResult>;
  confirm(options: ConfirmOptions | string, stillCurrent?: () => boolean): Promise<boolean>;
  dispose(): void;
}

export interface BrowserClient {
  api(path: string, options?: RequestInit): Promise<any>;
  stream(page: string): EventSource;
}

export interface AdminTransport {
  request: DesktopBridge["request"];
  subscribe(callback: (domain: ManagementDomain) => void): () => void;
  dispose(): void;
}

export interface ManagementServices {
  admin: AdminTransport;
  editors: LiveEditors;
  // Retain the same ID when reconciling the result of an uncertain commit.
  newOperationID(): string;
  navigate: Navigation["navigate"];
  onCloseCheck(check: CloseCheck): () => void;
  onDrag(callback: (event: DragEvent) => void): () => void;
  confirm: ConfirmService["confirm"];
  copy(text: string): Promise<void>;
  isPrimaryMod(event: Pick<KeyboardEvent, "ctrlKey" | "metaKey">): boolean;
  pickFiles: DesktopBridge["pickFiles"];
  pickCommandScript: DesktopBridge["pickCommandScript"];
}
