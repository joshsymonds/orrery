import type { ComponentChildren, JSX } from "preact";

import { designMark } from "./convorow";
import { EpicMark } from "./epicmark";
import { type MarkDetail, markDetailOf } from "./epicrow";
import { Icon, StateGlyph } from "./glyphs";
import type { HeldKind, HeldMove, HeldThing } from "./held";

// HeldParent is the design a held contract or epic belongs to: its title, and the press that holds the design instead.
export interface HeldParent {
  title: string;
  onGo: () => void;
}

// HeldCardProps are the held thing a desk's card draws, its title, the design it belongs to, the motion of the change that
// holds it, the press that folds the card back, the epic's mark, and what the card holds. mark is the detail the EpicMark
// EpicRow draws for the epic reads, and null for a design or a contract, whose marks need no counts.
export interface HeldCardProps {
  thing: HeldThing;
  title: string;
  // parent is the design a contract or an epic belongs to, drawn as a link before the title (D15); absent, none is drawn.
  parent?: HeldParent;
  move: HeldMove;
  mark: MarkDetail | null;
  onFoldBack: () => void;
  // state is the line under the head, its state as a pill; absent, none is drawn. A running thing's is "running · 2:11"
  // (round 8, section 4).
  state?: ComponentChildren;
  children?: ComponentChildren;
}

// heldMark draws the mark a thing's row has in the inbox's tree: a design's mark, a contract's doc, an epic's EpicMark at
// 24, which EpicRow draws from the epic's detail, and a running thing's working glyph. An epic with no detail draws the mark
// with no requirements.
function heldMark(kind: HeldKind, mark: MarkDetail | null): JSX.Element {
  switch (kind) {
    case "design":
      return (
        <svg class="icon design-mark" viewBox="0 0 16 16" aria-hidden="true">
          <path d={designMark} />
        </svg>
      );
    case "contract":
      return <Icon name="doc" />;
    case "epic":
      return <EpicMark detail={mark ?? markDetailOf(undefined)} size={24} />;
    case "running":
      return <StateGlyph state="working" />;
  }
}

// HeldCard draws the held card at the desk: the held thing as a rounded card set into its conversation on the right, joined
// by necks to its inbox row, with Fold back at its left in place of Close. Its head begins with Fold back, on the spine that
// runs down its left edge, then the mark and the kind word of its row, the design it belongs to as a link and a slash when
// it has one, and its title. Its body is the children, and scrolls on its own. data-move names move, whose motion style.css
// draws. A press on Fold back calls onFoldBack, and a press on the design's name calls its onGo.
export function HeldCard(props: HeldCardProps): JSX.Element {
  const { thing, title, parent, move, mark, onFoldBack, state, children } = props;
  return (
    <article class="held-card" data-kind={thing.kind} data-move={move === "" ? undefined : move} aria-label={title}>
      <span class="held-spine" aria-hidden="true" />
      <header class="held-head">
        <button type="button" class="fold-back" aria-label="Fold back" onClick={() => onFoldBack()}>
          <Icon name="foldBack" />
          <span>Fold back</span>
          <kbd>]</kbd>
        </button>
        <span class="held-mark" aria-hidden="true">
          {heldMark(thing.kind, mark)}
        </span>
        <span class="held-kind">{thing.kind}</span>
        {parent !== undefined && (
          <>
            <button type="button" class="held-parent" onClick={() => parent.onGo()}>
              {parent.title}
            </button>
            <span class="held-slash" aria-hidden="true">
              /
            </span>
          </>
        )}
        <span class="held-title">{title}</span>
      </header>
      {state !== undefined && <div class="held-state">{state}</div>}
      <div class="held-body">{children}</div>
    </article>
  );
}

// HeldSheetProps are the held thing a narrow layout's sheet draws, its title, the motion of the change that holds it, the
// epic's mark, the press that closes the sheet, and what the sheet holds.
export interface HeldSheetProps {
  thing: HeldThing;
  title: string;
  move: HeldMove;
  mark: MarkDetail | null;
  onClose: () => void;
  // state is the line under the head, as the card's; absent, none is drawn.
  state?: ComponentChildren;
  children?: ComponentChildren;
}

// HeldSheet draws the held thing where the desk's card does not fit: a sheet over the conversation, closed by its Close
// press, with the thing's record in it. Its head holds the thing's mark, its kind word and its title, and at the right its X.
// Its spine and its foot are the bracket's ground (D5, D6). The sheet has no Fold back, as D15 leaves it unchanged. data-move
// names move, whose motion style.css draws.
export function HeldSheet(props: HeldSheetProps): JSX.Element {
  const { thing, title, move, mark, onClose, state, children } = props;
  return (
    <section class="held-sheet" data-kind={thing.kind} data-move={move === "" ? undefined : move} aria-label={title}>
      <span class="held-sheet-spine" aria-hidden="true" />
      <header class="held-head">
        <span class="held-mark" aria-hidden="true">
          {heldMark(thing.kind, mark)}
        </span>
        <span class="held-kind">{thing.kind}</span>
        <span class="held-title">{title}</span>
        <button type="button" class="held-close" aria-label="Close" onClick={() => onClose()}>
          <Icon name="close" />
        </button>
      </header>
      {state !== undefined && <div class="held-state">{state}</div>}
      <div class="held-body">{children}</div>
      <span class="held-sheet-foot" aria-hidden="true" />
    </section>
  );
}
