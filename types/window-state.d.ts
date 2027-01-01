export type Platform = "windows" | "macos" | "linux";
export interface WindowChrome {
  controls_position: "right" | "native-left";
  titlebar_inset_left: number;
}

export interface Appearance {
  name: string;
  locale: string;
  theme: "star" | "frost";
}

export type Layout = {expanded: boolean; nodes: number; commands: number; workers: number};

// Public initialize payload only. The host's profile and private roots stay native.
export interface WindowState extends Appearance {
  platform: Platform;
  chrome: WindowChrome;
  version: string;
  webview2_version?: string;
  source: string;
  instance?: string;
  capabilities: string[];
  layout?: Layout;
}

export type WindowAction = "minimize" | "maximize_toggle" | "close" | "start_drag" | "restore";

// No field values (in particular no credentials) are exposed to the close guard.
export interface CloseState {
  dirty?: boolean;
  recording?: boolean;
  sensitive?: boolean;
  pending?: boolean;
  revision?: string | number;
  save?(): boolean | Promise<boolean>;
  onSaveFailed?(): string | Promise<string>;
}
export type CloseCheck = () => CloseState;
