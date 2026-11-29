import type { ComponentChildren, JSX } from "preact";

import { designMark } from "./convorow";
import { DesignFace } from "./designface";
import { EpicMark } from "./epicmark";
import { type MarkDetail, markDetailOf } from "./epicrow";
import { Icon, StateGlyph } from "./glyphs";
import type { HeldKind, HeldMove, HeldThing } from "./held";
import { HostLabel } from "./hostlabel";
import type { ContractTone, DotTone, HeldPill } from "./heldhead";

// HeldParent is the design a held contract or epic belongs to: its short name, and the press that holds the design instead.
export interface HeldParent {
  title: string;
  onGo: () => void;
}

// HeldHead is what a held card's or sheet's head says of the thing it holds, beside its title: the design it belongs to,
// the pills of its second line, its host, the commands its head carries, the note a command that did not land leaves under
// the head,
// the band under the head (a contract's band of its design's contracts), the tint of a contract's doc mark, and the face of
// the work link the phone's sheet hangs from.
export interface HeldHead {
  // parent is the design a contract or an epic belongs to, drawn as a link before the title (D15); absent, none is drawn.
  parent?: HeldParent;
  // pills are the pills of the head's second line, toned by where the thing stands; empty or absent, no line is drawn.
  pills?: readonly HeldPill[];
  // host is the host the thing runs on, named inline before the commands, as the epic's title row names it; empty or
  // absent, none is named.
  host?: string;
  // commands are what the head carries at the end of its first line: an epic's Pause, Resume, Stop and steering. The card
  // draws them; the phone's sheet leaves them to the page's foot bar.
  commands?: ComponentChildren;
  // note is a command's error, drawn under the head as an alert; empty or absent, none is drawn.
  note?: string;
  // band is drawn under the head and above the body, on the head's ground: a contract's chips of its design's contracts.
  band?: ComponentChildren;
  // tone tints a contract's doc mark by where the contract stands; absent, the mark is drawn plain.
  tone?: ContractTone;
  // face, when given, is the design's dots: the face of the work link the phone's sheet hangs from, for a design or a
  // contract of one. The card leads with its row's mark, so it draws no face.
  face?: readonly DotTone[];
}

// HeldCardProps are the held thing a desk's card draws, its title, what its head says, the motion of the change that holds
// it, the press that folds the card back, the mark its row leads with, and what the card holds. mark is the rim EpicRow
// draws for an epic, and for a contract once its epic is made; null for a design, and for a contract with no epic, whose
// marks need no counts.
export interface HeldCardProps extends HeldHead {
  thing: HeldThing;
  title: string;
  move: HeldMove;
  mark: MarkDetail | null;
  onFoldBack: () => void;
  children?: ComponentChildren;
}

// heldMark draws the mark a thing's row has in the inbox's tree: a design's mark, which the list of a conversation's designs
// leads with too; a contract's doc, tinted by tone, or its epic's rim once it has one (round 8, contractMark); an epic's
// EpicMark at 24, which EpicRow draws from the epic's detail; and a running thing's working glyph. An epic with no detail
// draws the mark with no requirements.
function heldMark(kind: HeldKind, mark: MarkDetail | null, tone: ContractTone | undefined): JSX.Element {
  switch (kind) {
    case "design":
    case "designs":
      return (
        <svg class="icon design-mark" viewBox="0 0 16 16" aria-hidden="true">
          <path d={designMark} />
        </svg>
      );
    case "contract":
      return mark === null ? (
        <span class="held-doc" data-tone={tone}>
          <Icon name="doc" />
        </span>
      ) : (
        <EpicMark detail={mark} size={24} />
      );
    case "epic":
      return <EpicMark detail={mark ?? markDetailOf(undefined)} size={24} />;
    case "running":
      return <StateGlyph state="working" />;
  }
}

// HeldPills draws a head's second line: each pill in its tone. With none, it draws nothing.
function HeldPills({ pills }: { pills: readonly HeldPill[] | undefined }): JSX.Element | null {
  if (pills === undefined || pills.length === 0) {
    return null;
  }
  return (
    <div class="held-pills">
      {pills.map((pill, index) => (
        <span key={index} class="pill" data-tone={pill.tone}>
          {pill.text}
        </span>
      ))}
    </div>
  );
}

// HeldCrumbs draws the head's crumbs: the design the thing belongs to as a link and a slash when it has one, then its title.
// A press on the design's name calls its onGo.
function HeldCrumbs({ parent, title }: { parent?: HeldParent; title: string }): JSX.Element {
  return (
    <>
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
      <span class="held-title" title={title}>
        {title}
      </span>
    </>
  );
}

// HeldNote draws a command's error under a head, as the title row draws its note: an alert, or nothing when it is empty.
function HeldNote({ note }: { note: string | undefined }): JSX.Element | null {
  return note === undefined || note === "" ? null : (
    <p class="page-note held-note" role="alert">
      {note}
    </p>
  );
}

// HeldCard draws the held card at the desk: the held thing as a rounded card set into its conversation on the right, joined
// by necks to its inbox row, with Fold back at its left in place of Close. Its head is the card's one title row (round 8,
// recordTitle): its first line begins with Fold back, on the spine that runs down its left edge, then the mark and the kind
// word of its row, the design it belongs to as a link and a slash when it has one, its title, and its host and its commands
// at the end; its second line is its pills. A command's note and the band follow the head; the page in its body draws no title row of
// its own. Its body is the children, and scrolls on its own. data-move names move, whose motion style.css draws. A press on
// Fold back calls onFoldBack, and a press on the design's name calls its onGo.
export function HeldCard(props: HeldCardProps): JSX.Element {
  const { thing, title, parent, pills, host = "", commands, note, band, tone, move, mark, onFoldBack, children } = props;
  return (
    <article class="held-card" data-kind={thing.kind} data-move={move === "" ? undefined : move} aria-label={title}>
      <span class="held-spine" aria-hidden="true" />
      <header class="held-head">
        <div class="held-line">
          <button type="button" class="fold-back" aria-label="Fold back" onClick={() => onFoldBack()}>
            <Icon name="foldBack" />
            <span>Fold back</span>
            <kbd>]</kbd>
          </button>
          <span class="held-mark" aria-hidden="true">
            {heldMark(thing.kind, mark, tone)}
          </span>
          <span class="held-kind">{thing.kind}</span>
          <HeldCrumbs parent={parent} title={title} />
          {(host !== "" || commands !== undefined) && (
            <div class="held-cmds">
              <HostLabel name={host} />
              {commands}
            </div>
          )}
        </div>
        <HeldPills pills={pills} />
      </header>
      <HeldNote note={note} />
      {band}
      <div class="held-body">{children}</div>
    </article>
  );
}

// HeldSheetProps are the held thing a narrow layout's sheet draws, its title, what its head says, the motion of the change
// that holds it, the mark its row leads with, the press that closes the sheet, and what the sheet holds.
export interface HeldSheetProps extends HeldHead {
  thing: HeldThing;
  title: string;
  move: HeldMove;
  mark: MarkDetail | null;
  onClose: () => void;
  children?: ComponentChildren;
}

// HeldSheet draws the held thing where the desk's card does not fit: a sheet over the conversation, closed by its Close
// press, with the thing's record in it. Its head is the sheet's one title row (round 8, recordPage on touch): its first line
// holds the face of the work link it hangs from (the design's dots for a design or a contract of one, else the thing's own
// mark) and the words "working on", the design it belongs to as a link and a slash when it has one, its title, its host, and
// at the right its X; its second line is its pills. The commands stay in the page's foot bar. A command's note and the band follow
// the head, and the page in its body draws no title row of its own. Its spine and its foot are the bracket's ground (D5,
// D6). The sheet has no Fold back, as D15 leaves it unchanged. data-move names move, whose motion style.css draws.
export function HeldSheet(props: HeldSheetProps): JSX.Element {
  const { thing, title, parent, pills, host = "", note, band, tone, move, mark, face, onClose, children } = props;
  return (
    <section class="held-sheet" data-kind={thing.kind} data-move={move === "" ? undefined : move} aria-label={title}>
      <span class="held-sheet-spine" aria-hidden="true" />
      <header class="held-head">
        <div class="held-line">
          <span class="held-mark" aria-hidden="true">
            {face === undefined ? heldMark(thing.kind, mark, tone) : <DesignFace dots={face} />}
          </span>
          <span class="held-kind">working on</span>
          <HeldCrumbs parent={parent} title={title} />
          <HostLabel name={host} />
          <button type="button" class="held-close" aria-label="Close" onClick={() => onClose()}>
            <Icon name="close" />
          </button>
        </div>
        <HeldPills pills={pills} />
      </header>
      <HeldNote note={note} />
      {band}
      <div class="held-body">{children}</div>
      <span class="held-sheet-foot" aria-hidden="true" />
    </section>
  );
}
