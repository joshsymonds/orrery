import { type JSX, type VNode, cloneElement } from "preact";

import { EpicRow } from "./epicrow";
import { Icon } from "./glyphs";
import type { HeldMove, HeldThing } from "./held";
import type { Row } from "./rows";
import type { Convo, DesignNode, Hung } from "./tree";

// ConvoRowProps are a conversation's row with what it steers under it: the conversation (its row is null for a thing
// drawn as its own row), the clock its times read against, the key of the cursor's thing, whether the conversation's fold
// of ended epics is open and the press that toggles it, the caller's draw of the row, and the press that selects a thing
// by its key.
export interface ConvoRowProps {
  convo: Convo;
  now: number;
  cursorKey: string;
  endedOpen: boolean;
  onEnded: () => void;
  renderRow: (row: Row) => VNode;
  onSelect: (key: string) => void;
  // held is the thing held open, which the tree marks, or null when none is held.
  held?: HeldThing | null;
  // move is the motion of the change that holds it, which the held tab and the held rows carry as data-move.
  move?: HeldMove;
  // cardHost is the host the conversation's project card names, which its epics and steps draw only when theirs differs.
  cardHost?: string;
}

// designMark is a design's mark: round 8's design icon, drawn on the 16 grid as glyphs draws its icons. The held card's head
// draws the same mark.
export const designMark =
  "M3.5 2.5a1.5 1.5 0 1 0 0 3 1.5 1.5 0 0 0 0-3zM3.5 10.5a1.5 1.5 0 1 0 0 3 1.5 1.5 0 0 0 0-3zM12.5 6.5a1.5 1.5 0 1 0 0 3 1.5 1.5 0 0 0 0-3zM5 4h1.5c2 0 2 4 4.5 4M5 12h1.5c2 0 2-4 4.5-4";

// designName is a design's short name, its id past its last slash: "orrery-0668c87/hosts-cutover" is "hosts-cutover".
export function designName(id: string): string {
  return id.slice(id.lastIndexOf("/") + 1);
}

// DesignBlock draws a design as a block of its own. Its head is two parts that open the design: the tab, which holds the mark,
// the design's short name in the link colour and the chevron that says it opens; and, directly under the tab with no gap, the
// first line of the well, the design's page, which says what the design is building, its title, on up to two lines. Then
// come the things it owns, as the caller drew them; a design that owns nothing draws its state after its summary, since
// nothing else says where it stands. A press on either part of the head calls onSelect with the design's key, and the pointer
// over either lifts both. held is whether the design is the thing held open, which the head marks.
function DesignBlock({
  node,
  things,
  held,
  move,
  onSelect,
}: {
  node: DesignNode;
  things: VNode[];
  held: boolean;
  move: HeldMove;
  onSelect: (key: string) => void;
}): JSX.Element {
  const open = `Open the design ${node.design.title}`;
  return (
    <div class={held ? "design-block held" : "design-block"}>
      <div
        class="design-tab"
        role="link"
        tabIndex={0}
        title={open}
        data-key={node.key}
        data-held={held ? "open" : undefined}
        data-move={held && move !== "" ? move : undefined}
        onClick={() => onSelect(node.key)}
      >
        <svg class="icon design-mark" viewBox="0 0 16 16" aria-hidden="true">
          <path d={designMark} />
        </svg>
        <span class="design-name">{designName(node.design.id)}</span>
        <Icon name="chevronRight" />
      </div>
      <div class="design-well">
        <p class="design-summary" title={open} onClick={() => onSelect(node.key)}>
          <span>{node.design.title}</span>
        </p>
        {things.length === 0 && <p class="design-state">{node.design.state}</p>}
        {things}
      </div>
    </div>
  );
}

// ConvoRow draws a conversation as its row, which the caller draws. A conversation with anything of its own is a block headed
// by that row: under it, in .steers, are the things in no design, each an EpicRow, then a DesignBlock for each design it
// works, then, when the conversation has ended epics, a fold line that reads how many they are, and under it, while the fold
// is open, an EpicRow for each folded epic. A conversation with nothing of its own draws its row alone. A conversation with
// no row is its one thing, drawn as that thing's EpicRow at the top level, and a design with no row is its DesignBlock at the
// top level. The cursor's key marks its EpicRow current, and its step current when it is a step's key. A press on a thing
// calls onSelect with its key. When held names this conversation, it holds the thing held open: the block is the tab, the
// conversation's row is marked convo, and the open thing's row, or its design's tab, is marked open. A conversation with no
// row holds its open thing with no tab.
export function ConvoRow({
  convo,
  now,
  cursorKey,
  endedOpen,
  onEnded,
  renderRow,
  onSelect,
  held,
  move = "",
  cardHost,
}: ConvoRowProps): JSX.Element {
  // open is the key of the thing this conversation holds open, or null when it holds none. mark is the motion the held
  // tab and rows carry, or undefined when they move by none.
  const open = held && held.convo === convo.key ? held.key : null;
  const mark = open !== null && move !== "" ? move : undefined;
  const thing = (hung: Hung): VNode => (
    <EpicRow
      key={hung.key}
      hung={hung}
      now={now}
      current={hung.key === cursorKey}
      currentStep={cursorKey}
      cardHost={cardHost}
      held={hung.key === open}
      move={move}
      onSelect={onSelect}
    />
  );
  const designs = convo.designs ?? [];
  const designed = new Set(designs.flatMap((node) => node.hung.map((hung) => hung.key)));
  const own = convo.hung.filter((hung) => !designed.has(hung.key)).map(thing);
  const blocks = designs.map((node) => (
    <DesignBlock
      key={node.key}
      node={node}
      things={node.hung.map(thing)}
      held={node.key === open}
      move={move}
      onSelect={onSelect}
    />
  ));
  if (convo.row === null) {
    return (
      <>
        {own}
        {blocks}
      </>
    );
  }
  const folded = convo.folded;
  const drawn = renderRow(convo.row);
  const row = open === null ? drawn : cloneElement(drawn, { "data-held": "convo", "data-move": mark });
  if (own.length === 0 && folded.length === 0 && designs.length === 0) {
    return <>{row}</>;
  }
  return (
    <div class="convo-block" data-held={open === null ? undefined : "tab"} data-move={mark}>
      {row}
      <div class="steers" aria-label="what this conversation steers">
        {own}
        {blocks}
        {folded.length > 0 && (
          <button type="button" class="steers-fold" aria-expanded={endedOpen} onClick={onEnded}>
            <Icon name={endedOpen ? "chevronDown" : "chevronRight"} />
            <span>{`${folded.length} ended`}</span>
          </button>
        )}
        {endedOpen && folded.map(thing)}
      </div>
    </div>
  );
}
