import type {ManagementDomain} from "./management-ipc.d.ts";
import type {ManagementServices} from "./management-services.d.ts";

// The reserved transfers view cannot be routed to until its service exists.
export type ViewID = "nodes" | "commands" | "workers" | "settings" | "transfers";
export type ActiveView = Exclude<ViewID, "transfers">;
export type Route = Readonly<{view: ActiveView; command_id?: string}>;
export interface NavigationTarget {
  view?: ViewID;
  command_id?: string;
}

export interface ManagementView {
  mount?(services: ManagementServices): void;
  activate?(route: Route): void;
  deactivate?(): void;
  canLeave?(next: Route): boolean | Promise<boolean>;
  setVisible?(visible: boolean): void;
  relocalize?(): void;
  changed?(domain: ManagementDomain): void;
  dispose?(): void;
}

export interface CommandView extends ManagementView {
  currentCommand?(): string | undefined;
  canSwitchCommand?(id: string): boolean | Promise<boolean>;
  focusCommand?(): void;
}
export type Views = Partial<Record<ActiveView, ManagementView>> & {commands?: CommandView};

export interface Navigation {
  navigate(target?: NavigationTarget): Promise<boolean>;
  current(): Route | undefined;
  dispose(): void;
}
