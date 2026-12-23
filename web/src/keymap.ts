import type { Row } from "./rows";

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
