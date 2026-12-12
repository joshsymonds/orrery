import { contractSlug } from "./contracts";
import { deliveryStage, listWords, openQuestionsOf, plural } from "./designwords";
import { ago } from "./dockwords";
import type { Design, DesignContract, DesignQuestion, DesignsGetResponse, DesignStep } from "./gen/orrery/v1/designs_pb";
import { releasedWordsOf } from "./recordwords";

// The words a design and the things it owns read in the inbox's tree, its rail and its project's page (round 8, section 4),
// read from the design as Designs.List gives it and, when the app holds it, the design's record from Designs.Get. The
// design page's words, which these share their counting and listing with, are designwords.ts's.

// The state a design's contract waits in to be read and accepted, and the one it was set aside in.
const proposedState = "proposed";
const setAsideState = "set_aside";
// The phase of an epic that waits on its design's start order: the contracts it starts after have not all shipped.
const heldPhase = "held";
// The phases an epic ends in having shipped, as the server's DesignState reads them.
const shippedPhases: ReadonlySet<string> = new Set(["released", "done", "closed_shipped"]);
// The phases an epic ends in without shipping, each with the words that say so after the contract's name.
const lostPhaseWords: ReadonlyMap<string, string> = new Map([
  ["ended_with_gaps", "ended with gaps"],
  ["closed_superseded", "was superseded"],
  ["closed_abandoned", "was abandoned"],
]);
// The status a step of a design's stage has until it ends.
const runningStatus = "running";
// The kinds of a steelman's pass, whose step reads as the steelman's.
const passKinds: ReadonlySet<string> = new Set(["discovery", "closure"]);
// The word each kind of step goes by in a running line: a research step is a scout, and a pass is the steelman's.
const stepWho: Readonly<Record<string, string>> = {
  research: "scout",
  reproduce: "reproduce",
  discovery: "steelman",
  closure: "steelman",
};

// shippedPhase says whether an epic's phase is one it ends in having shipped.
export function shippedPhase(phase: string): boolean {
  return shippedPhases.has(phase);
}

// recordQuestionsOf is the questions a design's record asks that are still open, oldest first, as the design page reads
// them. A record not held, or one with no stage, asks none.
export function recordQuestionsOf(record: DesignsGetResponse | undefined): DesignQuestion[] {
  return record?.stage === undefined ? [] : openQuestionsOf(record.stage);
}

// RunningStep is a step of a design's stage that is running: a research scout, a reproduction, or a pass of the steelman.
// key is its key in the tree and on the rail, running:<id>; id is the step's id, which is also the id of the background
// task its conversation's stream reports for it; who is the word it goes by; what is what it looks into, a pass led by its
// kind; started is when it started, in unix seconds; and design is the id of the design it runs for.
export interface RunningStep {
  key: string;
  id: string;
  who: string;
  what: string;
  started: number;
  design: string;
}

// stepSubject is what a step of a design's stage looks into, in full: a research step's question and a reproduction's
// command. A pass of the steelman has its design's id as its subject, which the design's block, card and page already name,
// so it looks into nothing more ("").
export function stepSubject(step: DesignStep, design: string): string {
  return step.subject === design ? "" : step.subject;
}

// stepWords is who a step of a design goes by and what it is for: a research step is a scout looking into the first line of
// its question, a reproduction runs the first line of its command, and a pass of the steelman reads as its kind,
// "discovery" or "closure", with the first line of its subject after a middot when the subject is not its design. A kind it
// does not name goes by its own name.
export function stepWords(step: DesignStep, design: string): { who: string; what: string } {
  const [line] = stepSubject(step, design).split("\n");
  return {
    who: stepWho[step.kind] ?? step.kind,
    what: passKinds.has(step.kind) ? [step.kind, line].filter((part) => part !== "").join(" · ") : line,
  };
}

// runningStepsOf is the steps of a design's record that are running, in the order they started. A record not held runs
// none.
export function runningStepsOf(design: string, record: DesignsGetResponse | undefined): RunningStep[] {
  const steps = record?.stage?.steps ?? [];
  return steps
    .filter((step) => step.status === runningStatus)
    .sort((left, right) => Number(left.created - right.created))
    .map((step) => runningStepOf(design, step));
}

// runningStepOf is one running step of a design as a line and a row draw it.
function runningStepOf(design: string, step: DesignStep): RunningStep {
  const words = stepWords(step, design);
  return { key: `running:${step.step}`, id: step.step, who: words.who, what: words.what, started: Number(step.created), design };
}

// stepOfRecords finds the step with the id among the records held, with the design it belongs to, or null when no record
// holds it.
export function stepOfRecords(
  records: ReadonlyMap<string, { get: DesignsGetResponse | null }>,
  id: string,
): { design: string; step: DesignStep } | null {
  for (const [design, record] of records) {
    const step = record.get?.stage?.steps.find((candidate) => candidate.step === id);
    if (step !== undefined) {
      return { design, step };
    }
  }
  return null;
}

// contractsAsk is what a design's proposed contracts ask of the owner, "" when none is proposed: each of them, when every
// contract not set aside is proposed, and else how many.
function contractsAsk(contracts: readonly DesignContract[]): string {
  const open = contracts.filter((contract) => contract.state !== setAsideState).length;
  const proposed = contracts.filter((contract) => contract.state === proposedState).length;
  if (proposed === 0) {
    return "";
  }
  if (proposed === open) {
    return open === 1 ? "its contract has something for you" : "each contract has something for you";
  }
  return proposed === 1 ? "1 contract has something for you" : `${proposed} contracts have something for you`;
}

// designAsks is what a design that owns contracts or epics asks of the owner, under its summary: its open questions, then
// what its proposed contracts ask, joined by middots. It is "" when it asks nothing.
export function designAsks(design: Design, record: DesignsGetResponse | undefined): string {
  const delivery = deliveryStage(design.state);
  if (delivery) return delivery.tone === "attention" ? delivery.text : "";
  const questions = recordQuestionsOf(record).length;
  return [questions === 0 ? "" : `${plural(questions, "question")} open`, contractsAsk(design.contracts)]
    .filter((part) => part !== "")
    .join(" · ");
}

// StatePart is one part of a design's state line: its words, and whether it asks something of the owner, which draws in
// attention.
export interface StatePart {
  text: string;
  asks: boolean;
}

// ownsNothingState is where a design that owns no contract or epic stands, as its state line says it: researching while a
// scout or a reproduction runs, the steelman's pass while one runs, and how many questions it has for the owner; with none
// of these, when it started, as "started just now" or "started 5m ago". now is the clock, in unix seconds.
export function ownsNothingState(design: Design, record: DesignsGetResponse | undefined, now: number): StatePart[] {
  const parts: StatePart[] = [];
  const running = (record?.stage?.steps ?? []).filter((step) => step.status === runningStatus);
  if (running.some((step) => !passKinds.has(step.kind))) {
    parts.push({ text: "researching", asks: false });
  }
  for (const kind of ["discovery", "closure"]) {
    if (running.some((step) => step.kind === kind)) {
      parts.push({ text: `steelman: ${kind} running`, asks: false });
    }
  }
  const questions = recordQuestionsOf(record).length;
  if (questions > 0) {
    parts.push({ text: `${plural(questions, "question")} for you`, asks: true });
  }
  if (parts.length === 0) {
    parts.push({ text: `started ${ago(Number(design.created), now)}`, asks: false });
  }
  return parts;
}

// designContractOf is the contract of a design that a thing in the tree is: the contract whose id is the thing's id, or
// whose epic is. It is undefined when the design holds no such contract.
export function designContractOf(design: Design, id: string): DesignContract | undefined {
  return design.contracts.find((contract) => contract.id === id || (contract.epic !== "" && contract.epic === id));
}

// orderWaitOf is what an epic of a design waits on while its design's start order holds it, or "" when the order does not
// hold it. An epic whose contract starts after one that was set aside, or whose epic ended without shipping, cannot start:
// "cannot start: pilot-push ended with gaps". Otherwise it waits for the contracts it starts after that have not shipped,
// and for the drafts among them, which the design's contracts do not hold and which have no epic to ship: "waits for
// office-alerts and pilot-push", or, with each of them shipped, "waits its turn".
export function orderWaitOf(design: Design, id: string): string {
  const contract = designContractOf(design, id);
  if (contract === undefined || contract.epicPhase !== heldPhase) {
    return "";
  }
  const before = contract.after
    .map((after) => design.contracts.find((candidate) => candidate.id === after))
    .filter((candidate): candidate is DesignContract => candidate !== undefined);
  const lost = before.find((candidate) => candidate.state === setAsideState || lostPhaseWords.has(candidate.epicPhase));
  if (lost !== undefined) {
    const why = lost.state === setAsideState ? "was set aside" : lostPhaseWords.get(lost.epicPhase);
    return `cannot start: ${contractSlug(lost.id)} ${why}`;
  }
  const pending = contract.after.filter((after) => {
    const candidate = design.contracts.find((other) => other.id === after);
    return candidate === undefined || !shippedPhases.has(candidate.epicPhase);
  });
  return pending.length === 0 ? "waits its turn" : `waits for ${listWords(pending.map((after) => contractSlug(after)))}`;
}

// ChildTone is the tone a contract's or its epic's state is drawn in on a design's card: attention when it waits on the
// owner or cannot go on, live while it is built, ok once it is accepted or shipped, and quiet otherwise.
export type ChildTone = "attention" | "live" | "ok" | "quiet";

// isReleasedWords says whether a contract's words say it released, with or without the release tag its epic holds.
export function isReleasedWords(words: string): boolean {
  return words === "released" || words.startsWith("released ");
}

// childState is where one contract of a design stands, in its card's words and tone: proposed; accepted, before its epic
// is made; then its epic: what the start order holds it for, released once it shipped, with the release tag its epic
// holds (releaseTag, the epic's Epic.releaseTag, empty when it holds none), ended with gaps, ended for another phase that
// closes it, else building; and set aside.
export function childState(design: Design, contract: DesignContract, releaseTag = ""): { words: string; tone: ChildTone } {
  if (contract.state === setAsideState) {
    return { words: "set aside", tone: "quiet" };
  }
  if (contract.state === proposedState) {
    return { words: "proposed", tone: "attention" };
  }
  if (contract.epicPhase === "") {
    return { words: "accepted", tone: "ok" };
  }
  const wait = orderWaitOf(design, contract.id);
  if (wait !== "") {
    return { words: wait, tone: wait.startsWith("cannot start") ? "attention" : "quiet" };
  }
  if (shippedPhases.has(contract.epicPhase)) {
    return { words: releasedWordsOf(releaseTag), tone: "ok" };
  }
  const lost = lostPhaseWords.get(contract.epicPhase);
  if (lost !== undefined) {
    return { words: lost, tone: contract.epicPhase === "ended_with_gaps" ? "attention" : "quiet" };
  }
  return { words: "building", tone: "live" };
}

// startWords is when a contract starts in its design's order: "starts first", or "after" the contracts it starts after.
export function startWords(contract: DesignContract): string {
  return contract.after.length === 0 ? "starts first" : `after ${contract.after.map((id) => contractSlug(id)).join(", ")}`;
}

// byPosition is a design's contracts in its start order.
function byPosition(design: Design): DesignContract[] {
  return [...design.contracts].sort((left, right) => Number(left.position - right.position));
}

// designStateWords is a design's state as its card's pill says it: with no contract, where it stands (ownsNothingState);
// with contracts all proposed, "4 contracts proposed"; otherwise how many of its contracts are released, building, ended
// with gaps, waiting, accepted, proposed and set aside, each count that is not zero, in that order.
export function designStateWords(design: Design, record: DesignsGetResponse | undefined, now: number): string {
  const delivery = deliveryStage(design.state);
  if (delivery) return delivery.text;
  if (design.contracts.length === 0) {
    return ownsNothingState(design, record, now)
      .map((part) => part.text)
      .join(" · ");
  }
  const states = design.contracts.map((contract) => childState(design, contract).words);
  const count = (match: (words: string) => boolean) => states.filter(match).length;
  const proposed = count((words) => words === "proposed");
  if (proposed === design.contracts.length) {
    return proposed === 1 ? "1 contract proposed" : `${proposed} contracts proposed`;
  }
  const waits = count((words) => words.startsWith("waits"));
  const parts = [
    [count(isReleasedWords), "released"],
    [count((words) => words === "building"), "building"],
    [count((words) => words === "ended with gaps"), "ended with gaps"],
    [count((words) => words.startsWith("cannot start")), "cannot start"],
    [waits, waits === 1 ? "waits" : "wait"],
    [count((words) => words === "accepted"), "accepted"],
    [proposed, "proposed"],
    [count((words) => words === "set aside"), "set aside"],
  ] as const;
  return parts
    .filter(([number]) => number > 0)
    .map(([number, words]) => `${number} ${words}`)
    .join(" · ");
}

// designNowSentence says in a sentence what a design is doing, as its card's first line: what of its stage runs, then where
// its contracts stand: the ones released, the ones building, the ones that ended with gaps, what each epic the order holds
// waits for, and, while some are proposed, that nothing is built until one is accepted. A design that owns nothing and runs
// nothing says nothing.
export function designNowSentence(design: Design, record: DesignsGetResponse | undefined): string {
  const delivery = deliveryStage(design.state);
  if (delivery) return delivery.sentence;
  const clauses: string[] = [];
  const running = runningStepsOf(design.id, record);
  const scouts = running.filter((step) => step.who === "scout").length;
  if (scouts > 0) {
    clauses.push(scouts === 1 ? "A scout is out" : `${scouts} scouts are out`);
  }
  if (running.some((step) => step.who === "reproduce")) {
    clauses.push("A reproduction is running");
  }
  for (const kind of ["discovery", "closure"]) {
    if (running.some((step) => step.what.startsWith(kind))) {
      clauses.push(`The steelman's ${kind} is running`);
    }
  }
  const contracts = byPosition(design);
  const named = (match: (words: string) => boolean) =>
    contracts.filter((contract) => match(childState(design, contract).words)).map((contract) => contractSlug(contract.id));
  const released = named(isReleasedWords);
  const building = named((words) => words === "building");
  const gaps = named((words) => words === "ended with gaps");
  if (released.length > 0) {
    clauses.push(`${listWords(released)} released`);
  }
  if (building.length > 0) {
    clauses.push(`${listWords(building)} ${building.length === 1 ? "is" : "are"} building`);
  }
  if (gaps.length > 0) {
    clauses.push(`${listWords(gaps)} ended with gaps`);
  }
  for (const contract of contracts) {
    const wait = orderWaitOf(design, contract.id);
    if (wait !== "") {
      clauses.push(`${contractSlug(contract.id)} ${wait}`);
    }
  }
  const proposed = named((words) => words === "proposed");
  const open = contracts.filter((contract) => contract.state !== setAsideState).length;
  if (proposed.length > 0 && proposed.length === open) {
    const are = proposed.length === 1 ? "1 contract is" : `${proposed.length} contracts are`;
    clauses.push(`${are} proposed, and nothing is built until one is accepted`);
  } else if (proposed.length > 0) {
    clauses.push(`${listWords(proposed)} ${proposed.length === 1 ? "is" : "are"} still proposed`);
  }
  return clauses.map((clause) => `${clause}.`).join(" ");
}

// contractQuestionsOf is how many of a design's open questions concern the contract with the id.
export function contractQuestionsOf(record: DesignsGetResponse | undefined, id: string): number {
  return recordQuestionsOf(record).filter((question) => question.contract === id).length;
}

// contractLeftWords is what a proposed contract leaves for its owner, as its row's blocker in the tree names it: its open
// decisions, and the open questions of its design that concern it, joined by middots: "1 decision · 2 questions". With
// neither, it waits to be read and accepted. The design page's leftWords reads the same from the contract's Contracts.Get,
// which the tree does not read.
export function contractLeftWords(decisions: number, questions: number): string {
  const parts = [
    decisions === 0 ? "" : plural(decisions, "decision"),
    questions === 0 ? "" : plural(questions, "question"),
  ].filter((part) => part !== "");
  return parts.length === 0 ? "ready for you to read and accept" : parts.join(" · ");
}
