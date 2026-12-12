// DesignsList draws the list of all a conversation works on, which "+n" in its title holds as the card set into the
// conversation (round 8, designsPage and holdRows; subject-many-open): each design as a block of its own, headed by a tab of
// its face and short name with the word design beside it, its state on the page under the tab and what it asks under
// that, then its contracts and epics in a well; then what the conversation steers with no design. A row opens what it
// names.

import type { JSX } from "preact";

import { designName } from "./convorow";
import { DesignFace } from "./designface";
import { EpicMark } from "./epicmark";
import { epicRowWords, hungName, nodeMarkDetail } from "./epicrow";
import type { DesignsGetResponse } from "./gen/orrery/v1/designs_pb";
import { Icon } from "./glyphs";
import { designDots, designPills, type HeldPill } from "./heldhead";
import { type Convo, type DesignNode, type Hung, inStartOrder } from "./tree";

// DesignsListProps are the conversation whose list it is, as the inbox's tree holds it, the time at which its words are
// read, in unix seconds, each design's record when the app has read it, and what a press on a row calls, with the key of the
// thing it names.
export interface DesignsListProps {
  convo: Convo;
  now: number;
  recordOf: (id: string) => DesignsGetResponse | null;
  onOpen: (key: string) => void;
}

// ListModel is what the list draws: the conversation's designs, each with what it holds, and what it steers with no design.
export interface ListModel {
  designs: DesignNode[];
  loose: Hung[];
}

// listOf is the list of a conversation: its designs in the tree's order, then everything it steers that no design holds,
// its live things first and then those that have ended.
export function listOf(convo: Convo): ListModel {
  const designs = convo.designs ?? [];
  const held = new Set(designs.flatMap((design) => design.hung.map((hung) => hung.key)));
  return { designs, loose: [...convo.hung, ...convo.folded].filter((hung) => !held.has(hung.key)) };
}

// thingsCount is how many things the list holds: each design, and each thing steered with no design.
export function thingsCount(model: ListModel): number {
  return model.designs.length + model.loose.length;
}

// plural is count and its noun, the noun taking an s past one.
function plural(count: number, noun: string): string {
  return `${count} ${noun}${count === 1 ? "" : "s"}`;
}

// DesignLine is what a design's row says: where it stands, and what it asks.
interface DesignLine {
  words: string;
  asks: string;
  tone: "attention" | "live" | "";
}

// designLineOf is what a design's row says (round 8, designWords): how many contracts it has, then where it stands, as its
// held head's pills say it, and under that what it asks, which is those pills in attention. A design with no contracts whose
// record is not read yet says the state the server gives it. The row is attention while it asks, and live while a pill is.
function designLineOf(node: DesignNode, record: DesignsGetResponse | null, now: number): DesignLine {
  const pills = designPills(node.design, record, now, false);
  const asks = pills.filter((pill) => pill.tone === "attention");
  const stands = pills.filter((pill) => pill.tone !== "attention");
  const count = node.design.contracts.length;
  const parts = [
    ...(count > 0 ? [plural(count, "contract")] : []),
    ...(pills.length === 0 ? [node.design.state] : stands.map((pill: HeldPill) => pill.text)),
  ].filter((part) => part !== "");
  return {
    words: parts.join(" · "),
    asks: asks.map((pill) => pill.text).join(" · "),
    tone: asks.length > 0 ? "attention" : pills.some((pill) => pill.tone === "live") ? "live" : "",
  };
}

// ThingRow draws a contract or an epic of the list: its mark (an epic's rim, a contract's doc), its name, its words, and
// what blocks it, in attention, under them. A press calls onOpen with its key.
function ThingRow({ hung, now, onOpen }: { hung: Hung; now: number; onOpen: (key: string) => void }): JSX.Element {
  const words = epicRowWords(hung, now);
  const line = [words.version, words.words, words.count].filter((part) => part !== "").join(" · ");
  return (
    <button
      type="button"
      class={`hrow ${hung.kind}`}
      data-tone={words.blocker === "" ? undefined : "attention"}
      onClick={() => onOpen(hung.key)}
    >
      {hung.kind === "epic" ? (
        <EpicMark detail={nodeMarkDetail(hung)} size={24} />
      ) : (
        <span class="hdoc" aria-hidden="true">
          <Icon name="doc" />
        </span>
      )}
      <span class="nm">{hungName(hung)}</span>
      {line !== "" && <span class="st">{line}</span>}
      {words.blocker !== "" && (
        <span class="sub">
          <Icon name="question" />
          {words.blocker}
        </span>
      )}
    </button>
  );
}

// looseLabel is what the group of things steered with no design says it is: epics, contracts, or both, by how many.
function looseLabel(loose: readonly Hung[]): string {
  if (loose.every((hung) => hung.kind === "epic")) {
    return loose.length === 1 ? "a Change with no design" : "Changes with no design";
  }
  if (loose.every((hung) => hung.kind === "contract")) {
    return loose.length === 1 ? "a contract with no design" : "contracts with no design";
  }
  return "with no design";
}

// DesignsList draws the list. A design heads its block (D17, D18): its tab, the word design beside it, and its line on the
// well's ground under the tab, then its contracts and epics in a well inside the block. A press on a design's head opens
// the design, and on a row the thing it names.
export function DesignsList({ convo, now, recordOf, onOpen }: DesignsListProps): JSX.Element {
  const model = listOf(convo);
  return (
    <div class="designs-list">
      {model.designs.map((node) => {
        const name = designName(node.design.id);
        const line = designLineOf(node, recordOf(node.design.id), now);
        return (
          <div key={node.key} class="hgroup nest">
            <button type="button" class="hrow design" data-tone={line.tone === "" ? undefined : line.tone} onClick={() => onOpen(node.key)}>
              <span class="dtab">
                <DesignFace dots={designDots(node.design)} />
                <span class="nm">{name}</span>
              </span>
              <span class="rlabel">design</span>
              {line.words !== "" && <span class="st">{line.words}</span>}
              {line.asks !== "" && (
                <span class="sub">
                  <Icon name="question" />
                  {line.asks}
                </span>
              )}
            </button>
            {node.hung.length > 0 && (
              <div class="hkids" aria-label={`what ${name} holds`}>
                {inStartOrder(node).map((hung) => (
                  <ThingRow key={hung.key} hung={hung} now={now} onOpen={onOpen} />
                ))}
              </div>
            )}
          </div>
        );
      })}
      {model.loose.length > 0 && (
        <div class="hgroup">
          <span class="rlabel">{looseLabel(model.loose)}</span>
          {model.loose.map((hung) => (
            <ThingRow key={hung.key} hung={hung} now={now} onOpen={onOpen} />
          ))}
        </div>
      )}
    </div>
  );
}
