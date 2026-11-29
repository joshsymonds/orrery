// The held head's words (round 8, D7, D11, D15): where a held design or contract stands, said as the pills on the second
// line of its card's or sheet's head, and the tones a contract's mark and a design's face take. The wireframe draws these
// per scenario (design.js designPills, contract.js contractPage, CSTATE and dotOf); here they are read from what the app
// holds: a design's listed contracts with their epics' phases, the design's record once it is read, and a contract's
// listed entry with its Get once that is read.

import { contractSlug } from "./contracts";
import { elapsed } from "./dockwords";
import type { Contract, ContractsGetResponse } from "./gen/orrery/v1/contracts_pb";
import type { Design, DesignContract, DesignsGetResponse, DesignStep } from "./gen/orrery/v1/designs_pb";
import type { EpicsGetResponse } from "./gen/orrery/v1/epics_pb";
import { ageText } from "./inboxrow";
import { noticeClock } from "./noticewords";
import { blockerPillOf, statePillOf, type WordTone } from "./recordwords";

// HeldPill is one pill of a held head's second line: its words, and the tone its tint takes. quiet is the plain pill.
export interface HeldPill {
  text: string;
  tone: WordTone;
}

// EpicStand is where a contract's epic stands, read from its phase: none while the contract has no epic; waiting while it
// is held for the contracts it starts after, and blocked when one of those will not ship; building from its acceptance
// until it is clean; ready once clean, when it waits for its release; releasing; released once shipped; gaps when it ended
// with gaps; stopped; and closed when it ended without shipping in any other way.
export type EpicStand =
  | "none"
  | "waiting"
  | "blocked"
  | "building"
  | "ready"
  | "releasing"
  | "released"
  | "gaps"
  | "stopped"
  | "closed";

// shippedPhases are the phases an epic ends in having shipped, and lostPhases those it ends in without shipping, as
// internal/store/designstate.go reads them.
const shippedPhases: readonly string[] = ["released", "done", "closed_shipped"];
const lostPhases: readonly string[] = ["closed_superseded", "closed_abandoned", "ended_with_gaps"];

// epicStandOf is where the epic of contract stands, among the contracts of its design. A held epic is blocked when a
// contract it starts after is set aside or has an epic that ended without shipping.
export function epicStandOf(contract: DesignContract, contracts: readonly DesignContract[]): EpicStand {
  const phase = contract.epicPhase;
  if (phase === "") {
    return "none";
  }
  if (phase === "held") {
    const lost = contract.after.some((id) => {
      const before = contracts.find((candidate) => candidate.id === id);
      return before !== undefined && (before.state === "set_aside" || lostPhases.includes(before.epicPhase));
    });
    return lost ? "blocked" : "waiting";
  }
  if (shippedPhases.includes(phase)) {
    return "released";
  }
  switch (phase) {
    case "clean":
      return "ready";
    case "releasing":
      return "releasing";
    case "ended_with_gaps":
      return "gaps";
    case "stopped":
      return "stopped";
    case "closed_superseded":
    case "closed_abandoned":
    case "met_at_base":
      return "closed";
    default:
      return "building";
  }
}

// epicStandWords are the words and tone each stand of an epic is said in (round 8's CSTATE for an epic).
const epicStandWords: Record<Exclude<EpicStand, "none">, HeldPill> = {
  waiting: { text: "waits its turn", tone: "quiet" },
  blocked: { text: "cannot start", tone: "attention" },
  building: { text: "building", tone: "live" },
  ready: { text: "ready to release", tone: "quiet" },
  releasing: { text: "releasing", tone: "engine" },
  released: { text: "released", tone: "ok" },
  gaps: { text: "ended with gaps", tone: "attention" },
  stopped: { text: "stopped", tone: "quiet" },
  closed: { text: "closed", tone: "quiet" },
};

// DotTone is the tone of one dot of a design's face: one dot per contract, in the contract's colour (round 8, dotOf).
export type DotTone = "draft" | "quiet" | "attention" | "live" | "engine" | "ok";

// dotOf is the dot of one of a design's contracts: its epic's stand once it has an epic, else its own state. A proposed
// contract and an epic that waits on the owner are attention, one being built live, one releasing engine, one accepted or
// released ok, one waiting its turn quiet, and one set aside, stopped or closed a hollow dot.
export function dotOf(contract: DesignContract, contracts: readonly DesignContract[]): DotTone {
  switch (epicStandOf(contract, contracts)) {
    case "waiting":
    case "ready":
      return "quiet";
    case "blocked":
    case "gaps":
      return "attention";
    case "building":
      return "live";
    case "releasing":
      return "engine";
    case "released":
      return "ok";
    case "stopped":
    case "closed":
      return "draft";
    case "none":
      break;
  }
  switch (contract.state) {
    case "proposed":
      return "attention";
    case "accepted":
      return "ok";
    case "set_aside":
      return "draft";
    default:
      return "quiet";
  }
}

// designDots are the dots of a design's face: one per contract, in position order.
export function designDots(design: Design): DotTone[] {
  return [...design.contracts]
    .sort((left, right) => Number(left.position - right.position))
    .map((contract) => dotOf(contract, design.contracts));
}

// ContractTone is the tint of a contract's doc mark: attention while it is proposed, live while it is revised, bad once
// the checks refused it, ok once accepted, and aside, at ink 4, once set aside (round 8's cmark2).
export type ContractTone = "attention" | "live" | "bad" | "ok" | "aside";

// ContractStand is where a contract stands as its head says it: its listed state, and, once its Get is read, whether a
// working copy is being written past its newest version, whether the checks refused its newest proposal, and whether
// nothing is left for the owner to settle.
type ContractStand = "proposed" | "ready" | "revising" | "refused" | "accepted" | "aside";

// newestVersionOf is the number of the newest version a Get holds, or 0 when it holds none.
function newestVersionOf(get: ContractsGetResponse): bigint {
  return get.versions.reduce((newest, version) => (version.version > newest ? version.version : newest), 0n);
}

// contractStandOf is where contract stands, with its Get when it has been read. A working copy numbered past the newest
// version is a revision under way; a refusal of a version past the newest is a proposal the checks refused; a proposed
// contract with nothing left in its Get and no open decision is ready.
function contractStandOf(contract: Contract, get: ContractsGetResponse | null): ContractStand {
  if (contract.state === "accepted") {
    return "accepted";
  }
  if (contract.state === "set_aside") {
    return "aside";
  }
  if (get !== null) {
    const newest = newestVersionOf(get);
    if (get.refusals.some((refusal) => refusal.version > newest)) {
      return "refused";
    }
    if (get.working !== undefined && get.working.version > newest) {
      return "revising";
    }
    if (get.left.length === 0 && contract.openDecisions === 0n) {
      return "ready";
    }
  }
  return "proposed";
}

// contractTone is the tint of a contract's doc mark, as its stand reads.
export function contractTone(contract: Contract, get: ContractsGetResponse | null): ContractTone {
  switch (contractStandOf(contract, get)) {
    case "proposed":
    case "ready":
      return "attention";
    case "revising":
      return "live";
    case "refused":
      return "bad";
    case "accepted":
      return "ok";
    case "aside":
      return "aside";
  }
}

// contractStandWords are the words and tone each stand of a contract leads its pill with (round 8's CSTATE).
const contractStandWords: Record<ContractStand, HeldPill> = {
  proposed: { text: "proposed", tone: "attention" },
  ready: { text: "proposed · nothing left", tone: "attention" },
  revising: { text: "being revised", tone: "live" },
  refused: { text: "refused by the checks", tone: "bad" },
  accepted: { text: "accepted", tone: "ok" },
  aside: { text: "set aside", tone: "quiet" },
};

// acceptedForYou reports whether the newest change of a Get's contract to accepted was made by the conversation for the
// owner, under his delegation.
function acceptedForYou(get: ContractsGetResponse | null): boolean {
  const accepted = get?.states.filter((change) => change.state === "accepted").at(-1);
  return accepted?.maker?.kind === "conversation";
}

// contractPills are the pills of a held contract's head: one pill, its stand, its version and how long ago it last
// changed, as "proposed · v1 · 6m". An accepted contract says, in place of the age, where its epic stands ("accepted · v2 ·
// its epic is building"), and "accepted for you" when the conversation accepted it under his delegation. A proposal the
// checks refused says it was not proposed. epic is the contract as its design holds it, with its epic's phase, when a
// design holds it. now is unix seconds.
export function contractPills(
  contract: Contract,
  get: ContractsGetResponse | null,
  epic: { contract: DesignContract; contracts: readonly DesignContract[] } | undefined,
  now: number,
): HeldPill[] {
  const stand = contractStandOf(contract, get);
  const lead = contractStandWords[stand];
  if (stand === "refused") {
    return [{ text: `${lead.text} · not proposed`, tone: lead.tone }];
  }
  const words = [stand === "accepted" && acceptedForYou(get) ? "accepted for you" : lead.text];
  if (contract.version > 0n) {
    words.push(`v${contract.version}`);
  }
  if (stand === "accepted") {
    const epicStand = epic === undefined ? "none" : epicStandOf(epic.contract, epic.contracts);
    if (epicStand !== "none") {
      words.push(`its epic ${epicStand === "building" || epicStand === "releasing" ? "is " : ""}${epicStandWords[epicStand].text}`);
    }
  } else {
    const age = ageText(Number(contract.changed), now);
    if (age !== "") {
      words.push(age);
    }
  }
  return [{ text: words.join(" · "), tone: lead.tone }];
}

// plural is count and its noun, the noun taking an s past one.
function plural(count: number, noun: string): string {
  return `${count} ${noun}${count === 1 ? "" : "s"}`;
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

// contractsPills are the pills of a design that has contracts, read from them and their epics. While any is proposed: how
// many are proposed when none is accepted, else how many are accepted and how many proposed. Once none is: released and
// the count when every one not set aside has shipped, else how many released (or, with none released, accepted), then
// what is being built, released, or cannot go on, by name. A contract set aside is named. The count is of every contract
// of the design, as the wireframe counts it. Those the conversation accepted for the owner are counted as accepted for
// him, in the engine's tone.
function contractsPills(design: Design, get: DesignsGetResponse | null): HeldPill[] {
  const all = design.contracts;
  const total = all.length;
  const stands = all.map((contract) => ({ contract, stand: epicStandOf(contract, all) }));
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
  const released = stands.filter((entry) => entry.stand === "released").length;
  if (released === accepted.length) {
    return [{ text: `released · ${released} of ${total}`, tone: "ok" }, ...asidePills];
  }
  const pills: HeldPill[] = [released > 0 ? { text: `${released} of ${total} released`, tone: "ok" } : acceptedPill];
  const building = stands.filter((entry) => entry.stand === "building");
  if (building.length === 1) {
    pills.push({ text: `${nameOf(building[0].contract)} is building`, tone: "live" });
  } else if (building.length > 1) {
    pills.push({ text: `${building.length} building`, tone: "live" });
  }
  for (const { contract, stand } of stands) {
    switch (stand) {
      case "ready":
      case "releasing":
      case "gaps":
      case "blocked":
      case "stopped": {
        const words = epicStandWords[stand];
        pills.push({ text: `${nameOf(contract)} ${stand === "releasing" ? "is " : ""}${words.text}`, tone: words.tone });
        break;
      }
      default:
        break;
    }
  }
  return [...pills, ...asidePills];
}

// steelmanKinds are the kinds of a design's steelman steps: its discovery pass and its closure pass.
const steelmanKinds: readonly string[] = ["discovery", "closure"];

// researchKinds are the kinds of a design's research steps: a scout's question and a reproduction.
const researchKinds: readonly string[] = ["research", "reproduce"];

// running is the status of a step that has not ended. A step that ended with no return carries no status, which reads as
// failed; a scout that came back blocked carries blocked.
const running = "running";

// stepFailed reports whether a step ended with no return: it failed, or was stopped before it returned.
function stepFailed(step: DesignStep): boolean {
  return step.status === "";
}

// passName is what a steelman pass is called in its pill's lead: the steelman for discovery, closure for closure.
function passName(step: DesignStep): string {
  return step.kind === "closure" ? "closure" : "steelman";
}

// passPills are the pills of a design's newest steelman step, step, after the steps that came before. Running, it is the
// pass and its clock; running after the same pass failed or came back blocked, it is that end and "running again". Once
// returned, its verdict in words; a discovery that asks for decisions while findings are open needs his decision, and
// with none open the drafts are being revised. A pass that ended with no return failed.
function passPills(step: DesignStep, before: readonly DesignStep[], openFindings: number, now: number): HeldPill[] {
  if (step.status === running) {
    const earlier = before.filter((candidate) => candidate.kind === step.kind).at(-1);
    if (earlier !== undefined && (stepFailed(earlier) || earlier.verdict === "BLOCKED")) {
      return [...passPills(earlier, [], openFindings, now), { text: "running again", tone: "live" }];
    }
    return [{ text: `steelman: ${step.kind} · ${elapsed(now - Number(step.created))}`, tone: "live" }];
  }
  const name = passName(step);
  if (stepFailed(step)) {
    return [{ text: `${name}: the step failed`, tone: "bad" }];
  }
  switch (step.verdict) {
    case "READY":
      return [{ text: "steelman: ready", tone: "ok" }];
    case "BLOCKED":
      return [{ text: `${name}: blocked`, tone: "bad" }];
    case "STILL_OPEN":
      return [{ text: "closure: still open", tone: "quiet" }];
    case "CHANGE_INDUCED_CONCERN":
      return [{ text: "closure: a change raised a concern", tone: "quiet" }];
    case "NEEDS_DECISION":
      return openFindings > 0
        ? [{ text: `${name}: needs your decision`, tone: "attention" }]
        : [{ text: `revising after ${step.kind}`, tone: "live" }];
    default:
      return [{ text: `revising after ${step.kind}`, tone: "live" }];
  }
}

// researchPills are the pills of a design's research: how long it has run while a scout is out, and how many scouts ended
// with no return, saying they were started again when a later scout asks the same question. A design whose research has
// not begun says when it started. created is when the design was made, in unix seconds.
function researchPills(steps: readonly DesignStep[], created: bigint, now: number): HeldPill[] {
  const research = steps.filter((step) => researchKinds.includes(step.kind));
  if (research.length === 0) {
    return [{ text: `started ${noticeClock(created)}`, tone: "live" }];
  }
  const pills: HeldPill[] = [];
  if (research.some((step) => step.status === running)) {
    const first = research.reduce((earliest, step) => (step.created < earliest ? step.created : earliest), research[0].created);
    pills.push({ text: `research · ${ageText(Number(first), now)}`, tone: "live" });
  }
  const failed = research.filter(stepFailed);
  if (failed.length > 0) {
    const again = failed.every((step) =>
      research.some((later) => later.subject === step.subject && later.created > step.created),
    );
    pills.push({ text: `${plural(failed.length, "step")} failed${again ? " · started again" : ""}`, tone: "bad" });
  }
  return pills;
}

// stagePills are the pills of a design that has no contracts yet, read from its record: what it is doing, then what it
// asks. What it is doing is its newest steelman pass, else a closure the conversation skipped, else the drafting once an
// approach is chosen, else the approaches it compared, else its research. What it asks is its one open question by id, or
// how many are open.
function stagePills(design: Design, get: DesignsGetResponse, now: number): HeldPill[] {
  const stage = get.stage;
  const steps = stage?.steps ?? [];
  const passes = steps.filter((step) => steelmanKinds.includes(step.kind));
  const openFindings = (stage?.ledger ?? []).filter((item) => item.disposition === "open").length;
  const newestPass = passes.at(-1);
  let doing: HeldPill[];
  if (stage?.closureSkipped === true && !passes.some((step) => step.kind === "closure")) {
    doing = [{ text: "closure: skipped", tone: "quiet" }];
  } else if (newestPass !== undefined) {
    doing = passPills(newestPass, passes.slice(0, -1), openFindings, now);
  } else if (get.choice !== undefined) {
    doing = [{ text: "drafting", tone: "live" }];
  } else if (get.approaches.length > 0) {
    const count = get.approaches.length;
    doing = [{ text: `${count} ${count === 1 ? "approach" : "approaches"} compared`, tone: "attention" }];
  } else {
    doing = researchPills(steps, design.created, now);
  }
  const open = (stage?.questions ?? []).filter((question) => question.answer === "");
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
// ended while a contract still waits on him. now is unix seconds.
export function designPills(
  design: Design,
  get: DesignsGetResponse | null,
  now: number,
  conversationEnded: boolean,
): HeldPill[] {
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
