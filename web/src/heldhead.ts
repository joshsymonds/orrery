// The held head's words (round 8, D7, D11, D15): where a held design or contract stands, said as the pills on the second
// line of its card's or sheet's head, and the tones a contract's mark and a design's face take. The wireframe draws these
// per scenario (design.js designPills, contract.js contractPage, CSTATE and dotOf); here they are read from what the app
// holds: a design's listed contracts with their epics' phases, the design's record once it is read, and a contract's
// listed entry with its Get once that is read. A contract's stand, a step's end and a steelman pass's stand are read as
// the design page reads them (designwords.ts), so the head and the page never disagree.

import { create } from "@bufbuild/protobuf";

import { contractSlug } from "./contracts";
import {
  clockOf,
  deliveryStage,
  type NodeTone,
  openQuestionsOf,
  passStandOf,
  type PassStand,
  plural,
  researchStepsOf,
  type Stand,
  type StandKey,
  standOf,
  stepEndOf,
  verdictWords,
  waitingFindingsOf,
} from "./designwords";
import type { Contract, ContractsGetResponse } from "./gen/orrery/v1/contracts_pb";
import { type Design, type DesignContract, DesignContractSchema, type DesignsGetResponse, type DesignStage } from "./gen/orrery/v1/designs_pb";
import type { EpicsGetResponse } from "./gen/orrery/v1/epics_pb";
import { ageText } from "./inboxrow";
import { noticeClock } from "./noticewords";
import { blockerPillOf, statePillOf, type WordTone } from "./recordwords";

// HeldPill is one pill of a held head's second line: its words, and the tone its tint takes. quiet is the plain pill.
export interface HeldPill {
  text: string;
  tone: WordTone;
}

// noGets is the design page's map of Contracts.Get answers when none is read: a contract then stands by its listed state.
const noGets: ReadonlyMap<string, ContractsGetResponse> = new Map();

// pillTone is a design page tone as a pill's: its neutral tone is the plain pill.
function pillTone(tone: Stand["tone"]): WordTone {
  return tone === "" ? "quiet" : tone;
}

// DotTone is the tone of one dot of a design's face: one dot per contract, in the contract's colour (round 8, dotOf).
export type DotTone = "draft" | "quiet" | "attention" | "live" | "engine" | "ok";

// dotOfNode is a contract's dot from the tone of its node (round 8's dotOf): set aside, stopped or closed is a hollow dot,
// refused is attention, and every other tone is its own.
function dotOfNode(node: NodeTone): DotTone {
  switch (node) {
    case "draft":
    case "aside":
      return "draft";
    case "bad":
      return "attention";
    default:
      return node;
  }
}

// designDots are the dots of a design's face: one per contract, in position order, each in its contract's tone.
export function designDots(design: Design): DotTone[] {
  const delivery = deliveryStage(design.state);
  if (delivery) return [dotOfNode(delivery.tone)];
  return [...design.contracts]
    .sort((left, right) => Number(left.position - right.position))
    .map((contract) => dotOfNode(standOf(contract, design.contracts, noGets).node));
}

// ContractTone is the tint of a contract's doc mark: attention while it is proposed, live while it is revised, bad once
// the checks refused it, ok once accepted, and aside, at ink 4, once set aside (round 8's cmark2).
export type ContractTone = "attention" | "live" | "bad" | "ok" | "aside";

// HeldContract is a held contract as its design holds it, with every contract of that design; a contract proposed with no
// design is held alone.
export interface HeldContract {
  contract: DesignContract;
  contracts: readonly DesignContract[];
}

// standOfHeld is how a held contract stands, read as the design page reads it, with its Get when the record has read it. A
// contract no design holds stands by its listed state alone.
function standOfHeld(contract: Contract, get: ContractsGetResponse | null, held: HeldContract | undefined): Stand {
  const listed =
    held?.contract ?? create(DesignContractSchema, { id: contract.id, state: contract.state, position: 1n });
  const gets = get === null ? noGets : new Map([[contract.id, get]]);
  return standOf(listed, held?.contracts ?? [listed], gets);
}

// contractTone is the tint of a held contract's doc mark, as its stand's node reads.
export function contractTone(contract: Contract, get: ContractsGetResponse | null, held?: HeldContract): ContractTone {
  switch (standOfHeld(contract, get, held).node) {
    case "attention":
      return "attention";
    case "live":
      return "live";
    case "bad":
      return "bad";
    case "draft":
    case "aside":
      return "aside";
    default:
      return "ok";
  }
}

// acceptedForYou reports whether the newest change of a Get's contract to accepted was made by the conversation for the
// owner, under his delegation.
function acceptedForYou(get: ContractsGetResponse | null): boolean {
  const accepted = get?.states.filter((change) => change.state === "accepted").at(-1);
  return accepted?.maker?.kind === "conversation";
}

// movingStands are the stands of an epic said with "is": it is building, it is releasing.
const movingStands: readonly StandKey[] = ["building", "releasing"];

// contractPills are the pills of a held contract's head: one pill, its stand, its version and how long ago it last
// changed, as "proposed · v1 · 6m". An accepted contract says, in place of the age, where its epic stands ("accepted · v2 ·
// its epic is building"), and "accepted for you" when the conversation accepted it under his delegation. A proposal the
// checks refused says it was not proposed. held is the contract as its design holds it, with its epic's phase, when a
// design holds it. now is unix seconds.
export function contractPills(
  contract: Contract,
  get: ContractsGetResponse | null,
  held: HeldContract | undefined,
  now: number,
): HeldPill[] {
  const stand = standOfHeld(contract, get, held);
  if (stand.key === "refused") {
    return [{ text: `${stand.words} · not proposed`, tone: pillTone(stand.tone) }];
  }
  const version = contract.version > 0n ? [`v${contract.version}`] : [];
  if (contract.state === "accepted") {
    const epic = stand.key === "accepted" ? [] : [`its Change ${movingStands.includes(stand.key) ? "is " : ""}${stand.words}`];
    const words = [acceptedForYou(get) ? "accepted for you" : "accepted", ...version, ...epic];
    return [{ text: words.join(" · "), tone: "ok" }];
  }
  const age = ageText(Number(contract.changed), now);
  const words = [stand.words, ...version, ...(age === "" ? [] : [age])];
  return [{ text: words.join(" · "), tone: pillTone(stand.tone) }];
}

// nameOf is a design's contract by its short name.
function nameOf(contract: DesignContract): string {
  return contractSlug(contract.id);
}

// acceptedByConversation is the set of contract ids the conversation accepted for the owner, under any of a design's
// delegations.
function acceptedByConversation(get: DesignsGetResponse | null): ReadonlySet<string> {
  return new Set(
    (get?.delegations ?? []).flatMap((delegation) =>
      delegation.decisions.filter((decision) => decision.kind === "accept").map((decision) => decision.ref),
    ),
  );
}

// namedStands are the stands of an accepted contract's epic a design's pills name one by one, after its count of what
// released and what is building: what is releasing, what ended with gaps, what cannot start, and what stopped or closed.
const namedStands: readonly StandKey[] = ["releasing", "gaps", "blocked", "stopped", "closed"];

// contractsPills are the pills of a design that has contracts, read from them and their epics as the design page reads
// them. While any is proposed: how many are proposed when none is accepted, else how many are accepted and how many
// proposed. Once none is: released and the count when every accepted one has shipped, else how many released (or, with
// none released, accepted), then what is being built, and, by name, what is releasing or cannot go on. A contract set
// aside is named. The count is of every contract of the design, as the wireframe counts it. Those the conversation accepted
// for the owner are counted as accepted for him, in the engine's tone.
function contractsPills(design: Design, get: DesignsGetResponse | null): HeldPill[] {
  const all = design.contracts;
  const total = all.length;
  const stands = all.map((contract) => ({ contract, stand: standOf(contract, all, noGets) }));
  const proposed = all.filter((contract) => contract.state === "proposed");
  const accepted = all.filter((contract) => contract.state === "accepted");
  const aside = all.filter((contract) => contract.state === "set_aside");
  const forYou = accepted.filter((contract) => acceptedByConversation(get).has(contract.id)).length;
  const acceptedPill: HeldPill =
    forYou > 0
      ? { text: `${forYou} accepted for you`, tone: "engine" }
      : { text: `${accepted.length} of ${total} accepted`, tone: "ok" };
  const asidePills = aside.map((contract): HeldPill => ({ text: `${nameOf(contract)} set aside`, tone: "quiet" }));
  if (accepted.length === 0 && proposed.length === 0) {
    return [{ text: "set aside", tone: "quiet" }];
  }
  if (proposed.length > 0) {
    if (accepted.length === 0) {
      return [{ text: `${plural(proposed.length, "contract")} proposed`, tone: "attention" }, ...asidePills];
    }
    return [acceptedPill, { text: `${proposed.length} proposed`, tone: "attention" }, ...asidePills];
  }
  const released = stands.filter((entry) => entry.stand.key === "released").length;
  if (released === accepted.length) {
    return [{ text: `released · ${released} of ${total}`, tone: "ok" }, ...asidePills];
  }
  const pills: HeldPill[] = [released > 0 ? { text: `${released} of ${total} released`, tone: "ok" } : acceptedPill];
  const building = stands.filter((entry) => entry.stand.key === "building");
  if (building.length === 1) {
    pills.push({ text: `${nameOf(building[0].contract)} is building`, tone: "live" });
  } else if (building.length > 1) {
    pills.push({ text: `${building.length} building`, tone: "live" });
  }
  for (const { contract, stand } of stands) {
    if (namedStands.includes(stand.key)) {
      pills.push({
        text: `${nameOf(contract)} ${movingStands.includes(stand.key) ? "is " : ""}${stand.words}`,
        tone: pillTone(stand.tone),
      });
    }
  }
  return [...pills, ...asidePills];
}

// passName is what a steelman pass is called in its pill's lead: the steelman for discovery, closure for closure.
function passName(pass: "discovery" | "closure"): string {
  return pass === "closure" ? "closure" : "steelman";
}

// passPills are the pills of a steelman pass, as it stands (passStandOf). Running, it is the pass and its clock; running
// after a step of it failed or came back blocked, it is that end and "running again". Used, its verdict in words: ready, a
// revision under way, or, for a discovery that asks for decisions, his decision while findings wait on him and the
// revision once none does. Come back blocked, or ended with no return, it says so.
function passPills(pass: "discovery" | "closure", stand: PassStand, stage: DesignStage, now: number): HeldPill[] {
  const name = passName(pass);
  switch (stand.kind) {
    case "none":
      return [];
    case "running":
      if (stand.again === "") {
        return [{ text: `steelman: ${pass} · ${clockOf(stand.step, now)}`, tone: "live" }];
      }
      return [
        { text: stand.again === "blocked" ? `${name}: blocked` : `${name}: the step failed`, tone: "bad" },
        { text: "running again", tone: "live" },
      ];
    case "blocked":
      return [{ text: `${name}: blocked`, tone: "bad" }];
    case "failed":
      return [{ text: `${name}: the step failed`, tone: "bad" }];
    case "used":
      switch (stand.verdict) {
        case "READY":
          return [{ text: "steelman: ready", tone: "ok" }];
        case "REVISE":
          return [{ text: `revising after ${pass}`, tone: "live" }];
        case "NEEDS_DECISION":
          return waitingFindingsOf(stage).length > 0
            ? [{ text: `${name}: needs your decision`, tone: "attention" }]
            : [{ text: `revising after ${pass}`, tone: "live" }];
        default: {
          const words = verdictWords[stand.verdict];
          return [{ text: `${name}: ${words?.word ?? stand.verdict}`, tone: pillTone(words?.tone ?? "") }];
        }
      }
  }
}

// researchPills are the pills of a design's research: how long it has run while a scout is out, and how many scouts ended
// with no return, saying they were started again when a later scout asks the same question. A design whose research has
// not begun says when it started. created is when the design was made, in unix seconds.
function researchPills(stage: DesignStage, created: bigint, now: number): HeldPill[] {
  const research = researchStepsOf(stage);
  if (research.length === 0) {
    return [{ text: `started ${noticeClock(created)}`, tone: "live" }];
  }
  const pills: HeldPill[] = [];
  if (research.some((step) => stepEndOf(step) === "running")) {
    const first = research.reduce((earliest, step) => (step.created < earliest ? step.created : earliest), research[0].created);
    pills.push({ text: `research · ${ageText(Number(first), now)}`, tone: "live" });
  }
  const failed = research.filter((step) => stepEndOf(step) === "failed");
  if (failed.length > 0) {
    const again = failed.every((step) =>
      research.some((later) => later.kind === step.kind && later.subject === step.subject && later.created > step.created),
    );
    pills.push({ text: `${plural(failed.length, "step")} failed${again ? " · started again" : ""}`, tone: "bad" });
  }
  return pills;
}

// stagePills are the pills of a design that has no contracts yet, read from its record: what it is doing, then what it
// asks. What it is doing is its closure pass once it has one, else its discovery pass, else the drafting once an approach
// is chosen, else the approaches it compared, else its research. What it asks is
// its one open question by id, or how many are open.
function stagePills(design: Design, get: DesignsGetResponse, now: number): HeldPill[] {
  const stage = get.stage;
  if (stage === undefined) {
    return [];
  }
  const closure = passStandOf(stage, "closure");
  const discovery = passStandOf(stage, "discovery");
  let doing: HeldPill[];
  if (closure.kind !== "none") {
    doing = passPills("closure", closure, stage, now);
  } else if (discovery.kind !== "none") {
    doing = passPills("discovery", discovery, stage, now);
  } else if (get.choice !== undefined) {
    doing = [{ text: "drafting", tone: "live" }];
  } else if (get.approaches.length > 0) {
    doing = [{ text: `${plural(get.approaches.length, "approach", "approaches")} compared`, tone: "attention" }];
  } else {
    doing = researchPills(stage, design.created, now);
  }
  const open = openQuestionsOf(stage);
  const asks: HeldPill[] =
    open.length === 1
      ? [{ text: `Q${open[0].id} is open`, tone: "attention" }]
      : open.length > 1
        ? [{ text: `${open.length} questions for you`, tone: "attention" }]
        : [];
  return [...doing, ...asks];
}

// designPills are the pills of a held design's head, as the wireframe's designPills draws them: "decisions delegated", in
// the engine's tone, first while he has handed its decisions to the conversation and nothing is accepted for him yet;
// then, with contracts, where they and their epics stand, and without, what its stage is doing and what it asks. A
// design with no contracts whose record is not read yet says nothing. conversationEnded adds that its conversation has
// ended while a contract still waits on him (the design page leaves that to the head). now is unix seconds.
export function designPills(
  design: Design,
  get: DesignsGetResponse | null,
  now: number,
  conversationEnded: boolean,
): HeldPill[] {
  const delivery = deliveryStage(design.state);
  if (delivery) return [{ text: delivery.text, tone: delivery.tone }];
  const delegated: HeldPill[] =
    get !== null && get.delegations.length > 0 && acceptedByConversation(get).size === 0
      ? [{ text: "decisions delegated", tone: "engine" }]
      : [];
  if (design.contracts.length > 0) {
    const ended: HeldPill[] =
      conversationEnded && design.contracts.some((contract) => contract.state === "proposed")
        ? [{ text: "its conversation ended", tone: "quiet" }]
        : [];
    return [...delegated, ...contractsPills(design, get), ...ended];
  }
  return get === null ? [] : [...delegated, ...stagePills(design, get, now)];
}

// epicPills are the pills of a held epic's head, as the wireframe's epicState draws them: its state, and what blocks it
// when something does, each in the words and tone its page's title row gives them. now is unix seconds.
export function epicPills(detail: EpicsGetResponse, now: number): HeldPill[] {
  const state = statePillOf(detail, now);
  const blocker = blockerPillOf(detail, now);
  return [
    { text: state.word, tone: state.tone },
    ...(blocker === null ? [] : [{ text: blocker.word, tone: blocker.tone }]),
  ];
}
