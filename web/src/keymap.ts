import type { EpicItem, StepItem } from "./epics";
import type { ContractItem } from "./tree";
import type { Row } from "./rows";

// An entry the tree shows and the cursor can rest on: a conversation row, an epic or step it steers, or a contract.
export type Item = Row | EpicItem | StepItem | ContractItem;

// The row an Escape acts on: the row, the column whose composer holds the key, and the row's state at the press.
export interface EscapeTarget {
  row: Row;
  column: "cursor" | "pinned";
  state: string;
}

// A reply box an opening focuses: the cursor's or the pinned column's box, by the key of the row it holds.
export interface BoxOpen {
  column: "cursor" | "pinned";
  key: string;
}

// isRow tells a row from an epic or step entry by its kind.
export function isRow(item: Item): item is Row {
  return item.kind === "pane" || item.kind === "session";
}
