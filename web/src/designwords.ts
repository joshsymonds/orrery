// The words a design's page composes from the record (round 8, the design page): where the design is on its strip and what
// each stage says, how each of its contracts stands, what each section's head counts, the Now sentence and what waits on
// the owner, a research step's state and report, and a sentence for each line of its log. The record holds facts; these
// are the words round 8 draws for them. Nothing here reads the wall clock: a running clock is read at the now it is given.

import { contractSlug } from "./contracts";
import { elapsed } from "./dockwords";
import type { ContractsGetResponse } from "./gen/orrery/v1/contracts_pb";
import type {
  Design,
  DesignApproach,
  DesignContract,
  DesignLedgerItem,
  DesignLogLine,
  DesignQuestion,
  DesignRowRef,
  DesignStage,
  DesignStep,
  DesignsGetResponse,
} from "./gen/orrery/v1/designs_pb";
import { type Who, whoOf } from "./stagewho";

// Tone is the colour a pill, a chip or a word takes: live while something runs, attention when it waits on the owner, ok,
// bad, the engine's, or neutral ("").
export type Tone = "live" | "attention" | "ok" | "bad" | "engine" | "";

// DesignFacts is what a design's words are read from: the design as the list holds it, its record and the record's
// stage, each contract's Contracts.Get answer by its id (absent while unread), and now, in unix seconds.
export interface DesignFacts {
  design: Design;
  record: DesignsGetResponse;
  stage: DesignStage;
  gets: ReadonlyMap<string, ContractsGetResponse>;
  now: number;
}

// ---------- numbers in words ----------

const numberWords = ["no", "one", "two", "three", "four", "five", "six", "seven", "eight", "nine", "ten"];

// countWord is a count as a sentence says it: one to ten in words, larger counts in digits.
export function countWord(count: number): string {
  return count < numberWords.length ? numberWords[count] : String(count);
}

// capital is text with its first letter upper case, as a sentence begins.
function capital(text: string): string {
  return text.charAt(0).toUpperCase() + text.slice(1);
}

// plural is a count and its noun, the noun made plural past one: "1 finding", "6 findings".
export function plural(count: number, one: string, many: string = `${one}s`): string {
  return `${count} ${count === 1 ? one : many}`;
}

// listWords joins names as a sentence lists them: "a", "a and b", "a, b and c".
export function listWords(names: readonly string[]): string {
  if (names.length <= 1) {
    return names[0] ?? "";
  }
  return `${names.slice(0, -1).join(", ")} and ${names.at(-1)}`;
}

// clockOf is a step's running clock at now: m:ss from when it started.
export function clockOf(step: DesignStep, now: number): string {
  return elapsed(now - Number(step.created));
}

// stepReadsWords is what a step read, as a steelman pass line says it once the pass returned (round 8's passline): the
// drafts it read, "the two drafts: change-feed and office-alerts", or each contract with the version it read,
// "change-feed v2 and office-alerts", a draft by its short name alone. Empty when the record holds no reads for it.
export function stepReadsWords(step: DesignStep): string {
  if (step.reads.length === 0) {
    return "";
  }
  const names = step.reads.map((read) => (read.version === 0n ? contractSlug(read.contract) : `${contractSlug(read.contract)} v${read.version}`));
  if (step.reads.some((read) => read.version !== 0n)) {
    return listWords(names);
  }
  return names.length === 1 ? `the draft ${names[0]}` : `the ${countWord(names.length)} drafts: ${listWords(names)}`;
}

// ---------- the research steps ----------

// StepEnd is how a research or steelman step stands: running, returned with its report, blocked (its return says a
// required action was not performed), or failed (it ended with no return).
export type StepEnd = "running" | "returned" | "blocked" | "failed";

// runningStatus is the status the server gives a step that has not ended.
const runningStatus = "running";

// stepEndOf is how a step stands from its status: running until it ends, then returned for done (or returned), blocked
// for blocked, and failed for an end with no status, which is a step that ended with no return.
export function stepEndOf(step: DesignStep): StepEnd {
  switch (step.status) {
    case runningStatus:
      return "running";
    case "done":
    case "returned":
      return "returned";
    case "blocked":
      return "blocked";
    default:
      return "failed";
  }
}

// researchStepsOf are the design's research and reproduce steps, oldest first.
export function researchStepsOf(stage: DesignStage): DesignStep[] {
  return stage.steps.filter((step) => step.kind === "research" || step.kind === "reproduce");
}

// ScoutReport is a scout's return as internal/stage/scout.json names its fields: its status, its answer, its evidence one
// line per claim, what it did not inspect, and, on a bug's path, the reproduction and the root cause.
export interface ScoutReport {
  status: string;
  answer: string;
  evidence: string[];
  notInspected: string;
  reproduction: string;
  rootCause: string;
}

// isStringArray reports whether value is an array of strings.
function isStringArray(value: unknown): value is string[] {
  return Array.isArray(value) && value.every((item) => typeof item === "string");
}

// textField is a field of a decoded object when it is text, and "" when it is absent or not text.
function textField(object: Record<string, unknown>, key: string): string {
  const value = object[key];
  return typeof value === "string" ? value : "";
}

// scoutReportOf reads a report as the scout's return: an object whose status is done or blocked, whose answer is text and
// whose evidence is a list of text. It returns null for any text that is not that return.
export function scoutReportOf(text: string): ScoutReport | null {
  let value: unknown;
  try {
    value = JSON.parse(text);
  } catch {
    return null;
  }
  if (typeof value !== "object" || value === null || Array.isArray(value)) {
    return null;
  }
  const object = value as Record<string, unknown>;
  const { status, answer, evidence } = object;
  if ((status !== "done" && status !== "blocked") || typeof answer !== "string" || !isStringArray(evidence)) {
    return null;
  }
  return {
    status,
    answer,
    evidence,
    notInspected: textField(object, "not_inspected"),
    reproduction: textField(object, "bug_reproduction"),
    rootCause: textField(object, "root_cause"),
  };
}

// notFoundWord is the scout's word for a fact it looked for and did not find (internal/stage/scout.md).
export const notFoundWord = "NOT FOUND";

// notFoundsOf counts what a returned scout did not find: its answer when that is NOT FOUND, and each evidence line that
// says NOT FOUND.
export function notFoundsOf(report: ScoutReport | null): { answer: boolean; evidence: number } {
  if (report === null) {
    return { answer: false, evidence: 0 };
  }
  return {
    answer: report.answer.startsWith(notFoundWord),
    evidence: report.evidence.filter((line) => line.includes(notFoundWord)).length,
  };
}

// startedAgain reports whether step runs again what an earlier step of the same kind and subject failed or was blocked
// on: the Director started it again.
export function startedAgain(step: DesignStep, steps: readonly DesignStep[]): boolean {
  const index = steps.indexOf(step);
  return steps
    .slice(0, Math.max(0, index))
    .some(
      (earlier) =>
        earlier.kind === step.kind &&
        earlier.subject === step.subject &&
        (stepEndOf(earlier) === "failed" || stepEndOf(earlier) === "blocked"),
    );
}

// ResearchCounts counts a design's research and reproduce steps by how each stands, and the returned scouts that found
// something not there.
interface ResearchCounts {
  scouts: number;
  reproductions: number;
  returned: number;
  running: number;
  blocked: number;
  failed: number;
  notFound: number;
  again: number;
}

function researchCountsOf(stage: DesignStage): ResearchCounts {
  const steps = researchStepsOf(stage);
  const ends = steps.map(stepEndOf);
  const count = (end: StepEnd) => ends.filter((candidate) => candidate === end).length;
  return {
    scouts: steps.filter((step) => step.kind === "research").length,
    reproductions: steps.filter((step) => step.kind === "reproduce").length,
    returned: count("returned"),
    running: count("running"),
    blocked: count("blocked"),
    failed: count("failed"),
    notFound: steps.filter((step) => {
      const found = notFoundsOf(stepEndOf(step) === "returned" ? scoutReportOf(step.report) : null);
      return found.answer || found.evidence > 0;
    }).length,
    again: steps.filter((step) => stepEndOf(step) === "running" && startedAgain(step, steps)).length,
  };
}

// ---------- the steelman's passes ----------

// passStepsOf are a design's steps of one steelman pass, oldest first.
export function passStepsOf(stage: DesignStage, pass: "discovery" | "closure"): DesignStep[] {
  return stage.steps.filter((step) => step.kind === pass);
}

// SteelmanReturn is a steelman pass's return as internal/stage/steelman.json names its fields.
export interface SteelmanReturn {
  verdict: string;
  strongestCase: string;
  strongestAlternative: string;
  evidenceAndCoverage: string;
  ledger: { id: string; word: string; note: string }[];
  concerns: { id: string; contract: string; text: string }[];
}

// objectsOf is the objects of a decoded array, each read by fields: an entry that is not an object is left out.
function objectsOf<T>(value: unknown, read: (object: Record<string, unknown>) => T): T[] {
  if (!Array.isArray(value)) {
    return [];
  }
  return value
    .filter((item): item is Record<string, unknown> => typeof item === "object" && item !== null && !Array.isArray(item))
    .map(read);
}

// steelmanReturnOf reads a pass's report as the steelman's return: an object with a verdict. It returns null for any
// text that is not that return.
export function steelmanReturnOf(text: string): SteelmanReturn | null {
  let value: unknown;
  try {
    value = JSON.parse(text);
  } catch {
    return null;
  }
  if (typeof value !== "object" || value === null || Array.isArray(value)) {
    return null;
  }
  const object = value as Record<string, unknown>;
  if (typeof object.verdict !== "string") {
    return null;
  }
  return {
    verdict: object.verdict,
    strongestCase: textField(object, "strongest_case"),
    strongestAlternative: textField(object, "strongest_alternative"),
    evidenceAndCoverage: textField(object, "evidence_and_coverage"),
    ledger: objectsOf(object.ledger, (entry) => ({
      id: textField(entry, "id"),
      word: textField(entry, "word"),
      note: textField(entry, "note"),
    })),
    concerns: objectsOf(object.concerns, (entry) => ({
      id: textField(entry, "id"),
      contract: textField(entry, "contract"),
      text: textField(entry, "text"),
    })),
  };
}

// blockedVerdict is the verdict of a pass that examined nothing: it does not use the budget.
export const blockedVerdict = "BLOCKED";

// PassStand is how one steelman pass stands: not run, running (again, when an earlier step of it did not count), used
// with its verdict, come back blocked, or failed with no return; and the step it reads from.
export type PassStand =
  | { kind: "none" }
  | { kind: "running"; step: DesignStep; again: "" | "failed" | "blocked" }
  | { kind: "used"; step: DesignStep; verdict: string }
  | { kind: "blocked"; step: DesignStep }
  | { kind: "failed"; step: DesignStep };

// passStandOf is how a pass stands: used once a step of it counted, whatever ran after; else by its newest step, running,
// come back blocked, or failed; and none with no step.
export function passStandOf(stage: DesignStage, pass: "discovery" | "closure"): PassStand {
  const steps = passStepsOf(stage, pass);
  const counted = steps.find((step) => step.counted);
  if (counted !== undefined) {
    return { kind: "used", step: counted, verdict: counted.verdict };
  }
  const newest = steps.at(-1);
  if (newest === undefined) {
    return { kind: "none" };
  }
  const end = stepEndOf(newest);
  if (end === "running") {
    const before = steps.at(-2);
    const again = before === undefined ? "" : before.verdict === blockedVerdict ? "blocked" : "failed";
    return { kind: "running", step: newest, again };
  }
  if (newest.verdict === blockedVerdict || end === "blocked") {
    return { kind: "blocked", step: newest };
  }
  return { kind: "failed", step: newest };
}

// verdictWords is each steelman verdict in plain words, as round 8 words it, with its chip's tone and icon. The machine's
// word is the chip's title.
export const verdictWords: Readonly<Record<string, { word: string; tone: Tone; icon: "check" | "edit" | "question" | "cross" | "warn" }>> = {
  READY: { word: "ready", tone: "ok", icon: "check" },
  REVISE: { word: "revise", tone: "", icon: "edit" },
  NEEDS_DECISION: { word: "needs your decision", tone: "attention", icon: "question" },
  BLOCKED: { word: "blocked", tone: "bad", icon: "cross" },
  STILL_OPEN: { word: "still open", tone: "", icon: "question" },
  CHANGE_INDUCED_CONCERN: { word: "a change raised a concern", tone: "", icon: "warn" },
};

// verdictWord says a verdict in plain words, or as it is when round 8 does not name it.
export function verdictWord(verdict: string): string {
  return verdictWords[verdict]?.word ?? verdict;
}

// LedgerCounts counts a ledger's findings by disposition and by who decided them.
export interface LedgerCounts {
  findings: number;
  open: number;
  adopted: number;
  rejected: number;
  deferred: number;
  byYou: number;
  byDirector: number;
}

export function ledgerCountsOf(items: readonly DesignLedgerItem[]): LedgerCounts {
  const count = (disposition: string) => items.filter((item) => item.disposition === disposition).length;
  return {
    findings: items.length,
    open: count("open"),
    adopted: count("adopted"),
    rejected: count("rejected"),
    deferred: count("deferred"),
    byYou: items.filter((item) => item.disposition !== "open" && whoOf(item.maker?.kind ?? "") === "you").length,
    byDirector: items.filter((item) => item.disposition !== "open" && whoOf(item.maker?.kind ?? "") === "director").length,
  };
}

// discoveryItemsOf are a ledger's findings from discovery, and closureItemsOf the concerns closure raised.
export function discoveryItemsOf(stage: DesignStage): DesignLedgerItem[] {
  return stage.ledger.filter((item) => item.origin !== "closure");
}

export function closureItemsOf(stage: DesignStage): DesignLedgerItem[] {
  return stage.ledger.filter((item) => item.origin === "closure");
}

// AffectsGroup is the rows a finding affects in one contract.
export interface AffectsGroup {
  contract: string;
  rows: string[];
}

// affectsGroupsOf groups the rows an item affects by their contract: each contract once, in the order the rows first name
// it, with its rows in the order they are given.
export function affectsGroupsOf(rows: readonly DesignRowRef[]): AffectsGroup[] {
  const groups = new Map<string, string[]>();
  for (const { contract, row } of rows) {
    groups.set(contract, [...(groups.get(contract) ?? []), row]);
  }
  return [...groups].map(([contract, ids]) => ({ contract, rows: ids }));
}

// waitingFindingsOf are the findings that wait on the owner: open in a ledger that is not frozen.
export function waitingFindingsOf(stage: DesignStage): DesignLedgerItem[] {
  return stage.frozen ? [] : stage.ledger.filter((item) => item.disposition === "open");
}

// lineOfWhat is the newest log line whose what is what, among those naming id when id is given.
export function lineOfWhat(log: readonly DesignLogLine[], what: string, id = ""): DesignLogLine | undefined {
  return [...log].reverse().find((line) => line.what === what && (id === "" || line.ids.includes(id)));
}

// skipLineOf is the log line that recorded the closure skip: its time, its maker and its reason.
export function skipLineOf(log: readonly DesignLogLine[]): DesignLogLine | undefined {
  return lineOfWhat(log, "closure skipped");
}

// whoSkipped names who skipped closure from its log line: the Director, or you.
function whoSkipped(log: readonly DesignLogLine[]): string {
  return whoOf(skipLineOf(log)?.maker?.kind ?? "conversation") === "you" ? "you" : "the Director";
}

// ---------- the contracts of a design ----------

// StandKey is how a contract of a design stands: before acceptance proposed, proposed with nothing left (ready), being
// revised, refused by the checks, or set aside; after, by its epic: accepted with no epic yet, waiting its turn, unable to
// start, building, releasing, released, ended with gaps, stopped, or closed.
export type StandKey =
  | "proposed"
  | "ready"
  | "revising"
  | "refused"
  | "aside"
  | "accepted"
  | "waiting"
  | "blocked"
  | "building"
  | "releasing"
  | "released"
  | "gaps"
  | "stopped"
  | "closed";

// Stand is a contract's stand: its key, its pill's words and tone, the tone of its mark and of its node in the order map,
// and the line in attention that says what blocks it, empty when nothing does.
export interface Stand {
  key: StandKey;
  words: string;
  tone: Tone;
  node: NodeTone;
  blocker: string;
}

// NodeTone is the tone of a contract's node and doc mark: its state's colour, dashed while drafting, grey when set aside,
// quiet while it waits its turn.
export type NodeTone = "draft" | "attention" | "live" | "bad" | "ok" | "aside" | "quiet" | "engine";

const standLook: Readonly<Record<StandKey, { words: string; tone: Tone; node: NodeTone }>> = {
  proposed: { words: "proposed", tone: "attention", node: "attention" },
  ready: { words: "proposed · nothing left", tone: "attention", node: "attention" },
  revising: { words: "being revised", tone: "live", node: "live" },
  refused: { words: "refused by the checks", tone: "bad", node: "bad" },
  aside: { words: "set aside", tone: "", node: "aside" },
  accepted: { words: "accepted", tone: "ok", node: "ok" },
  waiting: { words: "waits its turn", tone: "", node: "quiet" },
  blocked: { words: "cannot start", tone: "attention", node: "attention" },
  building: { words: "building", tone: "live", node: "live" },
  releasing: { words: "releasing", tone: "engine", node: "engine" },
  released: { words: "released", tone: "ok", node: "ok" },
  gaps: { words: "ended with gaps", tone: "attention", node: "attention" },
  stopped: { words: "stopped", tone: "", node: "aside" },
  closed: { words: "closed", tone: "", node: "aside" },
};

// epicStandOf is the stand of an accepted contract's epic by its phase (web/src/status.ts names the phases): held waits its
// turn, the track's phases build or release, and its ends say how it ended. An accepted contract with no epic phase yet is
// accepted.
function epicStandOf(phase: string): StandKey {
  switch (phase) {
    case "":
      return "accepted";
    case "held":
      return "waiting";
    case "accepted":
    case "built":
    case "reviewing":
    case "correcting":
      return "building";
    case "clean":
    case "releasing":
      return "releasing";
    case "stopped":
      return "stopped";
    case "released":
    case "done":
    case "met_at_base":
    case "closed_shipped":
      return "released";
    case "ended_with_gaps":
      return "gaps";
    case "closed_superseded":
    case "closed_abandoned":
      return "closed";
    default:
      return "building";
  }
}

// brokenStands are the stands of a predecessor that will not release: a contract that starts after one of them cannot
// start, and its line from it is broken.
const brokenStands: readonly StandKey[] = ["aside", "gaps", "stopped", "closed"];

// brokenWords is what a broken predecessor's stand reads as in a blocker line: "which is set aside", "which ended with
// gaps".
function brokenWords(key: StandKey): string {
  switch (key) {
    case "aside":
      return "which is set aside";
    case "gaps":
      return "which ended with gaps";
    case "stopped":
      return "which stopped";
    default:
      return "which was closed";
  }
}

// leftWords say what a proposed contract's Contracts.Get leaves for the owner: its decisions (its own and the design
// questions it carries), its added rows, and a step that cannot be undone and is not read yet.
export function leftWords(get: ContractsGetResponse | undefined): string {
  if (get === undefined) {
    return "";
  }
  const kinds = get.left.map((item) => item.kind);
  const decisions = kinds.filter((kind) => kind === "decision" || kind === "question").length;
  const additions = kinds.filter((kind) => kind === "addition").length;
  const unread = kinds.includes("not_shown");
  return [
    decisions === 0 ? "" : plural(decisions, "decision"),
    additions === 0 ? "" : plural(additions, "added row"),
    unread ? "read “can’t be undone”" : "",
  ]
    .filter((part) => part !== "")
    .join(" · ");
}

// standKeyOf is a contract's own stand key, before what it starts after is read: set aside, its epic's once accepted, and
// while proposed what its Contracts.Get leaves: refused, revising, or nothing left (ready). A proposed contract whose
// Contracts.Get has not answered is proposed.
function standKeyOf(contract: DesignContract, get: ContractsGetResponse | undefined): StandKey {
  if (contract.state === "set_aside") {
    return "aside";
  }
  if (contract.state === "accepted") {
    return epicStandOf(contract.epicPhase);
  }
  if (get === undefined) {
    return "proposed";
  }
  const kinds = get.left.map((item) => item.kind);
  if (kinds.includes("refused")) {
    return "refused";
  }
  if (kinds.includes("revising")) {
    return "revising";
  }
  return kinds.length === 0 ? "ready" : "proposed";
}

// standOf is how a contract of a design stands, read against the contracts it starts after. A contract that would wait
// its turn, or is still proposed, after a predecessor that will not release cannot start, and says which one and why; a
// waiting one says what it waits for; a proposed one says what is left for the owner.
export function standOf(
  contract: DesignContract,
  contracts: readonly DesignContract[],
  gets: ReadonlyMap<string, ContractsGetResponse>,
): Stand {
  let key = standKeyOf(contract, gets.get(contract.id));
  const predecessors = contract.after
    .map((id) => contracts.find((candidate) => candidate.id === id))
    .filter((candidate): candidate is DesignContract => candidate !== undefined)
    .map((candidate) => ({ name: contractSlug(candidate.id), key: standKeyOf(candidate, gets.get(candidate.id)) }));
  const broken = predecessors.find((predecessor) => brokenStands.includes(predecessor.key));
  let blocker = "";
  if (broken !== undefined && (key === "waiting" || key === "proposed" || key === "ready")) {
    blocker = `starts after ${broken.name}, ${brokenWords(broken.key)}`;
    if (key === "waiting") {
      key = "blocked";
    }
  } else if (key === "proposed") {
    blocker = leftWords(gets.get(contract.id));
  }
  const look = standLook[key];
  let words = look.words;
  if (key === "waiting") {
    const waited = predecessors.filter((predecessor) => predecessor.key !== "released").map((predecessor) => predecessor.name);
    words = waited.length === 0 ? look.words : waited.length <= 2 ? `waits for ${listWords(waited)}` : `waits for ${waited.length}`;
  }
  return { key, words, tone: look.tone, node: look.node, blocker };
}

// AfterChip is one contract a contract starts after: its name, the reason it starts after it ("" when none is given), and
// whether that line is met (it released) or broken (it will not release).
export interface AfterChip {
  id: string;
  name: string;
  reason: string;
  met: boolean;
  broken: boolean;
}

// afterChipsOf is what a contract starts after, as chips in its after's order, each with the reason its startsAfter gives.
export function afterChipsOf(
  contract: DesignContract,
  contracts: readonly DesignContract[],
  gets: ReadonlyMap<string, ContractsGetResponse>,
): AfterChip[] {
  return contract.after.map((id) => {
    const predecessor = contracts.find((candidate) => candidate.id === id);
    const key = predecessor === undefined ? "proposed" : standKeyOf(predecessor, gets.get(predecessor.id));
    const reason = contract.startsAfter.find((starts) => starts.after === id)?.reason ?? "";
    return { id, name: contractSlug(id), reason, met: key === "released", broken: brokenStands.includes(key) };
  });
}

// LengthLevel is a contract's length against its thresholds: ok, warn ("long") or crit ("very long").
export type LengthLevel = "ok" | "warn" | "crit";

// lengthOf is a contract's length from its Contracts.Get, with its level against the thresholds the server gives, or null
// while it is unread or not counted.
export function lengthOf(get: ContractsGetResponse | undefined): { lines: number; level: LengthLevel; words: string; title: string } | null {
  const length = get?.length;
  if (length === undefined) {
    return null;
  }
  const lines = Number(length.lines);
  const level: LengthLevel = lines >= Number(length.strong) ? "crit" : lines >= Number(length.warn) ? "warn" : "ok";
  const words = `${lines} lines${level === "warn" ? " · long" : level === "crit" ? " · very long" : ""}`;
  const title = `${lines} lines of rows and prose above the checks. Long from ${length.warn}, very long from ${length.strong}; never refused.`;
  return { lines, level, words, title };
}

// accepted reports whether every one of a design's contracts is accepted: the design is done, and has one at least.
export function allAccepted(contracts: readonly DesignContract[]): boolean {
  return contracts.length > 0 && contracts.every((contract) => contract.state === "accepted");
}

// contractsNoteOf is the count in words beside the contracts' head. Before every contract is accepted it counts them by
// state; after, by how their epics stand, or "N released" once all have.
export function contractsNoteOf(
  contracts: readonly DesignContract[],
  gets: ReadonlyMap<string, ContractsGetResponse>,
): string {
  const stands = contracts.map((contract) => standOf(contract, contracts, gets).key);
  const count = (...keys: StandKey[]) => stands.filter((key) => keys.includes(key)).length;
  if (!allAccepted(contracts)) {
    const accepted = contracts.filter((contract) => contract.state === "accepted").length;
    const aside = count("aside");
    const proposed = contracts.length - accepted - aside;
    if (aside === 0) {
      return `${proposed} proposed · ${accepted} accepted`;
    }
    return [`${accepted} accepted`, `${aside} set aside`, proposed === 0 ? "" : `${proposed} proposed`]
      .filter((part) => part !== "")
      .join(" · ");
  }
  const released = count("released");
  if (released === contracts.length) {
    return `${released} released`;
  }
  const waits = count("waiting", "accepted");
  const parts = [
    released === 0 ? "" : `${released} released`,
    count("gaps") === 0 ? "" : `${count("gaps")} ended with gaps`,
    count("blocked") === 0 ? "" : `${count("blocked")} cannot start`,
    count("building") === 0 ? "" : `${count("building")} building`,
    count("releasing") === 0 ? "" : `${count("releasing")} releasing`,
    count("stopped", "closed") === 0 ? "" : `${count("stopped", "closed")} stopped`,
    waits === 0 ? "" : waits === 1 ? "1 waits" : `${waits} wait their turn`,
  ].filter((part) => part !== "");
  const ended = count("gaps", "blocked") > 0;
  return ended ? parts.join(" · ") : [`${contracts.length} accepted`, ...parts].join(" · ");
}

// designStillOpen reports whether a design is still being worked: not every contract is accepted, and not every one is
// set aside. Such a design needs a conversation to work it.
export function designStillOpen(contracts: readonly DesignContract[]): boolean {
  if (allAccepted(contracts)) {
    return false;
  }
  return contracts.length === 0 || contracts.some((contract) => contract.state !== "set_aside");
}

// openClauseOf says how a design that is still open stands, as the ended bar's sentence says it after "is still open":
// "four contracts are proposed", "one of four contracts is accepted", or that none is proposed yet.
export function openClauseOf(contracts: readonly DesignContract[]): string {
  const proposed = contracts.filter((contract) => contract.state === "proposed").length;
  const accepted = contracts.filter((contract) => contract.state === "accepted").length;
  if (contracts.length === 0 || (proposed === 0 && accepted === 0)) {
    return "no contract is proposed yet";
  }
  if (accepted === 0) {
    return `${countWord(proposed)} ${proposed === 1 ? "contract is" : "contracts are"} proposed`;
  }
  return `${countWord(accepted)} of ${countWord(contracts.length)} contracts ${accepted === 1 ? "is" : "are"} accepted`;
}

// ---------- the stage strip ----------

// stageNames are the design's six stages in the order a design reaches them, as round 8 names them.
export const stageNames = ["Research", "Questions", "Design", "Steelman", "Closure", "Proposed"] as const;

export type StageName = (typeof stageNames)[number];

// Reached is the stage a design is at: one of the six, or done once every contract is accepted.
export type Reached = StageName | "done";

// reachedOf is the stage a design is at, by the first of these rules that holds: done when every contract is accepted;
// Proposed when any contract is proposed or set aside; Closure when closure was skipped or a closure step exists; Steelman
// when a discovery step exists; Design when an approach or a contract exists; Questions when a question exists, unless a
// scout still runs, when Research stays current with its questions out (round 8, design-questions); else Research.
export function reachedOf(stage: DesignStage, approaches: readonly DesignApproach[], contracts: readonly DesignContract[]): Reached {
  if (allAccepted(contracts)) {
    return "done";
  }
  if (contracts.some((contract) => contract.state === "proposed" || contract.state === "set_aside")) {
    return "Proposed";
  }
  if (stage.closureSkipped || stage.steps.some((step) => step.kind === "closure")) {
    return "Closure";
  }
  if (stage.steps.some((step) => step.kind === "discovery")) {
    return "Steelman";
  }
  if (approaches.length > 0 || contracts.length > 0) {
    return "Design";
  }
  if (stage.questions.length > 0 && !researchStepsOf(stage).some((step) => stepEndOf(step) === "running")) {
    return "Questions";
  }
  return "Research";
}

// openQuestionsOf are the design's questions still open, oldest first.
export function openQuestionsOf(stage: DesignStage): DesignQuestion[] {
  return stage.questions.filter((question) => question.answered === 0n);
}

// directorAnsweredLast reports whether the Director said the last word in an open question's thread: the newest log line
// naming it, other than its ask, is the Director's.
export function directorAnsweredLast(question: DesignQuestion, log: readonly DesignLogLine[]): boolean {
  const id = `Q${question.id}`;
  const last = [...log].reverse().find((line) => line.ids.includes(id) && line.what !== "asked");
  return last !== undefined && whoOf(last.maker?.kind ?? "") === "director";
}

// waitsOnOwner reports whether the design waits on the owner: an open question, a finding that waits on him, a contract
// proposed for him, or approaches compared with none chosen, which the Director put to him.
export function waitsOnOwner(facts: DesignFacts): boolean {
  const { design, record, stage } = facts;
  return (
    openQuestionsOf(stage).length > 0 ||
    waitingFindingsOf(stage).length > 0 ||
    design.contracts.some((contract) => contract.state === "proposed") ||
    (record.approaches.length > 0 && record.choice === undefined)
  );
}

// stageToneOf is the current stage's tone: attention while the design waits on the owner, live otherwise.
export function stageToneOf(facts: DesignFacts): "attention" | "live" {
  return waitsOnOwner(facts) ? "attention" : "live";
}

// researchWords are the Research stage's words: while current how its steps stand ("3 back · 1 running · 1 blocked", or
// "3 scouts out" while all run, "starting" before any), and once passed what research found.
function researchWords(stage: DesignStage, current: boolean): string {
  const counts = researchCountsOf(stage);
  const total = counts.scouts + counts.reproductions;
  if (current) {
    if (total === 0) {
      return "starting";
    }
    if (counts.running === total && counts.scouts === total) {
      return `${plural(counts.running, "scout")} out`;
    }
    return [
      counts.returned === 0 ? "" : `${counts.returned} back`,
      counts.running === 0 ? "" : `${counts.running} running`,
      counts.blocked === 0 ? "" : `${counts.blocked} blocked`,
      counts.failed === 0 ? "" : counts.again > 0 ? `${counts.failed} failed, started again` : `${counts.failed} failed`,
    ]
      .filter((part) => part !== "")
      .join(" · ");
  }
  return [
    counts.scouts === 0 ? "" : plural(counts.scouts, "scout"),
    counts.reproductions === 0 ? "" : plural(counts.reproductions, "reproduction"),
    counts.notFound === 0 ? "" : `${counts.notFound} not found`,
    counts.blocked === 0 ? "" : `${counts.blocked} blocked`,
    counts.failed === 0 ? "" : `${counts.failed} failed`,
  ]
    .filter((part) => part !== "")
    .join(" · ");
}

// questionsWords are the Questions stage's words: asked and settled, the open one by its id, and once all are settled how
// many the Director settled.
function questionsWords(stage: DesignStage, log: readonly DesignLogLine[]): string {
  const total = stage.questions.length;
  const open = openQuestionsOf(stage);
  const settled = total - open.length;
  if (total === 0) {
    return "none asked";
  }
  if (settled === 0) {
    return `${total} asked · 0 settled`;
  }
  if (open.length === 0) {
    const byDirector = stage.questions.filter((question) => whoOf(question.maker?.kind ?? "") === "director").length;
    return byDirector === 0 ? `${total} settled` : `${total} settled · ${byDirector} by the Director`;
  }
  const only = open.length === 1 ? open[0] : undefined;
  const openPart =
    only === undefined
      ? `${open.length} open`
      : directorAnsweredLast(only, log)
        ? `Q${only.id}: the Director answered you`
        : `Q${only.id} open`;
  return `${settled} of ${total} settled · ${openPart}`;
}

// approachLetter is an approach's letter among those compared: A for the first.
function approachLetter(approaches: readonly DesignApproach[], approach: DesignApproach): string {
  return "ABCDEFGHIJ".charAt(approaches.indexOf(approach));
}

// designWords are the Design stage's words: the approaches compared and the recommended one by its letter until one is
// chosen, then the chosen one by name, and once passed with the count of contracts.
function designWords(record: DesignsGetResponse, contracts: readonly DesignContract[], current: boolean): string {
  const chosen = record.approaches.find((approach) => approach.seq === record.choice?.approach);
  const recommended = record.approaches.find((approach) => approach.recommended);
  let words = "";
  if (chosen !== undefined) {
    words = chosen.name;
  } else if (record.approaches.length > 0) {
    words = [
      plural(record.approaches.length, "approach", "approaches"),
      recommended === undefined ? "" : `${approachLetter(record.approaches, recommended)} recommended`,
    ]
      .filter((part) => part !== "")
      .join(" · ");
  }
  if (!current && contracts.length > 0) {
    return [words, plural(contracts.length, "contract")].filter((part) => part !== "").join(" · ");
  }
  return words;
}

// steelmanWords are the Steelman stage's words: discovery running with its clock, run again after a step that failed or
// came back blocked, blocked or failed with the pass still left, ready with no findings, and once it returned its findings
// and who decided them.
function steelmanWords(stage: DesignStage, current: boolean, now: number): string {
  const stand = passStandOf(stage, "discovery");
  switch (stand.kind) {
    case "none":
      return "";
    case "running":
      return stand.again === ""
        ? `discovery running · ${clockOf(stand.step, now)}`
        : `${stand.again === "blocked" ? "blocked" : "the step failed"} · running again`;
    case "blocked":
      return "blocked · the pass is still left";
    case "failed":
      return "the step failed · the pass is still left";
    case "used":
      break;
  }
  const counts = ledgerCountsOf(discoveryItemsOf(stage));
  if (counts.findings === 0) {
    return stand.verdict === "READY" ? "ready · no findings" : verdictWord(stand.verdict);
  }
  const findings = plural(counts.findings, "finding");
  if (counts.byDirector === counts.findings) {
    return current ? `${findings} · all handled by the Director` : `${findings} · all decided by the Director`;
  }
  if (!current) {
    return counts.byYou === 0 ? `discovery: ${findings}` : `discovery: ${findings} · ${counts.byYou} were yours`;
  }
  if (counts.open > 0) {
    return `${findings} · ${counts.findings - counts.open} handled · ${counts.open} ${counts.open === 1 ? "is" : "are"} yours`;
  }
  return `${findings} · all decided`;
}

// closureWords are the Closure stage's words: skipped and by whom, running with its clock, blocked or failed with the pass
// still left, and once it returned its verdict: ready, the findings still open by id, or the concerns it raised.
function closureWords(stage: DesignStage, log: readonly DesignLogLine[], now: number): string {
  if (stage.closureSkipped) {
    return `skipped by ${whoSkipped(log)}`;
  }
  const stand = passStandOf(stage, "closure");
  switch (stand.kind) {
    case "none":
      return "";
    case "running":
      return stand.again === "" ? `running · ${clockOf(stand.step, now)}` : `${stand.again === "blocked" ? "blocked" : "the step failed"} · running again`;
    case "blocked":
      return "blocked · the pass is still left";
    case "failed":
      return "the step failed · the pass is still left";
    case "used":
      break;
  }
  if (stand.verdict === "STILL_OPEN") {
    const open = stage.ledger.filter((item) => item.closureWord === "not_satisfied").map((item) => item.id);
    return open.length === 0 ? "still open" : `still open · ${open.join(", ")}`;
  }
  if (stand.verdict === "CHANGE_INDUCED_CONCERN") {
    return plural(closureItemsOf(stage).length, "concern");
  }
  return verdictWord(stand.verdict);
}

// proposedWords are the Proposed stage's words: how many are accepted of how many, those accepted for the owner by the
// Director, set aside or being revised, and once every contract has released, that too.
function proposedWords(facts: DesignFacts): string {
  const { design, record, gets } = facts;
  const contracts = design.contracts;
  const accepted = contracts.filter((contract) => contract.state === "accepted").length;
  const forYou = record.delegations.flatMap((delegation) => delegation.decisions).filter((decision) => decision.kind === "accept").length;
  const stands = contracts.map((contract) => standOf(contract, contracts, gets).key);
  const aside = stands.filter((key) => key === "aside").length;
  const revising = stands.filter((key) => key === "revising").length;
  const released = stands.filter((key) => key === "released").length;
  return [
    `${accepted} of ${contracts.length} accepted`,
    forYou === 0 ? "" : `${forYou} for you`,
    aside === 0 ? "" : `${aside} set aside`,
    revising === 0 ? "" : `${revising} being revised`,
    released > 0 && released === contracts.length ? `${released} released` : "",
  ]
    .filter((part) => part !== "")
    .join(" · ");
}

// stageWordsOf are the words under each stage of the strip: every stage reached and the current one, and Questions while
// Research is current with questions out. A stage with nothing to say has no entry, and the strip says "not reached" under
// a stage ahead.
export function stageWordsOf(facts: DesignFacts, reached: Reached): Partial<Record<StageName, string>> {
  const { record, stage, design, now } = facts;
  const at = reached === "done" ? stageNames.length : stageNames.indexOf(reached);
  const words: Partial<Record<StageName, string>> = {};
  const say = (name: StageName, text: string) => {
    if (text !== "") {
      words[name] = text;
    }
  };
  const index = (name: StageName) => stageNames.indexOf(name);
  if (at >= index("Research")) say("Research", researchWords(stage, at === index("Research")));
  if (at >= index("Questions") || stage.questions.length > 0) say("Questions", questionsWords(stage, record.log));
  if (at >= index("Design")) say("Design", designWords(record, design.contracts, at === index("Design")));
  if (at >= index("Steelman")) say("Steelman", steelmanWords(stage, at === index("Steelman"), now));
  if (at >= index("Closure")) say("Closure", closureWords(stage, record.log, now));
  if (at >= index("Proposed")) say("Proposed", proposedWords(facts));
  return words;
}

// ---------- section heads ----------

// researchNoteOf is the count beside Research's head: returned, failed, running (again, when it reruns a failed step) and
// blocked.
export function researchNoteOf(stage: DesignStage): string {
  const counts = researchCountsOf(stage);
  const running = counts.running - counts.again;
  return [
    counts.returned === 0 ? "" : `${counts.returned} returned`,
    counts.failed === 0 ? "" : `${counts.failed} failed`,
    counts.again === 0 ? "" : `${counts.again} running again`,
    running <= 0 ? "" : `${running} running`,
    counts.blocked === 0 ? "" : `${counts.blocked} blocked`,
  ]
    .filter((part) => part !== "")
    .join(" · ");
}

// steelmanNoteOf is the count beside the Steelman's head, and whether it is in attention: which passes are used, then
// the findings that wait on the owner (in attention), or how closure stands.
export function steelmanNoteOf(stage: DesignStage): { note: string; attention: boolean } {
  const discovery = passStandOf(stage, "discovery");
  const closure = passStandOf(stage, "closure");
  const waiting = waitingFindingsOf(stage).length;
  const used =
    discovery.kind === "used" && closure.kind === "used"
      ? "discovery and closure used"
      : discovery.kind === "used"
        ? "discovery used"
        : "";
  let rest = "";
  if (waiting > 0) {
    rest = `${plural(waiting, "finding")} ${waiting === 1 ? "waits" : "wait"} on you`;
  } else if (discovery.kind === "running") {
    rest = "discovery running";
  } else if (discovery.kind === "blocked") {
    rest = "discovery came back blocked";
  } else if (discovery.kind === "failed") {
    rest = "the discovery step failed";
  } else if (stage.closureSkipped) {
    rest = "closure skipped";
  } else if (closure.kind === "running") {
    rest = "closure running";
  } else if (closure.kind === "blocked") {
    rest = "closure came back blocked";
  } else if (closure.kind === "failed") {
    rest = "the closure step failed";
  } else if (closure.kind === "used") {
    rest =
      closure.verdict === "CHANGE_INDUCED_CONCERN"
        ? plural(closureItemsOf(stage).length, "concern")
        : verdictWord(closure.verdict);
  } else if (discovery.kind === "used") {
    rest = "closure left";
  }
  return { note: [used, rest].filter((part) => part !== "").join(" · "), attention: waiting > 0 };
}

// ---------- now, and what waits on you ----------

// Need is one line of what waits on the owner: its icon, the ids it concerns, the name it leads with in bold, its words,
// what pressing it does, and where it goes: a section or row of the page by its anchor, or a contract by its id.
export interface Need {
  icon: "question" | "doc" | "warn" | "plus" | "steel";
  ids: string[];
  bold: string;
  text: string;
  act: string;
  go: { anchor: string } | { contract: string };
}

// firstLine is a text's first line, which names a question in a line of its own.
export function firstLine(text: string): string {
  return text.split("\n")[0] ?? text;
}

// contractNeedOf is what a proposed contract waits on the owner for, from what its Contracts.Get leaves: nothing left,
// so accept it; decisions, led by the design question it carries; an added row to keep or strike; or a step that cannot be
// undone to read. A contract the stage is revising, or whose write the checks refused, waits on the Director, not him.
function contractNeedOf(contract: DesignContract, get: ContractsGetResponse | undefined, questions: readonly DesignQuestion[]): Need | null {
  const name = contractSlug(contract.id);
  const go = { contract: contract.id };
  if (get === undefined) {
    return { icon: "doc", ids: [], bold: name, text: " is proposed: read it", act: "Read", go };
  }
  const left = get.left;
  if (left.some((item) => item.kind === "revising" || item.kind === "refused")) {
    return null;
  }
  if (left.length === 0) {
    return { icon: "doc", ids: [], bold: name, text: " has nothing left: accept it", act: "Read", go };
  }
  const decisions = left.filter((item) => item.kind === "question" || item.kind === "decision");
  const additions = left.filter((item) => item.kind === "addition");
  const unread = left.filter((item) => item.kind === "not_shown");
  const also = [
    additions.length === 0 ? "" : additions.length === 1 ? "one added row" : `${countWord(additions.length)} added rows`,
    unread.length === 0 ? "" : unread.length === 1 ? "a step that cannot be undone" : `${countWord(unread.length)} steps that cannot be undone`,
  ].filter((part) => part !== "");
  if (decisions.length > 0) {
    const carried = questions.find((question) => decisions.some((item) => item.ref === `Q${question.id}`));
    const lead = decisions.length === 1 && carried !== undefined ? firstLine(carried.text) : plural(decisions.length, "decision");
    return {
      icon: "question",
      ids: decisions.map((item) => item.ref),
      bold: name,
      text: `: ${lead}${also.length === 0 ? "" : ` Also ${listWords(also)}`}`,
      act: "Read and decide",
      go,
    };
  }
  if (additions.length > 0) {
    return {
      icon: "plus",
      ids: additions.map((item) => item.ref),
      bold: name,
      text: `: ${listWords(also)}. ${additions.length === 1 ? "Keep it or strike it" : "Keep or strike each"}`,
      act: "Decide",
      go,
    };
  }
  return { icon: "warn", ids: [], bold: name, text: `: ${listWords(also)}, not read yet`, act: "Read", go };
}

// needsOf is what in the design waits on the owner, one line each with where to settle it: its open questions, under
// Questions; the findings that wait on him, in the ledger; and each proposed contract with what it leaves him.
export function needsOf(facts: DesignFacts): Need[] {
  const { design, stage, gets } = facts;
  const needs: Need[] = [];
  const open = openQuestionsOf(stage);
  if (open.length === 1) {
    const [only] = open;
    needs.push({
      icon: "question",
      ids: [`Q${only.id}`],
      bold: only.contract === "" ? "" : contractSlug(only.contract),
      text: only.contract === "" ? firstLine(only.text) : `: ${firstLine(only.text)}`,
      act: "Go to it",
      go: { anchor: `Q${only.id}` },
    });
  } else if (open.length > 1) {
    needs.push({
      icon: "question",
      ids: open.map((question) => `Q${question.id}`),
      bold: "",
      text: "each has its own box under Questions",
      act: "Go to them",
      go: { anchor: "questions" },
    });
  }
  const findings = waitingFindingsOf(stage);
  if (findings.length > 0) {
    needs.push({
      icon: "steel",
      ids: findings.map((item) => item.id),
      bold: "",
      text:
        findings.length === 1
          ? "a finding the steelman raised waits on you"
          : `${countWord(findings.length)} findings the steelman raised wait on you`,
      act: findings.length === 1 ? "Go to it" : "Go to them",
      go: { anchor: findings.length === 1 ? findings[0].id : "ledger" },
    });
  }
  for (const contract of design.contracts) {
    if (contract.state !== "proposed") {
      continue;
    }
    const need = contractNeedOf(contract, gets.get(contract.id), stage.questions);
    if (need !== null) {
      needs.push(need);
    }
  }
  return needs;
}

// sentenceOf joins clauses as a sentence: "a", "a and b", "a, b, and c" with the serial comma round 8's sentences use.
function sentenceOf(clauses: readonly string[]): string {
  if (clauses.length <= 2) {
    return `${capital(clauses.join(" and "))}.`;
  }
  return `${capital(`${clauses.slice(0, -1).join(", ")}, and ${clauses.at(-1)}`)}.`;
}

// isAre is the verb a count takes: is for one, are for more.
function isAre(count: number): string {
  return count === 1 ? "is" : "are";
}

// researchSentence says how research stands: which scouts are back, still reading, could not run or failed, then the
// questions open in the conversation.
function researchSentence(stage: DesignStage): string {
  const counts = researchCountsOf(stage);
  const clauses = [
    counts.returned === 0 ? "" : `${countWord(counts.returned)} ${counts.returned === 1 ? "scout is" : "scouts are"} back`,
    counts.running === 0 ? "" : `${countWord(counts.running)} ${isAre(counts.running)} still reading`,
    counts.blocked === 0 ? "" : `${countWord(counts.blocked)} could not run`,
    counts.failed === 0 ? "" : `${countWord(counts.failed)} failed before it reported`,
  ].filter((clause) => clause !== "");
  const research = clauses.length === 0 ? "No scout is out yet." : sentenceOf(clauses);
  const open = openQuestionsOf(stage).length;
  return open === 0
    ? research
    : `${research} ${capital(countWord(open))} ${open === 1 ? "question is" : "questions are"} open in the conversation.`;
}

// questionsSentence says how the questions stand: how many are settled, and the open ones, the one the Director answered
// in its thread named.
function questionsSentence(stage: DesignStage, log: readonly DesignLogLine[]): string {
  const open = openQuestionsOf(stage);
  const settled = stage.questions.length - open.length;
  const settledPart =
    settled === 0 ? "" : `${capital(countWord(settled))} ${settled === 1 ? "question is" : "questions are"} settled, each in its own thread.`;
  const only = open.length === 1 ? open[0] : undefined;
  let openPart = "";
  if (only !== undefined && directorAnsweredLast(only, log)) {
    openPart = `On Q${only.id} the Director answered you there, and it stays open until you say.`;
  } else if (open.length > 0) {
    openPart = `${capital(countWord(open.length))} ${open.length === 1 ? "is" : "are"} open, each with its own box here and in the conversation.`;
  }
  return [settledPart, openPart].filter((part) => part !== "").join(" ");
}

// steelmanSentence says how discovery stands: reading, failed or blocked with the pass still left, and once back, its
// findings, what the Director decided and what waits on the owner.
function steelmanSentence(stage: DesignStage): string {
  const stand = passStandOf(stage, "discovery");
  switch (stand.kind) {
    case "none":
      return "";
    case "running":
      return stand.again === ""
        ? "The steelman’s discovery is reading the drafts as one design."
        : `The steelman’s last discovery ${stand.again === "blocked" ? "came back blocked" : "failed before it returned"}, so the pass is still left. The Director has started it again.`;
    case "blocked":
      return "Discovery came back blocked. Nothing was examined, so the pass is still left.";
    case "failed":
      return "The steelman’s step failed before it returned. Nothing was read, and the pass is still left.";
    case "used":
      break;
  }
  const counts = ledgerCountsOf(discoveryItemsOf(stage));
  if (counts.findings === 0) {
    return "Discovery found nothing to change.";
  }
  const returned = `Discovery returned ${countWord(counts.findings)} ${counts.findings === 1 ? "finding" : "findings"}.`;
  const items = discoveryItemsOf(stage);
  const director = (disposition: string) =>
    items.filter((item) => item.disposition === disposition && whoOf(item.maker?.kind ?? "") === "director").length;
  const decided = [
    director("adopted") === 0 ? "" : `adopted ${countWord(director("adopted"))}`,
    director("rejected") === 0 ? "" : `rejected ${countWord(director("rejected"))}`,
    director("deferred") === 0 ? "" : `deferred ${countWord(director("deferred"))}`,
  ].filter((part) => part !== "");
  const directorPart = decided.length === 0 ? "" : `The Director ${listWords(decided)}.`;
  const waiting = waitingFindingsOf(stage).length;
  const rest =
    waiting > 0
      ? `${capital(countWord(waiting))} ${waiting === 1 ? "waits" : "wait"} on you.`
      : counts.open === 0
        ? "Every finding has its disposition."
        : "";
  return [returned, directorPart, rest].filter((part) => part !== "").join(" ");
}

// closureSentence says how closure stands: skipped with its reason, checking, blocked or failed, or what it came back with.
function closureSentence(stage: DesignStage, log: readonly DesignLogLine[]): string {
  if (stage.closureSkipped) {
    const reason = skipLineOf(log)?.words ?? "";
    const who = whoSkipped(log) === "you" ? "You" : "The Director";
    return reason === "" ? `${who} skipped closure.` : `${who} skipped closure: ${reason}`;
  }
  const stand = passStandOf(stage, "closure");
  switch (stand.kind) {
    case "none":
      return "";
    case "running":
      return "The steelman’s closure is checking the revisions against the ledger.";
    case "blocked":
      return "Closure came back blocked. Nothing was checked, so the pass is still left.";
    case "failed":
      return "The closure step failed before it returned. Nothing was read, and the pass is still left.";
    case "used":
      break;
  }
  switch (stand.verdict) {
    case "READY":
      return "Closure came back ready.";
    case "STILL_OPEN": {
      const open = stage.ledger.filter((item) => item.closureWord === "not_satisfied").length;
      return `Closure found ${countWord(Math.max(open, 1))} ${open === 1 || open === 0 ? "finding" : "findings"} still open.`;
    }
    case "CHANGE_INDUCED_CONCERN": {
      const concerns = closureItemsOf(stage).length;
      return `Closure raised ${countWord(Math.max(concerns, 1))} ${concerns <= 1 ? "concern" : "concerns"} about a revision.`;
    }
    default:
      return `Closure came back: ${verdictWord(stand.verdict)}.`;
  }
}

// proposedSentence says how the proposed contracts stand: how many are proposed or accepted, set aside, and that each is
// accepted on its own.
function proposedSentence(facts: DesignFacts): string {
  const contracts = facts.design.contracts;
  const proposed = contracts.filter((contract) => contract.state === "proposed");
  const accepted = contracts.filter((contract) => contract.state === "accepted").length;
  const aside = contracts.filter((contract) => contract.state === "set_aside").map((contract) => contractSlug(contract.id));
  let lead: string;
  if (contracts.length === 1 && proposed.length === 1) {
    lead = `${contractSlug(proposed[0].id)} is proposed.`;
  } else if (accepted === 0 && aside.length === 0) {
    lead = `All ${countWord(contracts.length)} contracts are proposed.`;
  } else {
    lead = `${capital(countWord(accepted))} of ${countWord(contracts.length)} contracts ${accepted === 1 ? "is" : "are"} accepted.`;
  }
  const asidePart = aside.length === 0 ? "" : `${listWords(aside)} ${aside.length === 1 ? "is" : "are"} set aside.`;
  const each = proposed.length === 0 ? "" : "Each is accepted on its own: here, or by saying so in the conversation.";
  return [lead, asidePart, each].filter((part) => part !== "").join(" ");
}

// doneSentence says how the epics of a design whose contracts are all accepted stand: released, building, ended with gaps,
// unable to start, waiting their turn; and once every one has released, that.
function doneSentence(facts: DesignFacts): string {
  const contracts = facts.design.contracts;
  const named = (...keys: StandKey[]) =>
    contracts.filter((contract) => keys.includes(standOf(contract, contracts, facts.gets).key)).map((contract) => contractSlug(contract.id));
  const released = named("released");
  if (released.length === contracts.length) {
    return "Every contract of this design has released.";
  }
  const verb = (names: string[], one: string, many: string) => `${listWords(names)} ${names.length === 1 ? one : many}`;
  const parts = [
    released.length === 0 ? "" : `${verb(released, "released", "released")}.`,
    named("gaps").length === 0 ? "" : `${verb(named("gaps"), "ended with gaps", "ended with gaps")}.`,
    named("blocked").length === 0 ? "" : `${verb(named("blocked"), "cannot start", "cannot start")}.`,
    named("building", "releasing").length === 0 ? "" : `${verb(named("building", "releasing"), "is building", "are building")}.`,
    named("waiting", "accepted").length === 0 ? "" : `${verb(named("waiting", "accepted"), "starts", "start")} when what it waits for has released.`,
  ].filter((part) => part !== "");
  const lead = contracts.length === 1 ? "Its contract is accepted." : `All ${countWord(contracts.length)} contracts are accepted.`;
  // A contract is named as it is written, lower case even where it starts a sentence, as round 8 names it.
  return [lead, ...parts].join(" ");
}

// nowSentenceOf is the Now section's sentence, composed from the record for the stage the design is at; and, when its
// conversation has ended, when it ended.
export function nowSentenceOf(facts: DesignFacts, reached: Reached, endedAt: number | null): string {
  const { stage, record } = facts;
  let sentence: string;
  switch (reached) {
    case "Research":
      sentence = researchSentence(stage);
      break;
    case "Questions":
      sentence = questionsSentence(stage, record.log);
      break;
    case "Design": {
      const recommended = record.approaches.find((approach) => approach.recommended);
      sentence =
        record.choice !== undefined
          ? "The approach is chosen. The Director is drafting."
          : recommended === undefined
            ? `The Director compared ${countWord(record.approaches.length)} approaches.`
            : `The Director compared ${countWord(record.approaches.length)} approaches and recommends ${recommended.name}. It goes on with that one unless you say otherwise.`;
      break;
    }
    case "Steelman":
      sentence = steelmanSentence(stage);
      break;
    case "Closure":
      sentence = closureSentence(stage, record.log);
      break;
    case "Proposed":
      sentence = proposedSentence(facts);
      break;
    case "done":
      sentence = doneSentence(facts);
      break;
  }
  if (endedAt === null) {
    return sentence;
  }
  return endedAt > 0
    ? `${sentence} The conversation that worked this design ended ${agoSentence(endedAt, facts.now)}.`
    : `${sentence} The conversation that worked this design has ended.`;
}

// agoSentence is how long ago something happened as a sentence says it: "just now", "five minutes ago", "two days ago",
// by the largest whole unit.
export function agoSentence(then: number, now: number): string {
  const seconds = Math.max(0, now - then);
  const units: [number, string][] = [
    [86_400, "day"],
    [3_600, "hour"],
    [60, "minute"],
  ];
  for (const [size, unit] of units) {
    const count = Math.floor(seconds / size);
    if (count >= 1) {
      return `${countWord(count)} ${count === 1 ? unit : `${unit}s`} ago`;
    }
  }
  return "just now";
}

// ---------- the log ----------

// Phrase is a part of a log line's sentence: plain words, an id in bold, or a command in code.
export type Phrase = { text: string } | { bold: string } | { code: string };

// LogLineWords is a log line as round 8 draws it: who made it, its sentence, and its reason under it (his words, quoted on
// his rail, or the Director's reason).
export interface LogLineWords {
  who: Who;
  sentence: Phrase[];
  reason: string;
}

// slugsOf are a line's contract ids as their short names.
function slugsOf(ids: readonly string[]): string {
  return listWords(ids.map(contractSlug));
}

// boldIds are a line's ids each in bold, listed as a sentence lists them.
function boldIds(ids: readonly string[]): Phrase[] {
  const phrases: Phrase[] = [];
  ids.forEach((id, index) => {
    if (index > 0) {
      phrases.push({ text: index === ids.length - 1 ? " and " : ", " });
    }
    phrases.push({ bold: id });
  });
  return phrases;
}

// dispositionVerbs are the verb each disposition is told with.
const dispositionVerbs: Readonly<Record<string, string>> = {
  adopted: "Adopted",
  rejected: "Rejected",
  deferred: "Deferred",
  open: "Reopened",
};

// logLineWordsOf is a log line as a sentence with its ids in bold, by what it records, and its reason: his words for a line
// he made, the Director's reason for one it made. A line whose what this does not know says its what with its ids.
export function logLineWordsOf(line: DesignLogLine, record: DesignsGetResponse): LogLineWords {
  const who = whoOf(line.maker?.kind ?? "");
  const stage = record.stage;
  const forYou = who === "director" ? " for you" : "";
  const id = line.ids[0] ?? "";
  let sentence: Phrase[];
  let reason = line.words;
  const revised = /^revised to version (\d+)$/.exec(line.what);
  switch (line.what) {
    case "asked": {
      const asked: Phrase[] = line.ids.length === 0 ? [{ text: "Asked a question" }] : [{ text: "Asked " }, ...boldIds(line.ids)];
      sentence = [...asked, { text: line.words === "" ? "." : `: ${firstLine(line.words)}` }];
      reason = "";
      break;
    }
    case "answered": {
      const question = stage?.questions.find((candidate) => `Q${candidate.id}` === id);
      const answer = question?.answer ?? line.words;
      sentence = [{ text: "Settled " }, { bold: id }, { text: `: ${answer}.` }];
      if (question?.accepted === true && who === "you") {
        sentence.push({ text: " You accepted the recommendation." });
        reason = "";
      } else if (who === "you") {
        const quote = question?.maker?.kind === "owner_conversation" ? question.maker.quote : "";
        reason = quote !== "" && quote !== answer ? quote : "";
      }
      break;
    }
    case "approach recorded":
      sentence = [{ text: `Recorded an approach: ${line.words}.` }];
      reason = "";
      break;
    case "approach chosen": {
      const approach = record.approaches.find((candidate) => String(candidate.seq) === id);
      sentence = [{ text: `Chose the approach${forYou}: ${approach?.name ?? id}.` }];
      break;
    }
    case "delegated":
      sentence = [{ text: "Delegated this design’s decisions to the Director." }];
      break;
    case "disposed": {
      const item = stage?.ledger.find((candidate) => candidate.id === id);
      const verb = dispositionVerbs[item?.disposition ?? ""] ?? "Decided";
      sentence = [{ text: `${verb} ` }, ...boldIds(line.ids), { text: `${forYou}.` }];
      break;
    }
    case "kept":
      sentence = [{ text: "Kept " }, { bold: id }, { text: `${forYou}.` }];
      break;
    case "struck": {
      const removed = line.ids.slice(1);
      sentence = [{ text: "Struck " }, { bold: id }, { text: forYou }];
      if (removed.length > 0) {
        sentence.push({ text: "; " }, ...boldIds(removed), { text: removed.length === 1 ? " goes with it." : " go with it." });
      } else {
        sentence.push({ text: "." });
      }
      break;
    }
    case "row written":
      sentence = [{ text: "Wrote " }, ...boldIds(line.ids), { text: "." }];
      break;
    case "row removed":
      sentence = [{ text: "Removed " }, ...boldIds(line.ids), { text: "." }];
      break;
    case "research started":
      sentence = [{ text: `Sent a scout: ${line.words}` }];
      reason = "";
      break;
    case "reproduce started":
      sentence = [{ text: "Started a reproduction: " }, { code: line.words }];
      reason = "";
      break;
    case "closure skipped":
      sentence = [{ text: `Skipped the steelman’s closure${forYou}.` }];
      break;
    case "steelman started": {
      const step = stage?.steps.find((candidate) => candidate.step === id);
      sentence = [{ text: step?.kind === "closure" ? "Started the steelman’s closure." : "Started the steelman’s discovery." }];
      break;
    }
    case "continued":
      sentence = [{ text: "Continued the design in a new conversation." }];
      reason = "";
      break;
    case "drafted":
      sentence = [{ text: `Drafted ${slugsOf(line.ids)}.` }];
      break;
    case "proposed":
      sentence = [{ text: `Proposed ${slugsOf(line.ids)}.` }];
      break;
    case "refused":
      sentence = [{ text: `The checks refused a write to ${slugsOf(line.ids)}.` }];
      break;
    case "accepted":
      sentence = [{ text: `Accepted ${slugsOf(line.ids)}${forYou}.` }];
      break;
    case "set aside":
      sentence = [{ text: `Set ${slugsOf(line.ids)} aside${forYou}.` }];
      break;
    case "reopened":
      sentence = [{ text: `Reopened ${slugsOf(line.ids)}${forYou}.` }];
      break;
    default:
      sentence =
        revised === null
          ? [{ text: `${capital(line.what)}${line.ids.length === 0 ? "" : " "}` }, ...boldIds(line.ids), { text: "." }]
          : [{ text: `Revised ${slugsOf(line.ids)} to v${revised[1]}.` }];
  }
  return { who, sentence, reason };
}

// doneLogLines is how many of a done design's newest log lines are drawn before the fold.
export const doneLogLines = 5;

// logShownOf is how many of a log's newest lines are drawn: every line while the design is being worked, and once it is
// done (every contract accepted) the newest five, with the rest folded behind "N earlier" (round 8, design-epics-*).
export function logShownOf(lines: number, done: boolean): number {
  return done ? Math.min(lines, doneLogLines) : lines;
}

// ---------- the delegation ----------

// DecidedKind is one kind of decision the Director made for the owner, as "Decided for you" lists them: its heading, and
// the decision kinds of the record (internal/store/delegations.go) it holds.
export interface DecidedKind {
  name: string;
  kinds: readonly string[];
}

// decidedKinds are the tables of "Decided for you", in round 8's order, then the two kinds of decision round 8's scenarios
// did not draw: an approach it chose, and closure it skipped. No decision made for him is left out.
export const decidedKinds: readonly DecidedKind[] = [
  { name: "Questions it settled", kinds: ["answer"] },
  { name: "Findings it decided", kinds: ["disposition"] },
  { name: "Added rows it kept or struck", kinds: ["keep", "strike"] },
  { name: "Contracts it accepted or set aside", kinds: ["accept", "set_aside"] },
  { name: "Approaches it chose", kinds: ["choice"] },
  { name: "Passes it skipped", kinds: ["closure_skip"] },
];

// delegatedDidOf says what the Director did under the owner's delegations: how many questions it settled, findings it
// decided, added rows it kept or struck and contracts it accepted, or that nothing is decided under them yet.
export function delegatedDidOf(record: DesignsGetResponse): string {
  const decisions = record.delegations.flatMap((delegation) => delegation.decisions);
  if (decisions.length === 0) {
    return "Nothing is decided under it yet.";
  }
  const count = (...kinds: string[]) => decisions.filter((decision) => kinds.includes(decision.kind)).length;
  const parts = [
    count("answer") === 0 ? "" : `settled ${countWord(count("answer"))} ${count("answer") === 1 ? "question" : "questions"}`,
    count("disposition") === 0 ? "" : `decided ${countWord(count("disposition"))} ${count("disposition") === 1 ? "finding" : "findings"}`,
    count("keep", "strike") === 0
      ? ""
      : `kept or struck ${countWord(count("keep", "strike"))} added ${count("keep", "strike") === 1 ? "row" : "rows"}`,
    count("accept") === 0 ? "" : `accepted ${countWord(count("accept"))} ${count("accept") === 1 ? "contract" : "contracts"}`,
    count("choice") === 0 ? "" : "chose the approach",
    count("closure_skip") === 0 ? "" : "skipped closure",
  ].filter((part) => part !== "");
  return `Under it the Director ${listWords(parts)}.`;
}
