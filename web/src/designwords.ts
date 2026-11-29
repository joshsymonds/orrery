import { contractSlug } from "./contracts";
import { ago } from "./dockwords";
import type { Design, DesignContract, DesignQuestion, DesignsGetResponse, DesignStep } from "./gen/orrery/v1/designs_pb";

// The words a design and the things it owns read in the inbox's tree, its rail and its project's page (round 8, section 4),
// read from the design as Designs.List gives it and, when the app holds it, the design's record from Designs.Get.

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

// andList joins names as a sentence lists them: "a", "a and b", "a, b and c".
export function andList(names: readonly string[]): string {
  if (names.length <= 1) {
    return names.join("");
  }
  return `${names.slice(0, -1).join(", ")} and ${names[names.length - 1]}`;
}

// countWords is a count with its noun, singular for one: "1 question", "2 questions".
function countWords(count: number, one: string, many: string): string {
  return `${count} ${count === 1 ? one : many}`;
}

// openQuestionsOf is the questions a design's record asks that have no answer yet, oldest first. A record not held, or
// one with no stage, asks none.
export function openQuestionsOf(record: DesignsGetResponse | undefined): DesignQuestion[] {
  return record?.stage?.questions.filter((question) => question.answer === "") ?? [];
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

// stepWords is who a step of a design's kind goes by and what it is for: a research step is a scout looking into the first
// line of its question, a reproduction runs the first line of its command, and a pass of the steelman reads as
// "discovery · ‹subject›" or "closure · ‹subject›". A kind it does not name goes by its own name.
export function stepWords(kind: string, subject: string): { who: string; what: string } {
  const [line] = subject.split("\n");
  return {
    who: stepWho[kind] ?? kind,
    what: passKinds.has(kind) ? [kind, line].filter((part) => part !== "").join(" · ") : line,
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
  const words = stepWords(step.kind, step.subject);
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
  const questions = openQuestionsOf(record).length;
  return [questions === 0 ? "" : `${countWords(questions, "question", "questions")} open`, contractsAsk(design.contracts)]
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
  const questions = openQuestionsOf(record).length;
  if (questions > 0) {
    parts.push({ text: `${countWords(questions, "question", "questions")} for you`, asks: true });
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
// "cannot start: pilot-push ended with gaps". Otherwise it waits for the contracts it starts after that have not shipped:
// "waits for office-alerts and pilot-push", or, with each of them shipped, "waits its turn".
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
  const pending = before.filter((candidate) => !shippedPhases.has(candidate.epicPhase));
  return pending.length === 0 ? "waits its turn" : `waits for ${andList(pending.map((candidate) => contractSlug(candidate.id)))}`;
}

// contractQuestionsOf is how many of a design's open questions concern the contract with the id.
export function contractQuestionsOf(record: DesignsGetResponse | undefined, id: string): number {
  return openQuestionsOf(record).filter((question) => question.contract === id).length;
}

// leftWords is what a proposed contract leaves for its owner, as its row's blocker names it: its open decisions, and the
// open questions of its design that concern it, joined by middots: "1 decision · 2 questions". With neither, it waits to be
// read and accepted.
export function leftWords(decisions: number, questions: number): string {
  const parts = [
    decisions === 0 ? "" : countWords(decisions, "decision", "decisions"),
    questions === 0 ? "" : countWords(questions, "question", "questions"),
  ].filter((part) => part !== "");
  return parts.length === 0 ? "ready for you to read and accept" : parts.join(" · ");
}
