// WebView2 host bridge, surface IPC messages, and browser API extensions.

export interface WebView2MessageEvent {
  readonly data: any;
}

export interface WebView2SharedBufferEvent {
  readonly additionalData: any;
  getBuffer(): ArrayBuffer;
}

export interface WebView2Host {
  postMessage(message: any): void;
  addEventListener(type: "message", listener: (event: WebView2MessageEvent) => void): void;
  addEventListener(type: "sharedbufferreceived", listener: (event: WebView2SharedBufferEvent) => void): void;
  addEventListener(type: string, listener: (event: any) => void): void;
  removeEventListener(type: "message", listener: (event: WebView2MessageEvent) => void): void;
  removeEventListener(type: "sharedbufferreceived", listener: (event: WebView2SharedBufferEvent) => void): void;
  removeEventListener(type: string, listener: (event: any) => void): void;
  releaseBuffer?(buffer: ArrayBuffer): void;
}

export interface WebView2Bridge {
  send(message: any): void;
  subscribe(callback: (message: any) => void): () => void;
  subscribeBuffer?(callback: (meta: any, buffer: ArrayBuffer | null) => void): (() => void) | null;
}

export interface HostMessageBase {
  version?: number;
  kind: string;
  generation?: string;
  [key: string]: any;
}

export interface QuickInputHostMessage extends HostMessageBase {
  id?: string;
  text?: string;
  revision?: number;
  theme?: string;
  locale?: string;
  native_corners?: boolean;
  visible?: boolean;
  capture?: boolean;
  height?: number;
  compact?: boolean;
  conversation_id?: string;
  message?: string;
  message_key?: string;
  message_args?: Record<string, unknown>;
}

export interface CaptureBridgeMessage extends HostMessageBase {
  request_id?: string;
  capture_id?: string;
  state?: string;
  width?: number;
  height?: number;
  dpi?: number;
}

export interface CommandLogHostMessage extends HostMessageBase {
  platform?: import("./window-state").Platform;
  chrome?: import("./window-state").WindowChrome;
  window_state?: "normal" | "maximized";
  command_id?: string;
  run_id?: string;
  theme?: string;
  locale?: string;
  encoding?: string;
}

export interface NotificationHostMessage extends HostMessageBase {
  theme?: string;
  locale?: string;
  items?: any[];
}

export interface WorkerActionHostMessage extends HostMessageBase {
  theme?: string;
  locale?: string;
  items?: any[];
}

export interface SaveFilePickerAcceptType {
  description?: string;
  accept: Record<string, string[]>;
}

export interface SaveFilePickerOptions {
  suggestedName?: string;
  excludeAcceptAllOption?: boolean;
  types?: SaveFilePickerAcceptType[];
}

export interface FileSystemWritableFileStream {
  write(data: Blob | BufferSource | string): Promise<void>;
  close(): Promise<void>;
  abort?(reason?: unknown): Promise<void>;
}

export interface FileSystemFileHandle {
  readonly name: string;
  createWritable(): Promise<FileSystemWritableFileStream>;
}

declare global {
  interface Window {
    chrome?: {
      webview?: WebView2Host;
    };
    showSaveFilePicker?(options?: SaveFilePickerOptions): Promise<FileSystemFileHandle>;
  }
}
