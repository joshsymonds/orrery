import type { ComponentChildren } from "preact";
import type { Row } from "../rows";

export interface FieldItem {
  id: string;
  kind: "reader" | "draft";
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
  /** Copy local metadata from the actual menu source, including a Design binding. */
  onCopy?(from: string, to: string): void;
  /** An open starter is a page. A dialog on top of it blocks shortcuts. */
  blocked?(): boolean;
}

export interface FieldTabs {
  items: FieldItem[];
  selected: string | null;
  select(id: string | null): void;
  cycle(step: -1 | 1): void;
  open(row: Row, copy?: boolean, from?: string): string | undefined;
  draft(id: string, project: string): void;
  started(id: string, row: Row, edited?: boolean): void;
  close(id: string): void;
  canReopen: boolean;
  reopen(): void;
  pin(id: string): void;
  newInbox(): void;
}

export interface FieldStripProps {
  tabs: FieldTabs;
  project: string;
  onNew(): void;
  /** Optional project-specific display names, tints or Director seals. */
  display?(item: FieldItem): {project?: string; label?: string; tint?: string; seal?: ComponentChildren};
}
