import type { ComponentChildren, JSX } from "preact";

import { Icon, StateGlyph } from "./glyphs";
import type { HeldMove } from "./held";

// HeldPill is the pill of a held card's second line: its words and its tone.
export interface HeldPill {
  text: string;
  tone: "live";
}

// HeldCardProps are what a desk's held card draws of a running thing: its title, its pill, the motion of the change that
// holds it, the press that folds the card back, and what the card holds.
export interface HeldCardProps {
  title: string;
  pill: HeldPill;
  move: HeldMove;
  onFoldBack: () => void;
  children?: ComponentChildren;
}

// HeldTitle draws a head's title, and HeldPillLine its second line: the pill in its tone.
function HeldTitle({ title }: { title: string }): JSX.Element {
  return (
    <span class="held-title" title={title}>
      {title}
    </span>
  );
}

function HeldPillLine({ pill }: { pill: HeldPill }): JSX.Element {
  return (
    <div class="held-pills">
      <span class="pill" data-tone={pill.tone}>
        {pill.text}
      </span>
    </div>
  );
}

// HeldCard draws the held card at the desk: a running thing as a rounded card set into its conversation on the right, joined
// by necks to its inbox row, with Fold back at its left in place of Close. Its head's first line begins with Fold back, on
// the spine that runs down its left edge, then the working glyph of its row, its kind word and its title; its second line is
// its pill. Its body is the children, and scrolls on its own. data-move names move, whose motion style.css draws. A press on
// Fold back calls onFoldBack.
export function HeldCard({ title, pill, move, onFoldBack, children }: HeldCardProps): JSX.Element {
  return (
    <article class="held-card" data-move={move === "" ? undefined : move} aria-label={title}>
      <span class="held-spine" aria-hidden="true" />
      <header class="held-head">
        <div class="held-line">
          <button type="button" class="fold-back" aria-label="Fold back" onClick={() => onFoldBack()}>
            <Icon name="foldBack" />
            <span>Fold back</span>
          </button>
          <span class="held-mark" aria-hidden="true">
            <StateGlyph state="working" />
          </span>
          <span class="held-kind">running</span>
          <HeldTitle title={title} />
        </div>
        <HeldPillLine pill={pill} />
      </header>
      <div class="held-body">{children}</div>
    </article>
  );
}

// HeldSheetProps are what a narrow layout's sheet draws of a running thing: its title, its pill, the motion of the change
// that holds it, the press that closes the sheet, and what the sheet holds.
export interface HeldSheetProps {
  title: string;
  pill: HeldPill;
  move: HeldMove;
  onClose: () => void;
  children?: ComponentChildren;
}

// HeldSheet draws the running thing where the desk's card does not fit: a sheet over the conversation, closed by its Close
// press. Its head's first line holds the working glyph, its kind word, its title, and at the right its X; its second line is
// its pill. Its spine and its foot are the bracket's ground. data-move names move, whose motion style.css draws.
export function HeldSheet({ title, pill, move, onClose, children }: HeldSheetProps): JSX.Element {
  return (
    <section class="held-sheet" data-move={move === "" ? undefined : move} aria-label={title}>
      <span class="held-sheet-spine" aria-hidden="true" />
      <header class="held-head">
        <div class="held-line">
          <span class="held-mark" aria-hidden="true">
            <StateGlyph state="working" />
          </span>
          <span class="held-kind">running</span>
          <HeldTitle title={title} />
          <button type="button" class="held-close" aria-label="Close" onClick={() => onClose()}>
            <Icon name="close" />
          </button>
        </div>
        <HeldPillLine pill={pill} />
      </header>
      <div class="held-body">{children}</div>
      <span class="held-sheet-foot" aria-hidden="true" />
    </section>
  );
}
