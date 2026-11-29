import type { JSX } from "preact";

import { DesignFace } from "./designface";
import { EpicMark } from "./epicmark";
import { Icon } from "./glyphs";
import type { WorkFace, WorkLinkItem } from "./work";

// WorkLinkProps are the links a conversation's title row draws: what it works on, whether the layout is the phone's, the key
// of the thing the phone's sheet holds under the head, whose link is lit, what a press on a link calls, with the thing it
// opens, and what "+n" calls, which holds the list of all of them.
export interface WorkLinkProps {
  items: readonly WorkLinkItem[];
  narrow: boolean;
  lit?: string;
  onOpen: (item: WorkLinkItem) => void;
  onAll: () => void;
}

// linksAtDesk and linksNarrow are how many links the title row draws before its "+n" control.
const linksAtDesk = 2;
const linksNarrow = 1;

// designsKey is how the key of the list of a conversation's designs begins, which lights "+n" while the phone's sheet holds it.
const designsKey = "designs:";

// WorkFaceMark draws a link's face (round 8, D9): a design's dots, or its mark while it has no contract; an epic's rim at the
// gauge's size; a contract's doc, in its state's tone. It is decoration beside the name.
function WorkFaceMark({ face }: { face: WorkFace }): JSX.Element {
  switch (face.kind) {
    case "design":
      return <DesignFace dots={face.dots} />;
    case "epic":
      return <EpicMark detail={face.mark} size={24} />;
    case "contract":
      return (
        <span class="wlink-doc" data-tone={face.tone} aria-hidden="true">
          <Icon name="doc" />
        </span>
      );
  }
}

// WorkLink draws what a conversation is working on, in its title row after the title and a dot (round 8, D9): each thing as
// a plain link of its face and its name, two at the desk and one under 760px, then a "+n" control for the rest, which holds
// the list of all of them as the card set into the conversation (or the phone's sheet), not a menu. No pill, no chevron, no
// state and no asks. Each link calls onOpen with its thing, and "+n" calls onAll. The link of the thing whose key is lit, or
// of the design that holds it, is aria-current, so the head names what the sheet holds; "+n" is when the sheet holds the
// list. A conversation that works on nothing draws nothing.
export function WorkLink({ items, narrow, lit, onOpen, onAll }: WorkLinkProps): JSX.Element | null {
  if (items.length === 0) {
    return null;
  }
  const shown = narrow ? linksNarrow : linksAtDesk;
  const more = items.length - shown;
  const on = (item: WorkLinkItem): boolean => lit !== undefined && (item.key === lit || item.kids.includes(lit));
  const allOn = lit !== undefined && lit.startsWith(designsKey);
  return (
    <span class="wlinks" aria-label="what this conversation is working on">
      <span class="wsep" aria-hidden="true">
        ·
      </span>
      {items.slice(0, shown).map((item) => (
        <button
          key={item.key}
          type="button"
          class="wlink"
          data-kind={item.kind}
          title={`Open ${item.name}`}
          aria-current={on(item) ? "true" : undefined}
          onClick={() => onOpen(item)}
        >
          <WorkFaceMark face={item.face} />
          <span class="nm">{item.name}</span>
        </button>
      ))}
      {more > 0 && (
        <button
          type="button"
          class="wlink all"
          title={`All ${items.length} things this conversation is working on`}
          aria-current={allOn ? "true" : undefined}
          onClick={() => onAll()}
        >
          <span class="nm">{`+${more}`}</span>
        </button>
      )}
    </span>
  );
}
