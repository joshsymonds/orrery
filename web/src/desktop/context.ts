import type { Client } from "@connectrpc/connect";
import type { Tabs } from "../gen/orrery/v1/tabs_pb";
import { createContext, type ComponentChildren } from "preact";
import type { WriteOutcome } from "../accountswrite";
import type { SendOutcome } from "../actions";
import type { App } from "../app";
import type { MagnumRoute } from "../magnum/route";
import type { Row } from "../rows";
import type { DesktopBridge, Pane, Tab, WindowState } from "./contracts";
import type { RestoreConversation } from "./restore";
import type { ComposerOwner } from "./focus";

export type AppInputs = Parameters<typeof App>[0];
export interface MagnumProviders {
  field?: (route: MagnumRoute, pane: Pane) => ComponentChildren;
  timeline?: (route: MagnumRoute, pane: Pane) => ComponentChildren;
  conversation?: (route: MagnumRoute, pane: Pane) => ComponentChildren;
  work?: (route: MagnumRoute, pane: Pane) => ComponentChildren;
}
export interface DesktopSession {
  tabs?: Client<typeof Tabs>;
  bridge: DesktopBridge;
  restore?: RestoreConversation;
  magnum?: MagnumProviders;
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
  editHome?: (edit: (tab: Tab) => Tab) => void;
  sidebar?: boolean;
  toggleSidebar?: () => void;
  closePane?: () => void;
  onArchived?: (row: Row) => void;
  openConversation?: (row: Row) => void;
  usageSlot?: HTMLElement | null;
  history: Pick<History, "back" | "forward"> & Required<Pick<AppInputs, "address" | "onAddress">>;
  onRename(row: Row, title: string, outcome: WriteOutcome<unknown>): void;
  onDelivery(event: Delivery, sent?: string): void;
  onReading(anchor: Pane["anchor"]): void;
  onDraft(text: string): void;
  flushDraft?(): Promise<void>;
  retained: ComponentChildren;
}
export const DesktopContext = createContext<ViewContext | null>(null);

declare global {
  interface Window {
    orreryDesktop?: DesktopBridge;
  }
}
