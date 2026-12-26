// Web settings controllers, async request guards, serial queues, and node/role/harness DTOs.

export interface SessionScope {
  active: boolean;
}

export type SessionProvider = () => SessionScope | null | undefined;

export interface ApiError extends Error {
  status?: number;
  code?: string;
  details?: {
    code?: string;
    message_key?: string;
    error?: string;
    [key: string]: any;
  } | null;
  messageKey?: string;
  messageArgs?: Record<string, unknown> | null;
  rawMessage?: string;
  response?: any;
}

export interface RequestGuard {
  next(): number;
  current(): number;
  invalidate(): number;
  session(): SessionScope | null | undefined;
  isAlive(gen: number): boolean;
  isAlive(scope: SessionScope | null | undefined, gen: number): boolean;
}

export type SerialQueue = <T>(fn: () => Promise<T> | T) => Promise<T>;

export interface GuardedContext {
  scope: SessionScope | null | undefined;
  gen: number;
}

export interface GuardedLoadOptions<T = any> {
  before?: (ctx: GuardedContext) => void;
  load: (ctx: GuardedContext) => Promise<T> | T;
  onSuccess?: (value: T, ctx: GuardedContext) => Promise<void> | void;
  onError?: (error: any, ctx: GuardedContext) => Promise<void> | void;
  onSettled?: (ctx: GuardedContext) => void;
}

export interface GuardedSaveOptions<T = any> {
  canRun?: (ctx: GuardedContext) => boolean;
  before?: (ctx: GuardedContext) => void;
  save: (ctx: GuardedContext) => Promise<T> | T;
  onSuccess?: (value: T, ctx: GuardedContext) => Promise<void> | void;
  onError?: (error: any, ctx: GuardedContext) => Promise<void> | void;
  onSettled?: (ctx: GuardedContext) => void;
}

export type GuardedLoadResult<T = any> =
  | {stale: true; gen: number}
  | {stale: false; ok: true; value: T; gen: number}
  | {stale: false; ok: false; error: any; gen: number};

export type GuardedSaveResult<T = any> =
  | {skipped: true; gen: number}
  | {stale: true; gen: number}
  | {stale: false; ok: true; value: T; gen: number}
  | {stale: false; ok: false; error: any; gen: number};

export interface SettingsTracker {
  readonly guard: RequestGuard;
  isPending(): boolean;
  setPending(value: boolean): void;
  reset(): void;
  runGuardedLoad<T = any>(options: GuardedLoadOptions<T>): Promise<GuardedLoadResult<T>>;
  runGuardedSave<T = any>(options: GuardedSaveOptions<T>): Promise<GuardedSaveResult<T>>;
}

export interface DesktopSettingsState {
  revision?: number;
  desired?: {
    enabled?: boolean;
    hotkey?: string;
    theme_id?: string;
    locale?: string;
  };
  effective?: {
    registered?: boolean;
    hotkey?: string;
    locale?: string;
  };
  last_operation?: string;
  last_locale_operation?: string;
  [key: string]: any;
}

export interface DesktopToggleState {
  supported?: boolean;
  available?: boolean;
  enabled?: boolean;
  disabled_by_os?: boolean;
  revision?: number;
  last_operation?: string;
  [key: string]: any;
}

export interface CaptureSettingsState {
  revision?: number;
  enabled?: boolean;
  hotkey?: string;
  [key: string]: any;
}

export interface ToolSettingsState {
  revision?: number;
  enabled?: boolean;
  mode?: "standard" | "turbo" | string;
  supported?: boolean;
  trust_rules?: Array<{id: string; [key: string]: any}>;
  [key: string]: any;
}

export interface WebSearchSettingsState {
  revision?: number;
  provider?: string;
  enabled?: boolean;
  has_credential?: boolean;
  [key: string]: any;
}

export interface RoleRecord {
  id: string;
  name: string;
  name_default?: boolean;
  archived?: boolean;
  revision?: number;
  drift?: {
    state?: string;
    runtime_name?: string;
    source_hash?: string;
    sync_revision?: number;
  } | null;
  [key: string]: any;
}

export interface HarnessInfo {
  id: string;
  name?: string;
  installed?: boolean;
  version?: string;
  path?: string;
  worker_managed?: boolean;
  workspace_write_level?: string;
  [key: string]: any;
}

export interface CredentialStatus {
  configured?: boolean;
  provider?: string;
  [key: string]: any;
}

export interface NodeSettingsState {
  revision?: number;
  name?: string;
  name_default?: boolean;
  model?: string;
  runtime?: string;
  [key: string]: any;
}
