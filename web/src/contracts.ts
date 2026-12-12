// The rules and words a contract shares across its page, its band, the transcript block and the dock: what is left to
// settle, when Accept is offered, the record line and who made each change, the length meter, the band's words for the
// design and each of its contracts, what a contract starts after, the rating tones and the About message.

import type {
  ContractDecision,
  ContractLeft,
  ContractLength,
  ContractRowWrite,
  ContractStateChange,
  ContractsGetResponse,
  ContractVersion,
  ContractWorking,
} from "./gen/orrery/v1/contracts_pb";
import type { Design, DesignContract, DesignDelegation, DesignStep, RecordMaker } from "./gen/orrery/v1/designs_pb";
import type { MeterStat } from "./meter";
import { clock } from "./reader";

// RowAbout is the row a dock About concerns: the row's name across its design, which is its contract's short name and
// its id ("office-alerts R4"), and the text it shows.
export interface RowAbout {
  id: string;
  text: string;
}

// rowName is a row's name across its design: its contract's short name, then its id, as "office-alerts R4".
export function rowName(contractId: string, row: string): string {
  return `${contractSlug(contractId)} ${row}`;
}

// contractSlug is a contract's id past its last slash: "tidepool/tide-alerts" is "tide-alerts". A design's short name
// is read the same way from its id.
export function contractSlug(id: string): string {
  return id.slice(id.lastIndexOf("/") + 1);
}

// newestVersion is the last of a Get's versions, which come oldest first.
export function newestVersion(get: ContractsGetResponse): ContractVersion | undefined {
  return get.versions.at(-1);
}

// concernedRows is the row of every open decision that names one.
export function concernedRows(decisions: readonly ContractDecision[]): Set<string> {
  return new Set(
    decisions.filter((decision) => decision.answer === "" && decision.row !== "").map((decision) => decision.row),
  );
}

// The kinds of what is left, as Contracts.Get names them.
const leftQuestion = "question";
const leftDecision = "decision";
const leftAddition = "addition";
const leftRefused = "refused";
const leftRevising = "revising";
const leftNotShown = "not_shown";

// Left is what a contract still asks before it can be accepted, from its Get's left, grouped: the decisions it carries
// (the design's questions and its own decisions) and the additions not yet kept or struck, each by id; whether a release
// step is not yet shown; whether a working copy is being written; and the fields of a refused write.
export interface Left {
  decisions: string[];
  additions: string[];
  unshown: string[];
  revising: boolean;
  refused: string[];
}

// leftOf groups a Get's left, in the order the server gives each kind.
export function leftOf(left: readonly ContractLeft[]): Left {
  const of = (...kinds: string[]) => left.filter((item) => kinds.includes(item.kind)).map((item) => item.ref);
  return {
    decisions: of(leftQuestion, leftDecision),
    additions: of(leftAddition),
    unshown: of(leftNotShown),
    revising: left.some((item) => item.kind === leftRevising),
    refused: of(leftRefused),
  };
}

// counted words a count of things: "1 decision" or "2 decisions".
function counted(count: number, one: string, many: string): string {
  return `${count} ${count === 1 ? one : many}`;
}

// leftWords words each thing left, as the foot lists it: the decisions and the added rows with their ids, then the
// irreversible section to read, then a working copy being written and a refused write. A contract with nothing left has
// no words.
export function leftWords(left: Left): string[] {
  const words: string[] = [];
  if (left.decisions.length > 0) {
    words.push(`${counted(left.decisions.length, "decision", "decisions")} (${left.decisions.join(", ")})`);
  }
  if (left.additions.length > 0) {
    words.push(`${counted(left.additions.length, "added row", "added rows")} (${left.additions.join(", ")})`);
  }
  if (left.unshown.length > 0) {
    words.push("read “can’t be undone”");
  }
  if (left.revising) {
    words.push("the version being written");
  }
  if (left.refused.length > 0) {
    words.push(`the refused ${left.refused.join(", ")}`);
  }
  return words;
}

// leftSentence is the foot's sentence for the things left: how many, each, and that each can be said in the
// conversation.
export function leftSentence(words: readonly string[]): string {
  return `${words.length} left: ${words.join("; ")}. Each can be said in the conversation.`;
}

// nothingLeft is whether a Get leaves nothing to settle.
export function nothingLeft(get: ContractsGetResponse): boolean {
  return get.left.length === 0;
}

// acceptable is whether Accept is offered for the version drawn: the contract is proposed, the drawn version is the
// newest, nothing is left to settle by its Get, and nothing is being sent. What is left is the server's, so an open
// decision, a carried question, an addition neither kept nor struck, an unshown irreversible step, a working copy and a
// refused write each keep Accept closed.
export function acceptable(get: ContractsGetResponse, drawn: bigint, sending: boolean): boolean {
  const contract = get.contract;
  const newest = newestVersion(get);
  if (contract === undefined || newest === undefined) {
    return false;
  }
  if (sending || contract.state !== "proposed" || newest.version !== drawn) {
    return false;
  }
  return nothingLeft(get);
}

// AcceptStep is what the Accept press does after its re-read: send the Accept, or redraw the newer answer instead.
export type AcceptStep = { kind: "send" } | { kind: "redraw"; get: ContractsGetResponse };

// acceptStep sends the Accept only while the contract is still proposed at the version drawn.
export function acceptStep(drawn: bigint, reread: ContractsGetResponse): AcceptStep {
  const contract = reread.contract;
  if (contract !== undefined && contract.state === "proposed" && contract.version === drawn) {
    return { kind: "send" };
  }
  return { kind: "redraw", get: reread };
}

// workingOf is the working copy a Get carries, or undefined when the contract has none.
export function workingOf(get: ContractsGetResponse): ContractWorking | undefined {
  return get.working;
}

// refusalsOf is the refusals the newest version has not answered: those of a version newer than the newest stored one,
// oldest first. A contract with no version yet has every refusal unanswered.
export function refusalsOf(get: ContractsGetResponse): ContractsGetResponse["refusals"] {
  const newest = newestVersion(get)?.version ?? 0n;
  return get.refusals.filter((refusal) => refusal.version > newest);
}

// Pass is the steelman pass that read a version: closure, discovery, a pass the design's record does not name, or none.
export type Pass = "closure" | "discovery" | "a pass" | "";

// passOf is the steelman pass that read a version, from the ids of the steps that read it and the design's steps: closure
// when a closure step read it, else discovery, else "a pass" when a step the steps do not name read it, else none.
export function passOf(readBy: readonly string[], steps: readonly DesignStep[]): Pass {
  const kinds = readBy.map((id) => steps.find((step) => step.step === id)?.kind ?? "");
  if (kinds.includes("closure")) {
    return "closure";
  }
  if (kinds.includes("discovery")) {
    return "discovery";
  }
  return readBy.length > 0 ? "a pass" : "";
}

// passWords is the versions table's steelman words for a pass: which pass read the version, or that none did.
export function passWords(pass: Pass): string {
  switch (pass) {
    case "closure":
      return "read by closure";
    case "discovery":
      return "read by discovery";
    case "a pass":
      return "read by a steelman pass";
    default:
      return "no pass read it";
  }
}

// lastChange is the last state change to the state given; the states come oldest first.
function lastChange(states: readonly ContractStateChange[], state: string): ContractStateChange | undefined {
  return states.filter((change) => change.state === state).at(-1);
}

// reopenedOf is the reopen that the contract's last state change is, with the set-aside it reopened: a proposed change
// that follows a set-aside, made after the newest version was stored. A contract whose last change is anything else, or
// that a newer version has proposed again since, was not just reopened.
export function reopenedOf(
  get: ContractsGetResponse,
): { aside: ContractStateChange; reopen: ContractStateChange } | undefined {
  const newest = newestVersion(get);
  const reopen = get.states.at(-1);
  const aside = get.states.at(-2);
  if (newest === undefined || reopen === undefined || aside === undefined) {
    return undefined;
  }
  if (reopen.state !== "proposed" || aside.state !== "set_aside" || reopen.time < newest.time) {
    return undefined;
  }
  return { aside, reopen };
}

// recordWords is the decision line's record words. Proposed: the version and when, then the steelman pass that read it
// before it was proposed ("v1 · proposed 15:03, after the steelman’s closure"), or that none read it ("v2 · proposed
// 15:07 · no steelman pass read v2"); just reopened: when it was set aside and reopened. Accepted or set aside: the
// version and when. Not proposed yet, with a refusal: when the checks refused it.
export function recordWords(get: ContractsGetResponse, steps: readonly DesignStep[]): string {
  const contract = get.contract;
  const newest = newestVersion(get);
  if (newest === undefined) {
    const refused = get.refusals.at(-1);
    return refused === undefined ? "not proposed yet" : `not proposed · refused ${clock(refused.time)}`;
  }
  const state = contract?.state ?? "proposed";
  if (state === "accepted" || state === "set_aside") {
    const change = lastChange(get.states, state);
    const verb = state === "accepted" ? "accepted" : "set aside";
    return change === undefined ? `v${newest.version} · ${verb}` : `v${change.version} · ${verb} ${clock(change.time)}`;
  }
  const reopened = reopenedOf(get);
  if (reopened !== undefined) {
    return `v${newest.version} · set aside ${clock(reopened.aside.time)} · reopened ${clock(reopened.reopen.time)}`;
  }
  const pass = passOf(newest.readBy, steps);
  const proposed = `v${newest.version} · proposed ${clock(newest.time)}`;
  if (pass === "") {
    return `${proposed} · no steelman pass read v${newest.version}`;
  }
  return pass === "a pass" ? `${proposed}, after a steelman pass` : `${proposed}, after the steelman’s ${pass}`;
}

// ByMark is who made a change of a contract and the evidence it rests on, as the page draws it: you or the Director;
// the verb; when; where, for a change you made in the conversation; and the words, yours quoted, or the Director's
// reason with the words of yours it decided under.
export interface ByMark {
  who: "you" | "director";
  verb: string;
  at: string;
  where: string;
  words: string;
  // via is where the change was made, as the foot says it: "the app", "the conversation", or none for the Director's.
  via: string;
}

// delegationTime is when the owner gave the words a decision made for him rests on: the time of the design's delegation
// whose message holds them, or "" when no delegation the design holds does.
function delegationTime(words: string, delegations: readonly DesignDelegation[]): string {
  const delegation = delegations.find((candidate) => words !== "" && candidate.message.includes(words));
  return delegation === undefined ? "" : clock(delegation.time);
}

// directorWords is what the Director says for a change it made for the owner: that it was for him, under which of his
// words and when he gave them, then its reason.
function directorWords(maker: RecordMaker, delegations: readonly DesignDelegation[]): string {
  const when = delegationTime(maker.delegation, delegations);
  const under =
    maker.delegation === ""
      ? "for you"
      : `for you, under your words${when === "" ? "" : ` of ${when}`}: “${maker.delegation}”`;
  if (maker.reason === "") {
    return under;
  }
  // A quote that ends its own sentence needs no stop after it before the reason.
  return /[.!?]$/.test(maker.delegation) ? `${under} ${maker.reason}` : `${under}. ${maker.reason}`;
}

// markOf is who made a change, from its maker: you in the app, you in the conversation with the words you said there, or
// the Director for you, with its reason and your words of delegation. A change recorded with no maker reads from whether
// the owner made it: the owner is you in the app, and anything else is the Director, never "the session".
function markOf(
  maker: RecordMaker | undefined,
  owner: boolean,
  time: bigint,
  words: string,
  verb: string,
  delegations: readonly DesignDelegation[],
): ByMark {
  const at = clock(time);
  switch (maker?.kind ?? (owner ? "owner_serve" : "conversation")) {
    case "owner_serve":
      return { who: "you", verb, at, where: "", words, via: "the app" };
    case "owner_conversation":
      return {
        who: "you",
        verb,
        at,
        where: "in the conversation",
        words: maker?.quote !== undefined && maker.quote !== "" ? maker.quote : words,
        via: "the conversation",
      };
    default:
      return {
        who: "director",
        verb,
        at,
        where: "",
        words: maker === undefined ? words : directorWords(maker, delegations),
        via: "",
      };
  }
}

// byMarkOf is who made a state change of a contract, from its maker, with the words it was made with.
export function byMarkOf(change: ContractStateChange, verb: string, delegations: readonly DesignDelegation[]): ByMark {
  return markOf(change.maker, change.by === "owner", change.time, change.words, verb, delegations);
}

// writeMark is who made a write to a row, a keep or a strike of an addition, from its maker, with its words.
export function writeMark(write: ContractRowWrite, verb: string, delegations: readonly DesignDelegation[]): ByMark {
  return markOf(write.maker, false, write.time, write.words, verb, delegations);
}

// changeMark is the by-mark of the last change of a Get to the state given, or undefined when it has none.
export function changeMark(
  get: ContractsGetResponse,
  state: "accepted" | "set_aside" | "proposed",
  verb: string,
  delegations: readonly DesignDelegation[],
): ByMark | undefined {
  const change = lastChange(get.states, state);
  return change === undefined ? undefined : byMarkOf(change, verb, delegations);
}

// statePill is the words of a contract's state.
export function statePill(state: string): string {
  switch (state) {
    case "proposed":
      return "proposed · waits for you";
    case "accepted":
      return "accepted";
    case "set_aside":
      return "set aside";
    default:
      return state;
  }
}

// ratingTone is the tone a rating takes: limited is grey, serious yellow and severe red.
export function ratingTone(rating: string): "" | "live" | "bad" {
  if (rating === "severe") {
    return "bad";
  }
  if (rating === "serious") {
    return "live";
  }
  return "";
}

// lengthBarLines is the length the meter's bar is full at: past the strong warning, by as much again as the warning is
// below it, so a contract at the strong warning fills most of the bar and one past it fills the rest.
function lengthBarLines(length: ContractLength): number {
  return Number(length.strong) + Number(length.strong - length.warn);
}

// lengthStatOf is a contract's length as the decision line's meter draws it, from the length its Get carries: its lines,
// with "long" from the warning threshold and "very long" from the strong one, at ok, warn or crit; the bar filled to the
// lines against the full bar; and the title that says what is counted and that length never refuses.
export function lengthStatOf(length: ContractLength): { stat: MeterStat; title: string } {
  const lines = Number(length.lines);
  const level = length.lines >= length.strong ? "crit" : length.lines >= length.warn ? "warn" : "ok";
  const words = level === "crit" ? " · very long" : level === "warn" ? " · long" : "";
  const full = lengthBarLines(length);
  const percent = full > 0 ? Math.min(100, Math.round((100 * lines) / full)) : 0;
  return {
    stat: { label: "length", value: `${lines} lines${words}`, percent, level },
    title: `${lines} lines of rows and prose above the checks. Long from ${length.warn}, very long from ${length.strong}; never refused.`,
  };
}

// aboutMessage is the message sent with a row's About: the row's name and text, then the draft.
export function aboutMessage(about: RowAbout, draft: string): string {
  return `About ${about.id}: ${about.text}\n\n${draft}`;
}

// ChipTone is the tone a contract's state takes in the band and the decision line.
export type ChipTone = "" | "attention" | "live" | "bad" | "ok" | "engine";

// ChipState is where a contract of a design stands, in the band's short words, and its tone.
export interface ChipState {
  word: string;
  tone: ChipTone;
}

// shippedPhases are the phases an epic ends in having shipped; lostPhases those it ends in without shipping.
const shippedPhases = ["released", "done", "closed_shipped"];
const lostPhases = ["ended_with_gaps", "closed_abandoned", "closed_superseded"];

// numberWords names the small counts a band chip says in words.
const numberWords = ["no", "one", "two", "three", "four", "five", "six", "seven", "eight", "nine"];

// predecessorsOf is the contracts of the design a contract starts after, by the ids its after names, in its order.
function predecessorsOf(contract: DesignContract, design: Design): DesignContract[] {
  return contract.after.flatMap((id) => design.contracts.filter((candidate) => candidate.id === id));
}

// lost is whether a contract will not ship: set aside, or its epic ended without shipping.
function lost(contract: DesignContract): boolean {
  return contract.state === "set_aside" || lostPhases.includes(contract.epicPhase);
}

// epicState is where an accepted contract's epic stands, by its phase: waiting its turn after the contracts it starts
// after, or unable to start when one of them will not ship; building; releasing; released; ended with gaps; stopped. A
// held epic waits for each contract it starts after that has not shipped, and for each draft, which the design's
// contracts do not hold and which has no epic to ship.
function epicState(contract: DesignContract, design: Design): ChipState {
  const phase = contract.epicPhase;
  if (phase === "held") {
    const before = predecessorsOf(contract, design);
    if (before.some(lost)) {
      return { word: "cannot start", tone: "attention" };
    }
    const waiting = contract.after.filter((id) => {
      const predecessor = design.contracts.find((candidate) => candidate.id === id);
      return predecessor === undefined || !shippedPhases.includes(predecessor.epicPhase);
    });
    if (waiting.length === 1) {
      return { word: `waits for ${contractSlug(waiting[0])}`, tone: "" };
    }
    return { word: waiting.length > 1 ? `waits for ${numberWords[waiting.length] ?? waiting.length}` : "waits its turn", tone: "" };
  }
  if (shippedPhases.includes(phase)) {
    return { word: "released", tone: "ok" };
  }
  if (phase === "ended_with_gaps") {
    return { word: "ended with gaps", tone: "attention" };
  }
  if (phase === "stopped" || phase === "closed_abandoned" || phase === "closed_superseded") {
    return { word: "stopped", tone: "" };
  }
  if (phase === "clean" || phase === "releasing") {
    return { word: "releasing", tone: "engine" };
  }
  return { word: "building", tone: "live" };
}

// proposedState is where a proposed contract stands, from its own Get when one was read: refused by the checks while a
// refusal is unanswered, being revised while a working copy is written, "proposed · nothing left" when nothing is left
// to settle, and proposed otherwise or with no Get.
export function proposedState(get: ContractsGetResponse | undefined): ChipState {
  if (get === undefined) {
    return { word: "proposed", tone: "attention" };
  }
  if (refusalsOf(get).length > 0) {
    return { word: "refused by the checks", tone: "bad" };
  }
  if (get.working !== undefined) {
    return { word: "being revised", tone: "live" };
  }
  return nothingLeft(get) ? { word: "proposed · nothing left", tone: "attention" } : { word: "proposed", tone: "attention" };
}

// chipStateOf is where a contract of a design stands, as its band chip says it: proposed, from its Get when one was
// read; set aside; accepted with no epic yet; or its epic's state once it has one.
export function chipStateOf(
  contract: DesignContract,
  design: Design,
  get: ContractsGetResponse | undefined,
): ChipState {
  if (contract.state === "set_aside") {
    return { word: "set aside", tone: "" };
  }
  if (contract.state === "accepted") {
    return contract.epicPhase === "" ? { word: "accepted", tone: "ok" } : epicState(contract, design);
  }
  return proposedState(get);
}

// byPosition orders a design's contracts by their place in its start order.
export function byPosition(left: DesignContract, right: DesignContract): number {
  if (left.position === right.position) {
    return 0;
  }
  return left.position < right.position ? -1 : 1;
}

// DesignWords is the band pin's words for a design: where its contracts stand, and what it waits on its owner for.
export interface DesignWords {
  words: string;
  blocker: string;
}

// waitsOnYou is whether a contract's chip says it waits on its owner: proposed, with or without anything left, since
// Accept is his.
function waitsOnYou(state: ChipState): boolean {
  return state.word === "proposed" || state.word === "proposed · nothing left";
}

// designWordsOf is the band pin's words for a design, from where each of its contracts stands. While any is proposed:
// "proposed · A of N accepted", N being the contracts not set aside. Once none is: a count of each state, as "1 released
// · 2 building · 1 waits". The blocker names what waits on its owner: each contract, one by name, or how many.
export function designWordsOf(design: Design, states: ReadonlyMap<string, ChipState>): DesignWords {
  const contracts = design.contracts;
  const open = contracts.filter((contract) => contract.state !== "set_aside");
  const accepted = open.filter((contract) => contract.state === "accepted").length;
  const stateOf = (contract: DesignContract): ChipState =>
    states.get(contract.id) ?? chipStateOf(contract, design, undefined);
  const waiting = open.filter((contract) => contract.state === "proposed" && waitsOnYou(stateOf(contract)));
  let blocker = "";
  if (waiting.length > 1 && waiting.length === open.length) {
    blocker = "each contract has something for you";
  } else if (waiting.length === 1) {
    blocker = `${contractSlug(waiting[0].id)} waits for you`;
  } else if (waiting.length > 1) {
    blocker = `${waiting.length} contracts wait for you`;
  }
  if (open.some((contract) => contract.state === "proposed")) {
    return { words: `proposed · ${accepted} of ${open.length} accepted`, blocker };
  }
  const tally = new Map<string, number>();
  for (const contract of contracts) {
    const word = tallyWord(stateOf(contract).word);
    tally.set(word, (tally.get(word) ?? 0) + 1);
  }
  const words = [...tally].map(([word, count]) => `${count} ${word === "waits" && count > 1 ? "wait" : word}`);
  return { words: words.join(" · "), blocker };
}

// tallyWord is the word a chip's state is counted under in the pin: every wait is counted as one "waits".
function tallyWord(word: string): string {
  return word.startsWith("waits") ? "waits" : word;
}

// AfterChip is one contract another starts after: its short name, the reason it starts after it ("" when none is given),
// and whether the wait is met (its epic shipped) or broken (it will not ship).
export interface AfterChip {
  id: string;
  name: string;
  reason: string;
  met: boolean;
  broken: boolean;
}

// afterChipsOf is what a contract of a design starts after, as chips in its after's order, each with the reason its
// startsAfter gives. A draft, which the design's contracts do not hold, is named by its id, neither met nor broken.
export function afterChipsOf(contract: DesignContract, design: Design): AfterChip[] {
  return contract.after.map((id) => {
    const predecessor = design.contracts.find((candidate) => candidate.id === id);
    return {
      id,
      name: contractSlug(id),
      reason: contract.startsAfter.find((starts) => starts.after === id)?.reason ?? "",
      met: predecessor !== undefined && shippedPhases.includes(predecessor.epicPhase),
      broken: predecessor !== undefined && lost(predecessor),
    };
  });
}

// asideSentence is what setting a contract aside does, as its form says it: nothing is built from it and it keeps its
// versions, then what follows for the design's contracts that start after it, or that none does.
export function asideSentence(id: string, design: Design | undefined): string {
  const lead = "Nothing is built from it. It keeps its versions and your words, and Reopen proposes it again.";
  if (design === undefined) {
    return lead;
  }
  const others = design.contracts.filter((contract) => contract.id !== id && contract.state !== "set_aside");
  const after = others.filter((contract) => contract.after.includes(id)).map((contract) => contractSlug(contract.id));
  if (after.length === 0) {
    if (others.length === 0) {
      return lead;
    }
    const count = others.length === 1 ? "The other contract does not" : `The other ${numberWords[others.length] ?? others.length} contracts do not`;
    return `${lead} ${count} start after it.`;
  }
  const names = after.length === 1 ? after[0] : `${after.slice(0, -1).join(", ")} and ${after.at(-1)}`;
  const verb = after.length === 1 ? "starts" : "start";
  return `${lead} ${names} ${verb} after it, and cannot start while it is set aside.`;
}
