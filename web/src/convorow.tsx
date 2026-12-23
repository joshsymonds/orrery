import { type JSX, type VNode, cloneElement } from "preact";

import { StateGlyph } from "./glyphs";
import type { HeldMove, HeldThing } from "./held";
import type { Row } from "./rows";
import type { Convo } from "./tree";

// RunItem is one thing running for a conversation, as its small row in the tree draws it: its key, running:<id>, who it is,
// what it is for, and whether it is quiet, as a shell left running is.
export interface RunItem {
  key: string;
  who: string;
  what: string;
  quiet: boolean;
}

// RunRow draws one running thing as a small row in the tree, under the conversation it runs for: its glyph, working or quiet,
// who it is and what it is for. A press calls onSelect with its key, which opens it as a held card. held is whether it is
// the thing held open, which the row marks open, and move is the motion of the change that holds it, which it then carries.
export function RunRow({
  item,
  held,
  move,
  onSelect,
}: {
  item: RunItem;
  held: boolean;
  move: HeldMove;
  onSelect: (key: string) => void;
}): JSX.Element {
  return (
    <div
      class="row step run"
      role="link"
      data-key={item.key}
      data-held={held ? "open" : undefined}
      data-move={held && move !== "" ? move : undefined}
      onClick={() => onSelect(item.key)}
    >
      <StateGlyph state={item.quiet ? "idle" : "working"} />
      <span class="label">{item.who}</span>
      <span class="doing">{item.what}</span>
    </div>
  );
}

// ConvoRowProps are a conversation's row with what runs for it under it: the conversation, the caller's draw of the row, and
// the press that selects a thing by its key.
export interface ConvoRowProps {
  convo: Convo;
  renderRow: (row: Row) => VNode;
  onSelect: (key: string) => void;
  // held is the thing held open, which the tree marks, or null when none is held.
  held?: HeldThing | null;
  // move is the motion of the change that holds it, which the held tab and the held rows carry as data-move.
  move?: HeldMove;
  // running is what runs for the conversation, its sub-agents and its shells, each drawn as a small row under its own row.
  // The app gives it for the conversation whose stream it holds while that conversation holds the open thing; absent reads
  // as none.
  running?: readonly RunItem[];
}

// ConvoRow draws a conversation as its row, which the caller draws. A conversation with something running for it is a block
// headed by that row, with a RunRow under it for each running thing; one with nothing running draws its row alone. When held
// names this conversation, it holds the thing held open: the block is the tab, the conversation's row is marked convo, and
// the open thing's row is marked open.
export function ConvoRow({ convo, renderRow, onSelect, held, move = "", running = [] }: ConvoRowProps): JSX.Element {
  // open is the key of the thing this conversation holds open, or null when it holds none. mark is the motion the held
  // tab and rows carry, or undefined when they move by none.
  const open = held && held.convo === convo.key ? held.key : null;
  const mark = open !== null && move !== "" ? move : undefined;
  const drawn = renderRow(convo.row);
  const row = open === null ? drawn : cloneElement(drawn, { "data-held": "convo", "data-move": mark });
  if (running.length === 0) {
    return <>{row}</>;
  }
  return (
    <div class="convo-block" data-held={open === null ? undefined : "tab"} data-move={mark}>
      {row}
      <div class="steers" aria-label="what is running for this conversation">
        {running.map((item) => (
          <RunRow key={item.key} item={item} held={item.key === open} move={move} onSelect={onSelect} />
        ))}
      </div>
    </div>
  );
}
