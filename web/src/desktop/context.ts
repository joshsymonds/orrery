import type { Client } from "@connectrpc/connect";
import type { Tabs } from "../gen/vada/v1/tabs_pb";
import { createContext, type ComponentChildren } from "preact";
import type { WriteOutcome } from "../accountswrite";
import type { SendOutcome } from "../actions";
import type { HostStatusResponse } from "../gen/vada/v1/vada_pb";
import type { App } from "../app";
import type { Row } from "../rows";
import type { DesktopBridge, Pane, Tab, WindowState } from "./contracts";
import type { RestoreConversation } from "./restore";
import type { ComposerOwner } from "./focus";

export type AppInputs = Parameters<typeof App>[0] & {
  onOwnerChange?(status: HostStatusResponse): void;
  panesComplete?: boolean;
};
export interface DesktopSession {
  tabs?: Client<typeof Tabs>;
  bridge: DesktopBridge;
  restore?: RestoreConversation;
}
export type Delivery =
  | { phase: "sending" | "failed" | "unknown"; promptId: string }
  | { phase: "accepted"; promptId: string; receipt: SendOutcome };

// Scoped to a retained App instance. Hidden copies still receive live inputs.
export interface ViewContext extends DesktopSession {
  app: AppInputs;
  window: WindowState;
  tab: Tab;
  pane: Pane;
  owner: ComposerOwner | null;
  renderField?: (browse: () => void) => ComponentChildren;
  sidebar?: boolean;
  toggleSidebar?: () => void;
  closePane?: () => void;
  onArchived?: (row: Row) => void;
  openConversation?: (row: Row) => void;
  usageSlot?: HTMLElement | null;
  history: { projectSource?: string } & Pick<History, "back" | "forward"> & Required<Pick<AppInputs, "address" | "onAddress">>;
  onRename(row: Row, title: string, outcome: WriteOutcome<unknown>): void;
  onDelivery(event: Delivery, sent?: string, observed?: string): void;
  registerUnlisted?: (pane: string, row: Row) => () => void;
  onReading(anchor: Pane["anchor"]): void;
  onDraft(text: string, observed?: string): void;
  flushDraft?(): Promise<void>;
}
export const DesktopContext = createContext<ViewContext | null>(null);

declare global {
  interface Window {
    vadaDesktop?: DesktopBridge;
  }
}
