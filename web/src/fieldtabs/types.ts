import type { ComponentChildren } from "preact";
import type { Row } from "../rows";
import type { WindowState } from "../desktop/contracts";
import type { Controls } from "../desktop/tabs";

// Only existing native targets enter this window. Field and unsubmitted
// questions are local to the Field shell, even when Tabs sync is running.
export interface FieldDesktop {
  window: WindowState;
  windows: WindowState[];
  controls: Controls;
  active: boolean;
}
export type FieldRenderer = (desktop: FieldDesktop) => ComponentChildren;

export interface FieldItem {
  id: string;
  kind: "reader" | "draft" | "inbox";
  session?: string;
  row?: Row;
  project: string;
  label: string;
  pinned: boolean;
  waiting: boolean;
  completed: boolean;
  unread: boolean;
}

export interface FieldOptions {
  /** Leave Field mode after selecting a native Inbox, or on New Inbox. */
  onInbox?(): void;
  /** Disable key ownership when a retained shell is hidden. */
  active?: boolean;
  /** An open starter is a page. A dialog on top of it blocks shortcuts. */
  blocked?(): boolean;
}

export interface FieldTabs {
  items: FieldItem[];
  selected: string | null;
  select(id: string | null): void;
  cycle(step: -1 | 1): void;
  open(row: Row, copy?: boolean): void;
  draft(id: string, project: string): void;
  started(id: string, row: Row): void;
  close(id: string): void;
  reopen(): void;
  pin(id: string): void;
  newInbox(): void;
  move?(id: string, destination?: string): void;
  destinations: string[];
}

export interface FieldStripProps {
  tabs: FieldTabs;
  project: string;
  onNew(): void;
  /** Optional project-specific display names, tints or Director seals. */
  display?(item: FieldItem): {project?: string; label?: string; tint?: string; seal?: ComponentChildren};
}
