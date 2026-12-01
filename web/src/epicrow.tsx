import type { JSX } from "preact";

import { contractLeftWords } from "./designrows";
import { EpicMark } from "./epicmark";
import { blockerLine } from "./epicpage";
import type { Contract } from "./gen/orrery/v1/contracts_pb";
import type { EpicsGetResponse } from "./gen/orrery/v1/epics_pb";
import { type EpicBlock, epicLine, type StepItem } from "./epics";
import { Icon, StateGlyph } from "./glyphs";
import type { HeldMove } from "./held";
import { HostLabel } from "./hostlabel";
import { heardWords, type HostSight, hostOffline } from "./hostreach";
import { epicNeeds } from "./needs";
import { Pips } from "./pips";
import { durationText } from "./phases";
import { blockerOf, trackPart } from "./status";
import type { EpicNode, Hung } from "./tree";

// The outcome an ended epic reads as shipped, the outcome of one that ended with requirements left unproven, and the
// contract state that waits to be read and accepted.
const releasedOutcome = "released";
const gapsOutcome = "ended_with_gaps";
const proposedState = "proposed";
// The state of a release step that did not pass.
const failedStep = "failed";

// MarkDetail is the detail an epic's mark reads: its requirements and its centre state, as Epics.Get gives them.
export type MarkDetail = Pick<EpicsGetResponse, "requirements" | "centre">;

// markDetailOf is the detail an epic's mark reads: the detail the epic holds, or else one with no requirements, whose
// centre is shipped or ended short when ended names how the epic ended, and none otherwise, which the mark draws as its
// planned ring.
export function markDetailOf(detail: EpicsGetResponse | undefined, ended: "" | "shipped" | "ended_short" = ""): MarkDetail {
  return detail ?? { requirements: [], centre: ended };
}

// unreachedMark is the mark of an epic its design's start order holds: the same requirements and centre, with no
// requirement reached, so its rim is grey until it starts.
export function unreachedMark(detail: MarkDetail): MarkDetail {
  return {
    requirements: detail.requirements.map((requirement) => ({ ...requirement, state: "not_reached" })),
    centre: detail.centre,
  };
}

// nodeMarkDetail is the detail an epic node's mark reads: its detail, or, with none, the mark of how it ended once it has
// ended (shipped or ended short), and the planned ring while it is live.
export function nodeMarkDetail(node: EpicNode): MarkDetail {
  if (node.listed.live) {
    return markDetailOf(node.block.epic.detail);
  }
  return markDetailOf(node.block.epic.detail, node.listed.outcome === releasedOutcome ? "shipped" : "ended_short");
}

// EpicRowWords is what a row says in words: its version (a contract's, at the end of its first line; empty for an epic),
// its count (an epic's, empty with no detail and for a contract), its state with the time it has been in that state, its
// blocker (empty when nothing blocks it), and the newest sentence the server gives its epic (empty when it has none).
export interface EpicRowWords {
  version: string;
  count: string;
  words: string;
  blocker: string;
  newest: string;
}

// contractOf is the contract a row draws as a contract: a contract item's own, or an epic's proposed contract. An epic
// whose contract is not proposed draws as an epic, and its contract is not drawn.
function contractOf(hung: Hung): Contract | null {
  if (hung.kind === "contract") {
    return hung.contract;
  }
  return hung.contract?.state === proposedState ? hung.contract : null;
}

// hungName is the name a hung thing's row draws: a contract's id past its repository, or an epic's slug.
export function hungName(hung: Hung): string {
  const contract = contractOf(hung);
  return contract !== null ? contract.id.slice(contract.id.indexOf("/") + 1) : hung.kind === "epic" ? hung.listed.slug : "";
}

// epicRowWords reads what a row says at now, in unix seconds, as round 8 draws it. A contract reads its version, then
// "contract", its state and its level of care, and, while it is proposed, what it leaves for its owner: its open decisions
// and the open questions of its design that concern it (questions, which only a design's row knows), or that it is ready to
// accept. An epic reads its state word with the time since its phase began and its count, its blocker, and its newest
// sentence.
export function epicRowWords(hung: Hung, now: number, questions = 0): EpicRowWords {
  const contract = contractOf(hung);
  if (contract !== null) {
    const care = contract.care === "" ? "" : `${contract.care} care`;
    return {
      version: `v${contract.version}`,
      count: "",
      words: ["contract", contractStateWord(contract.state), care].filter((part) => part !== "").join(" · "),
      blocker: contract.state === proposedState ? contractLeftWords(Number(contract.openDecisions), questions) : "",
      newest: "",
    };
  }
  if (hung.kind !== "epic") {
    throw new Error("a contract item always reads as a contract");
  }
  return epicWords(hung, now);
}

// contractStateWord is a contract's state as a row says it: set_aside reads "set aside".
function contractStateWord(state: string): string {
  return state === "set_aside" ? "set aside" : state;
}

// sinceText is the time since an epic's phase began, or a contract's change: "49 min" while the epic is live, and
// "49 min ago" once it has ended. Something with no time reads none, and a clock behind the server's stamp reads zero.
function sinceText(since: number, now: number, live: boolean): string {
  if (since <= 0) {
    return "";
  }
  const elapsed = durationText(Math.max(0, now - since));
  return live ? elapsed : `${elapsed} ago`;
}

// epicWords reads an epic's row: its count from its line, its state word with the time since its phase began, its
// blocker, and the newest sentence of its detail. An epic with no detail has no count, and one with no state word, such as
// a live one with no detail, reads no state.
export function epicWords(node: EpicNode, now: number): EpicRowWords {
  const item = node.block.epic;
  const listed = node.listed;
  const state = stateWordOf(node);
  const timed = state === "" ? "" : sinceText(item.phaseAt, now, listed.live);
  return {
    version: "",
    count: item.detail === undefined ? "" : epicLine(item, now).count,
    words: [state, timed].filter((part) => part !== "").join(" · "),
    blocker: blockerWords(node, now),
    newest: item.detail?.newest ?? "",
  };
}

// stateWordOf is an epic's state word: ended with gaps once its outcome says so, live or not; shipped or ended short once
// it has ended; paused by you or on a usage limit, then parked; and then its track part from its detail. An epic with no
// detail has none.
function stateWordOf(node: EpicNode): string {
  const listed = node.listed;
  if (listed.outcome === gapsOutcome) {
    return "ended with gaps";
  }
  if (!listed.live) {
    return listed.outcome === releasedOutcome ? "shipped" : "ended short";
  }
  if (listed.paused) {
    return listed.pauseSource === "limit" ? "paused on a usage limit" : "paused by you";
  }
  if (listed.parked !== "") {
    return "parked";
  }
  const detail = node.block.epic.detail;
  return detail === undefined ? "" : (trackPart(detail) ?? "");
}

// blockerWords is the first thing an epic waits on, as its row says it under the epic's name: a question with its wait,
// a failed release step with its reason, a park's reason, or any other need's text without the slug the row already
// draws. An ended epic waits on nothing.
function blockerWords(node: EpicNode, now: number): string {
  const detail = node.block.epic.detail;
  const details = new Map<string, EpicsGetResponse>();
  if (detail !== undefined) {
    details.set(node.listed.id, detail);
  }
  const first = epicNeeds([node.listed], details)[0];
  if (first === undefined) {
    return "";
  }
  if (first.kind === "question" && detail !== undefined) {
    return blockerLine(blockerOf(detail), now) ?? "";
  }
  const failed = detail?.releaseSteps.find((proof) => proof.state === failedStep);
  if (first.kind === "release" && failed !== undefined) {
    return `Release step ${failed.position} failed: ${failed.reason}`;
  }
  if (first.kind === "park" && detail !== undefined) {
    return detail.parked;
  }
  const named = `${node.listed.slug}: `;
  return first.text.startsWith(named) ? first.text.slice(named.length) : first.text;
}

// stepState is the glyph state of a running step: limited, held, or working.
function stepState(step: StepItem): string {
  if (step.step.limited) {
    return "limited";
  }
  return step.held ? "held" : "working";
}

// EpicRow draws a row of the inbox tree as round 8 draws it: an epic hung under its conversation, with its running steps
// under it, or a contract hung there, with the contract's mark. An epic's row draws its EpicMark at 32, from the epic's
// detail, or, with none, the mark of how it ended. Its name, version, words, blocker and newest sentence are
// epicRowWords'. The row's first line is the name, with a contract's version at its end, so the name has the row's width;
// its second the epic's host, inline, then the words; and its third the blocker, else the newest sentence in quiet ink.
// The host is drawn only when it is not cardHost, the host its project's card already names (hosts-web R1: once on a card
// heading, inline elsewhere). An epic whose host the page judges offline at now draws its host, the dashed glyph and, in
// place of its words, the words that say when the host was last heard. An epic's row draws each running step, with its
// host under it when that is not cardHost, then a line for the steps past the shown ones and the block's tail. A step
// whose host is offline draws the dashed glyph and the same words in place of its state. A press on the row calls
// onSelect with its key, and a press on a step with the step's key. currentStep is the key of the step the cursor is on.
// held is whether this row's thing is
// the one held open, which the row marks open, and move is the motion of the change that holds it, which a held row
// carries as data-move. The row draws no command.
// Under a design (round 8, section 4) a row reads two things more of its design. orderWait is what the design's start order
// holds its epic for, "waits for office-alerts and pilot-push" or "cannot start: pilot-push ended with gaps", which the
// row's second line says in place of its state, its time and its count; the row is marked ordered, and its mark draws the
// requirements none of which is reached yet. questions is how many of its design's open questions concern its contract,
// which its blocker names with its decisions.
export function EpicRow({
  hung,
  now,
  current,
  currentStep,
  cardHost,
  held = false,
  move = "",
  orderWait = "",
  questions = 0,
  onSelect,
}: {
  hung: Hung;
  now: number;
  current: boolean;
  currentStep?: string;
  // cardHost is the host the row's project card names; absent, every host is drawn.
  cardHost?: string;
  held?: boolean;
  move?: HeldMove;
  orderWait?: string;
  questions?: number;
  onSelect: (key: string) => void;
}): JSX.Element {
  const words = epicRowWords(hung, now, questions);
  const contract = contractOf(hung);
  const epic = hung.kind === "epic" && contract === null ? hung : null;
  const ended = hung.kind === "epic" && !hung.listed.live;
  const host = hung.kind === "epic" ? hung.listed.host : "";
  const sight = hung.kind === "epic" ? hung.sight : undefined;
  const entry = sight?.get(host);
  const down = hostOffline(entry, now);
  const shownHost = down || host !== cardHost ? host : "";
  const ordered = epic !== null && orderWait !== "";
  const line = ordered ? orderWait : [words.words, words.count].filter((part) => part !== "").join(" · ");
  const name = hungName(hung);
  const classes = ["row", "epic"];
  if (contract !== null) classes.push("contract");
  if (contract?.state === proposedState) classes.push("waits");
  if (ordered) classes.push("ordered");
  if (ended) classes.push("ended");
  if (current) classes.push("cur");
  return (
    <>
      <div
        class={classes.join(" ")}
        role="link"
        data-key={hung.key}
        data-held={held ? "open" : undefined}
        data-move={held && move !== "" ? move : undefined}
        aria-current={current ? "true" : undefined}
        onClick={() => onSelect(hung.key)}
      >
        {contract !== null ? (
          <span class="cmark">
            <Icon name="doc" />
          </span>
        ) : (
          epic !== null && <EpicMark detail={ordered ? unreachedMark(nodeMarkDetail(epic)) : nodeMarkDetail(epic)} size={32} />
        )}
        <span class="title">{name}</span>
        {words.version !== "" && <span class="age">{words.version}</span>}
        <span class="l2">
          <HostLabel name={shownHost} />
          {down ? (
            <>
              {" · "}
              <StateGlyph state="unreachable" />
              <span class="unreach">{heardWords(entry, now)}</span>
            </>
          ) : (
            <>
              {shownHost !== "" && line !== "" && " · "}
              {line}
            </>
          )}
        </span>
        {words.blocker !== "" ? (
          <span class="l3">
            <Icon name="question" />
            {words.blocker}
          </span>
        ) : (
          words.newest !== "" && <span class="l3 newest">{words.newest}</span>
        )}
      </div>
      {epic !== null && (
        <EpicSteps block={epic.block} sight={sight} now={now} cardHost={cardHost} currentStep={currentStep} onSelect={onSelect} />
      )}
    </>
  );
}

// EpicSteps draws a block's running steps, each on a row of its own, and the line for the steps past the shown ones and
// the block's tail. A step whose host the page judges offline at now draws the dashed glyph and the words that say when
// that host was last heard, in place of its state.
function EpicSteps({
  block,
  sight,
  now,
  cardHost,
  currentStep,
  onSelect,
}: {
  block: EpicBlock;
  sight: HostSight | undefined;
  now: number;
  cardHost: string | undefined;
  currentStep?: string;
  onSelect: (key: string) => void;
}): JSX.Element {
  const rest = [block.more > 0 ? `${block.more} more` : "", block.tail].filter((part) => part !== "");
  return (
    <>
      {block.steps.map((step) => {
        const entry = sight?.get(step.step.host);
        const down = hostOffline(entry, now);
        const state = down ? "unreachable" : stepState(step);
        const current = currentStep === step.key;
        const classes = ["row", "step"];
        if (state === "held") classes.push("held");
        if (current) classes.push("cur");
        return (
          <div
            class={classes.join(" ")}
            role="link"
            data-key={step.key}
            aria-current={current ? "true" : undefined}
            onClick={() => onSelect(step.key)}
          >
            <StateGlyph state={state} />
            <span class="label">{step.label}</span>
            {step.step.task !== "" && <Pips cells={step.pips} />}
            {down ? <span class="doing unreach">{heardWords(entry, now)}</span> : <span class="doing">{step.doing}</span>}
            {step.step.host !== "" && (down || step.step.host !== cardHost) && (
              <span class="l2 host-line">
                <HostLabel name={step.step.host} />
              </span>
            )}
          </div>
        );
      })}
      {rest.length > 0 && <div class="fold-line">{rest.join(" · ")}</div>}
    </>
  );
}
