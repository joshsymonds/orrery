import type { JSX } from "preact";

import { designName } from "./convorow";
import {
  type ChildTone,
  childState,
  designAsks,
  designNowSentence,
  designStateWords,
  isReleasedWords,
  orderWaitOf,
  runningStepsOf,
  startWords,
} from "./designrows";
import { deliveryStage } from "./designwords";
import { EpicMark } from "./epicmark";
import { type MarkDetail, epicRowWords, markDetailOf, nodeMarkDetail, unreachedMark } from "./epicrow";
import type { Contract } from "./gen/orrery/v1/contracts_pb";
import type { EpicsGetResponse } from "./gen/orrery/v1/epics_pb";
import { Icon } from "./glyphs";
import { HostLabel } from "./hostlabel";
import { type Need, epicNeeds } from "./needs";
import { clock } from "./reader";
import { nowSentenceOf } from "./recordwords";
import { trackPart, trackParts } from "./status";
import type { DesignNode, EpicNode, Hung } from "./tree";

// The contract state that waits to be read and accepted.
const proposedState = "proposed";

// A stage of a card's track: a part passed, the part the item is in now, or a part still ahead.
export type TrackStage = "done" | "now" | "ahead";

// CardModel is one card's words: the item key its card, act and Open open, its slug, the detail its mark reads (null for a
// contract), its tone (attention, live, or none), its state (the pill's words), its track (one stage per trackParts
// part), its now sentence, its asks (empty when nothing is asked), the button that answers the ask (empty when none), its
// count, and the host its epic runs on (empty for a contract, and for an epic with none).
export interface CardModel {
  key: string;
  slug: string;
  detail: MarkDetail | null;
  tone: string;
  state: string;
  track: TrackStage[];
  now: string;
  asks: string;
  act: string;
  count: string;
  host: string;
}

// workCardOf reads the card of a hung thing at now, in unix seconds: a contract waiting to be read and accepted, whether
// it hangs alone or under its epic, or else the card of the epic.
export function workCardOf(hung: Hung, now: number): CardModel {
  if (hung.kind === "contract") {
    return contractCard(hung.key, hung.contract);
  }
  if (hung.contract?.state === proposedState) {
    return contractCard(hung.key, hung.contract);
  }
  return epicCard(hung, now);
}

// contractCard reads a contract waiting: its slug, its care, the contract's title, the decisions it leaves or that it
// waits to be accepted, its version, and the Read and decide that opens it.
function contractCard(key: string, contract: Contract): CardModel {
  const decisions = contract.openDecisions;
  const waiting = contract.state === proposedState;
  return {
    key,
    slug: contract.id.slice(contract.id.lastIndexOf("/") + 1),
    detail: null,
    tone: waiting ? "attention" : "",
    state: contract.care === "" ? contract.state : `${contract.care} care`,
    track: stagesOf(0),
    now: contract.title,
    asks: !waiting
      ? ""
      : decisions > 0n
        ? `${decisions} ${decisions === 1n ? "decision" : "decisions"} left to answer`
        : "waits for you to accept",
    act: waiting ? "Read and decide" : "",
    count: `v${contract.version}`,
    host: "",
  };
}

// epicCard reads an epic's card: its words from the row, its track from its phase, its now sentence, and its need. An
// epic with a need of its own, a live epic that is not archived, asks: its question under Answer, or else its blocker
// under Decide. A live epic with no need is building; an ended epic has no tone.
function epicCard(node: EpicNode, now: number): CardModel {
  const listed = node.listed;
  const detail = node.block.epic.detail;
  const words = epicRowWords(node, now);
  const need = detail === undefined || listed.archived ? undefined : epicNeeds([listed], new Map([[listed.id, detail]]))[0];
  const ask = askOf(need, detail, words.blocker);
  const part = detail === undefined ? undefined : trackPart(detail);
  return {
    key: node.key,
    slug: listed.slug,
    detail: markDetailOf(detail),
    tone: need !== undefined ? "attention" : listed.live && !listed.archived ? "live" : "",
    state: words.words,
    track: stagesOf(part === undefined ? 1 : trackParts.indexOf(part), part !== undefined),
    now: detail === undefined ? "" : nowSentenceOf(detail),
    asks: ask.asks,
    act: ask.act,
    count: words.count,
    host: listed.host,
  };
}

// askOf is what an epic's need asks its owner: the text of its open question under Answer, or else the epic's blocker
// under Decide. An epic with no need asks nothing.
function askOf(
  need: Need | undefined,
  detail: EpicsGetResponse | undefined,
  blocker: string,
): { asks: string; act: string } {
  if (need === undefined) {
    return { asks: "", act: "" };
  }
  if (need.kind === "question") {
    return { asks: detail?.questions.find((question) => question.id === need.question)?.text ?? "", act: "Answer" };
  }
  return { asks: blocker, act: "Decide" };
}

// stagesOf draws the track's stages with the stage at current now, the stages before it passed, and the rest ahead.
// With no part now, the stage at current is ahead too: an epic whose phase the track does not name has its contract
// passed and nothing now.
function stagesOf(current: number, hasNow = true): TrackStage[] {
  return trackParts.map((_, index) =>
    index < current ? "done" : index === current && hasNow ? "now" : "ahead",
  );
}

// WorkCard draws one card of a project's page: its mark, slug and pill, its track, its now sentence, its ask with the
// button that answers it, and its foot: the host its epic runs on, inline, then its count with Open. The card, its act
// button and Open each call onOpen with the card's key.
export function WorkCard({ card, onOpen }: { card: CardModel; onOpen: (key: string) => void }): JSX.Element {
  const pillTone = card.tone === "attention" ? "waiting" : card.tone === "live" ? "working" : "idle";
  return (
    <div
      class={card.tone === "" ? "wcard" : `wcard ${card.tone}`}
      role="link"
      data-key={card.key}
      onClick={() => onOpen(card.key)}
    >
      <div class="top">
        {card.detail !== null && <EpicMark detail={card.detail} size={24} />}
        <span class="slug">{card.slug}</span>
        <span class={`end pill tone-${pillTone}`}>{card.state}</span>
      </div>
      <div class="mtrack" title="contract, planning, building, releasing, report">
        {card.track.map((stage) => (
          <i class={stage} />
        ))}
      </div>
      {card.now !== "" && <p class="now">{card.now}</p>}
      {card.asks !== "" && (
        <div class="asks">
          <Icon name="question" />
          <span>{card.asks}</span>
          <button type="button" class="btn primary act">
            {card.act}
          </button>
        </div>
      )}
      <div class="foot">
        <HostLabel name={card.host} />
        <span>{card.count}</span>
        <button type="button" class="link end">
          Open
        </button>
      </div>
    </div>
  );
}

// DesignLine is one contract of a design's card: the key its line opens, which is the tree's thing for the contract, or
// the design's own when the tree holds none, its name, its mark (an epic's detail, or null for the contract's document), its
// state in words with its tone, and when it starts in the design's order.
export interface DesignLine {
  key: string;
  name: string;
  mark: MarkDetail | null;
  words: string;
  tone: ChildTone;
  start: string;
}

// DesignWorkCardModel is a design's card on its project's page (round 8, section 4; D17, D18): the key the card opens, the
// design's short name, the card's tone, its state pill's words, what it is doing in a sentence, a line for each contract,
// what it asks of the owner ("" when nothing), and its foot: when it started and how many contracts it has.
export interface DesignWorkCardModel {
  key: string;
  name: string;
  tone: "attention" | "live" | "ok" | "";
  state: string;
  now: string;
  lines: DesignLine[];
  asks: string;
  foot: string;
}

// designWorkCardOf reads the card of a design in the tree at now, in unix seconds. Its lines are its contracts in their start
// order; a contract whose epic the tree holds leads with the epic's rim, grey while the start order holds it, and the rest
// with the contract's document. The card asks in attention when the design asks something, is live while a contract is
// built or a step of its stage runs, and ok once every contract not set aside has released.
export function designWorkCardOf(node: DesignNode, now: number): DesignWorkCardModel {
  const design = node.design;
  const contracts = [...design.contracts].sort((left, right) => Number(left.position - right.position));
  const lines = contracts.map((contract): DesignLine => {
    const hung = node.hung.find((thing) => {
      const id = thing.kind === "epic" ? thing.listed.id : thing.contract.id;
      return id === contract.id || (contract.epic !== "" && id === contract.epic);
    });
    const epic = hung?.kind === "epic" && hung.contract?.state !== "proposed" ? hung : null;
    const held = epic !== null && orderWaitOf(design, contract.id) !== "";
    const state = childState(design, contract, epic?.listed.releaseTag ?? "");
    return {
      key: hung?.key ?? node.key,
      name: contract.id.slice(contract.id.lastIndexOf("/") + 1),
      mark: epic === null ? null : held ? unreachedMark(nodeMarkDetail(epic)) : nodeMarkDetail(epic),
      words: state.words,
      tone: state.tone,
      start: startWords(contract),
    };
  });
  const delivery = deliveryStage(design.state);
  const asks = designAsks(design, node.record);
  const open = contracts.filter((contract) => contract.state !== "set_aside");
  const live = lines.some((line) => line.tone === "live") || runningStepsOf(design.id, node.record).length > 0;
  const released = open.length > 0 && lines.every((line) => isReleasedWords(line.words) || line.words === "set aside");
  const accepted = open.length > 0 && open.every((contract) => contract.state === "accepted");
  const count = contracts.length === 1 ? "1 contract" : `${contracts.length} contracts`;
  return {
    key: node.key,
    name: designName(design.id),
    tone: delivery ? (delivery.tone === "bad" ? "" : delivery.tone) : asks !== "" ? "attention" : live ? "live" : released ? "ok" : "",
    state: designStateWords(design, node.record, now),
    now: designNowSentence(design, node.record),
    lines,
    asks,
    foot: [`started ${clock(design.created)}`, contracts.length === 0 ? "" : accepted ? `${count}, all accepted` : count]
      .filter((part) => part !== "")
      .join(" · "),
  };
}

// DesignWorkCard draws a design on its project's page as one card, never a card per contract (D17, D18; round 8, section 4). Its
// top is the design's tab, its mark and short name on the page's ground, with its state as a pill toned by the card's tone
// beside it; under the tab, on the same ground, is its page: what it is doing, then a line for each contract, led by its mark
// (the epic's rim once accepted, else the contract's document), with its name, its state in words toned as it stands, when it
// starts, and a chevron. Then what it asks of the owner with Open, and its foot: when it started and its contracts, with Open
// the design. The card, Open and Open the design each call onOpen with the design's key, and a line with its own key.
export function DesignWorkCard({ card, onOpen }: { card: DesignWorkCardModel; onOpen: (key: string) => void }): JSX.Element {
  const pillTone = card.tone === "attention" ? "waiting" : card.tone === "live" ? "working" : card.tone === "ok" ? "ok" : "idle";
  return (
    <div
      class={card.tone === "" ? "wcard dcard" : `wcard dcard ${card.tone}`}
      role="link"
      data-key={card.key}
      onClick={() => onOpen(card.key)}
    >
      <div class="dfile">
        <div class="top">
          <span class="dtab">
            <Icon name="design" mark="design-mark" />
            <span class="slug">{card.name}</span>
          </span>
          <span class={`end pill tone-${pillTone}`}>{card.state}</span>
        </div>
        {(card.now !== "" || card.lines.length > 0) && (
          <div class="dkids" aria-label={`what ${card.name} owns`}>
            {card.now !== "" && <p class="now">{card.now}</p>}
            {card.lines.map((line) => (
              <button
                key={line.name}
                type="button"
                class="dkid"
                data-key={line.key}
                onClick={(event) => {
                  event.stopPropagation();
                  onOpen(line.key);
                }}
              >
                {line.mark === null ? (
                  <span class="cmark" data-tone={line.tone}>
                    <Icon name="doc" />
                  </span>
                ) : (
                  <EpicMark detail={line.mark} size={24} />
                )}
                <span class="nm">{line.name}</span>
                <span class={`st is-${line.tone}`}>{line.words}</span>
                <span class="af">{line.start}</span>
                <Icon name="chevronRight" />
              </button>
            ))}
          </div>
        )}
      </div>
      {card.asks !== "" && (
        <div class="asks">
          <Icon name="question" />
          <span>{card.asks}</span>
          <button type="button" class="btn act">
            Open
          </button>
        </div>
      )}
      <div class="foot">
        <span>{card.foot}</span>
        <button type="button" class="link end">
          Open the design
        </button>
      </div>
    </div>
  );
}
