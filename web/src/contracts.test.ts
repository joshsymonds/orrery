import assert from "node:assert/strict";
import { test } from "node:test";

import { create } from "@bufbuild/protobuf";

import {
  aboutMessage,
  acceptable,
  acceptStep,
  afterChipsOf,
  asideSentence,
  byMarkOf,
  chipStateOf,
  concernedRows,
  designWordsOf,
  leftOf,
  leftSentence,
  leftWords,
  lengthStatOf,
  passOf,
  passWords,
  type RowAbout,
  ratingTone,
  recordWords,
  refusalsOf,
  reopenedOf,
  rowName,
  statePill,
  writeMark,
} from "./contracts";
import { at } from "./fixtures/clock";
import {
  accepting,
  acceptedIn,
  closureStep,
  delegation,
  discoveryStep,
  feedId,
  forYou,
  historyId,
  inTheApp,
  inTheConversation,
  leftItem,
  officeGet,
  officeId,
  officeLeft,
  officeLength,
  pilotsId,
  reopening,
  settingAside,
  tideDesign,
  tideSteps,
} from "./fixtures/contractdesign";
import { type ContractDecision, ContractDecisionSchema, ContractRowWriteSchema } from "./gen/orrery/v1/contracts_pb";
import { clock } from "./reader";

// decision is one decision of a version: open while its answer is "", and it concerns the row given.
function decision(id: string, row: string, answer = ""): ContractDecision {
  return create(ContractDecisionSchema, { id, question: `Question ${id}?`, options: ["yes", "no"], recommendation: "yes", row, answer });
}

test("ContractActions: Accept is offered for the newest proposed version only when the server leaves nothing", () => {
  assert.equal(acceptable(officeGet({ left: [] }), 1n, false), true);
  assert.equal(acceptable(officeGet(), 1n, false), false, "Q3, A1 and the unshown steps are left");
});

test("ContractActions: an addition neither kept nor struck keeps Accept closed, though no decision is open", () => {
  // The bug round 8 names: Accept was offered with an added row open, since only the version's own decisions counted.
  const get = officeGet({ left: [leftItem("addition", "A1")] });
  assert.equal(get.versions[0].decisions.length, 0, "the version asks no decision of its own");
  assert.equal(acceptable(get, 1n, false), false);
});

test("ContractActions: a design question the contract carries keeps Accept closed until it is answered", () => {
  assert.equal(acceptable(officeGet({ left: [leftItem("question", "Q3")] }), 1n, false), false);
});

test("ContractActions: an unshown irreversible step, a working copy and a refused write each keep Accept closed", () => {
  assert.equal(acceptable(officeGet({ left: [leftItem("not_shown", "S2")] }), 1n, false), false);
  assert.equal(acceptable(officeGet({ left: [leftItem("revising", officeId)] }), 1n, false), false);
  assert.equal(acceptable(officeGet({ left: [leftItem("refused", "R4")] }), 1n, false), false);
});

test("ContractActions: Accept is not offered for an older version, a decided contract, or while sending", () => {
  const two = officeGet({ versions: [1, 2], left: [] });
  assert.equal(acceptable(two, 1n, false), false);
  assert.equal(acceptable(two, 2n, false), true);
  assert.equal(acceptable(officeGet({ state: "accepted", left: [] }), 1n, false), false);
  assert.equal(acceptable(officeGet({ state: "set_aside", left: [] }), 1n, false), false);
  assert.equal(acceptable(officeGet({ left: [] }), 1n, true), false);
});

test("ContractActions: acceptStep sends one Accept while the drawn version is still the newest proposed", () => {
  assert.deepEqual(acceptStep(1n, officeGet()), { kind: "send" });
});

test("ContractActions: acceptStep redraws instead of sending when a newer version came in or the state changed", () => {
  const newer = officeGet({ versions: [1, 2] });
  assert.deepEqual(acceptStep(1n, newer), { kind: "redraw", get: newer });
  const accepted = officeGet({ state: "accepted" });
  assert.deepEqual(acceptStep(1n, accepted), { kind: "redraw", get: accepted });
});

test("ContractLeft: what is left is grouped and worded as the foot lists it, decisions and added rows with their ids", () => {
  const left = leftOf([...officeLeft(), leftItem("decision", "D1")]);
  assert.deepEqual(left.decisions, ["Q3", "D1"]);
  assert.deepEqual(left.additions, ["A1"]);
  assert.deepEqual(left.unshown, ["S1", "S2"]);
  assert.deepEqual(leftWords(left), ["2 decisions (Q3, D1)", "1 added row (A1)", "read “can’t be undone”"]);
  assert.equal(
    leftSentence(leftWords(leftOf(officeLeft()))),
    "3 left: 1 decision (Q3); 1 added row (A1); read “can’t be undone”. Each can be said in the conversation.",
  );
});

test("ContractLeft: a working copy and a refused write are named among what is left", () => {
  const left = leftOf([leftItem("revising", officeId), leftItem("refused", "R4")]);
  assert.equal(left.revising, true);
  assert.deepEqual(leftWords(left), ["the version being written", "the refused R4"]);
  assert.deepEqual(leftWords(leftOf([])), []);
});

test("ContractMine: concernedRows names the rows of open decisions only", () => {
  const decisions = [decision("D1", "F1"), decision("D2", "F2", "yes"), decision("D3", ""), decision("D4", "R2")];
  assert.deepEqual(concernedRows(decisions), new Set(["F1", "R2"]));
});

test("ContractMine: a row is named with its contract, and aboutMessage leads the draft with it", () => {
  assert.equal(rowName(officeId, "R4"), "office-alerts R4");
  const about: RowAbout = { id: rowName(officeId, "R4"), text: "A failed send is retried three times." };
  assert.equal(
    aboutMessage(about, "Three is arbitrary."),
    "About office-alerts R4: A failed send is retried three times.\n\nThree is arbitrary.",
  );
});

test("ContractVersions: the steelman pass that read a version is closure over discovery, or none", () => {
  assert.equal(passOf([discoveryStep, closureStep], tideSteps), "closure");
  assert.equal(passOf([discoveryStep], tideSteps), "discovery");
  assert.equal(passOf(["step-unknown"], tideSteps), "a pass");
  assert.equal(passOf([], tideSteps), "");
  assert.equal(passWords("closure"), "read by closure");
  assert.equal(passWords("discovery"), "read by discovery");
  assert.equal(passWords(""), "no pass read it");
});

test("ContractVersions: the record words of a proposed version say whether the steelman read it before it was proposed", () => {
  assert.equal(recordWords(officeGet(), tideSteps), `v1 · proposed ${clock(at("@15:03"))}, after the steelman’s closure`);
  assert.equal(
    recordWords(officeGet({ versions: [1, 2] }), tideSteps),
    `v2 · proposed ${clock(at("@15:07"))} · no steelman pass read v2`,
  );
});

test("ContractVersions: the record words of an accepted or set-aside contract name the version and when", () => {
  const accepted = officeGet({ state: "accepted", states: [accepting(2n, "@15:12", inTheApp())], versions: [1, 2] });
  assert.equal(recordWords(accepted, tideSteps), `v2 · accepted ${clock(at("@15:12"))}`);
  const aside = officeGet({ state: "set_aside", states: [settingAside(1n, "@15:10", "Not now.")] });
  assert.equal(recordWords(aside, tideSteps), `v1 · set aside ${clock(at("@15:10"))}`);
});

test("ContractVersions: a reopened contract's record words say when it was set aside and reopened", () => {
  const get = officeGet({ states: [settingAside(1n, "@15:10", "Not now."), reopening(1n, "@15:40")] });
  assert.ok(reopenedOf(get) !== undefined);
  assert.equal(recordWords(get, tideSteps), `v1 · set aside ${clock(at("@15:10"))} · reopened ${clock(at("@15:40"))}`);
  assert.equal(reopenedOf(officeGet()), undefined, "a contract only ever proposed was not reopened");
});

test("ContractVersions: a contract with no version yet is not proposed, refused at the time of its refusal", () => {
  const refused = officeGet({ versions: [], refusals: [{ seq: 1n, version: 1n, field: "R4", text: "it names no evidence", time: at("@15:03") }] });
  assert.equal(recordWords(refused, tideSteps), `not proposed · refused ${clock(at("@15:03"))}`);
  assert.equal(refusalsOf(refused).length, 1);
  const answered = officeGet({ refusals: [{ seq: 1n, version: 1n, field: "R4", text: "old", time: at("@15:00") }] });
  assert.equal(refusalsOf(answered).length, 0, "a version stored since answers the refusal");
});

test("ContractBy: a change made in the app, in the conversation and for the owner reads who made it, never the session", () => {
  const app = byMarkOf(accepting(1n, "@15:04", inTheApp()), "Accepted", []);
  assert.deepEqual(app, { who: "you", verb: "Accepted", at: clock(at("@15:04")), where: "", words: "", via: "the app" });
  const said = byMarkOf(accepting(2n, "@15:12", inTheConversation("Accept office-alerts and pilot-push.")), "Accepted", []);
  assert.equal(said.who, "you");
  assert.equal(said.where, "in the conversation");
  assert.equal(said.via, "the conversation");
  assert.equal(said.words, "Accept office-alerts and pilot-push.");
  const delegated = byMarkOf(accepting(1n, "@15:08", forYou()), "Accepted", [delegation]);
  assert.equal(delegated.who, "director");
  assert.equal(
    delegated.words,
    `for you, under your words of ${clock(at("@13:58"))}: “Accept the contracts and start the epics.” Closure was ready; its one decision and its added row are settled.`,
  );
});

test("ContractBy: a change recorded with no maker reads the owner as you and a session as the Director", () => {
  const owner = accepting(1n, "@15:04", inTheApp());
  owner.maker = undefined;
  assert.equal(byMarkOf(owner, "Accepted", []).who, "you");
  const session = accepting(1n, "@15:04", forYou());
  session.maker = undefined;
  assert.equal(byMarkOf(session, "Accepted", []).who, "director");
});

test("ContractBy: a kept addition's write reads who kept it, when and with what words", () => {
  const write = create(ContractRowWriteSchema, { row: "A1", action: "keep", words: "Keep the retry.", maker: inTheConversation("Keep the retry."), time: at("@15:09") });
  const mark = writeMark(write, "Kept", []);
  assert.equal(mark.verb, "Kept");
  assert.equal(mark.who, "you");
  assert.equal(mark.words, "Keep the retry.");
});

test("ContractLength: the meter reads the length the Get carries, long from its warning and very long from its strong one", () => {
  const ok = lengthStatOf(officeLength(31n));
  assert.equal(ok.stat.value, "31 lines");
  assert.equal(ok.stat.level, "ok");
  assert.equal(ok.stat.label, "length");
  assert.equal(ok.title, "31 lines of rows and prose above the checks. Long from 41, very long from 61; never refused.");
  const long = lengthStatOf(officeLength(47n));
  assert.equal(long.stat.value, "47 lines · long");
  assert.equal(long.stat.level, "warn");
  const veryLong = lengthStatOf(officeLength(84n));
  assert.equal(veryLong.stat.value, "84 lines · very long");
  assert.equal(veryLong.stat.level, "crit");
  assert.equal(veryLong.stat.percent, 100, "the bar is full past the strong warning");
});

test("ContractDoc: ratingTone maps limited to grey, serious to yellow and severe to red", () => {
  assert.equal(ratingTone("limited"), "");
  assert.equal(ratingTone("serious"), "live");
  assert.equal(ratingTone("severe"), "bad");
});

test("ContractDoc: statePill words each state, a proposal waiting on the owner", () => {
  assert.equal(statePill("proposed"), "proposed · waits for you");
  assert.equal(statePill("accepted"), "accepted");
  assert.equal(statePill("set_aside"), "set aside");
});

test("ContractBand: a proposed contract's chip reads its Get, and an accepted one its epic's phase", () => {
  const design = tideDesign();
  const office = design.contracts[1];
  assert.deepEqual(chipStateOf(office, design, undefined), { word: "proposed", tone: "attention" });
  assert.deepEqual(chipStateOf(office, design, officeGet({ left: [] })), { word: "proposed · nothing left", tone: "attention" });
  const accepted = tideDesign({ feed: acceptedIn("releasing", feedId), office: acceptedIn("ended_with_gaps", officeId) });
  assert.deepEqual(chipStateOf(accepted.contracts[0], accepted, undefined), { word: "releasing", tone: "engine" });
  assert.deepEqual(chipStateOf(accepted.contracts[1], accepted, undefined), { word: "ended with gaps", tone: "attention" });
  const noEpic = tideDesign({ feed: { state: "accepted" } });
  assert.deepEqual(chipStateOf(noEpic.contracts[0], noEpic, undefined), { word: "accepted", tone: "ok" });
  // A held epic waits for a draft it starts after, which the design's contracts do not hold, as for a contract.
  const afterDraft = tideDesign({ feed: { ...acceptedIn("held", feedId), after: ["tidepool/port-names"] } });
  assert.deepEqual(chipStateOf(afterDraft.contracts[0], afterDraft, undefined), { word: "waits for port-names", tone: "" });
});

test("ContractBand: the design's words count where its contracts stand, and name what waits on its owner", () => {
  const proposed = tideDesign();
  assert.deepEqual(designWordsOf(proposed, new Map()), {
    words: "proposed · 0 of 4 accepted",
    blocker: "each contract has something for you",
  });
  const one = tideDesign({
    feed: acceptedIn("built", feedId),
    office: acceptedIn("held", officeId),
    pilots: acceptedIn("held", pilotsId),
  });
  assert.deepEqual(designWordsOf(one, new Map()), { words: "proposed · 3 of 4 accepted", blocker: "alert-history waits for you" });
  const aside = tideDesign({ history: { state: "set_aside" } });
  assert.equal(designWordsOf(aside, new Map()).words, "proposed · 0 of 3 accepted", "a contract set aside is not counted");
});

test("ContractStart: what a contract starts after is met once its epic shipped and broken once it will not ship", () => {
  const design = tideDesign({ feed: acceptedIn("released", feedId) });
  assert.deepEqual(afterChipsOf(design.contracts[0], design), []);
  assert.deepEqual(afterChipsOf(design.contracts[1], design), [{ id: feedId, name: "change-feed", reason: "", met: true, broken: false }]);
  const lost = tideDesign({ office: { state: "set_aside" } });
  assert.deepEqual(afterChipsOf(lost.contracts[3], lost).map((chip) => [chip.name, chip.broken]), [
    ["office-alerts", true],
    ["pilot-push", false],
  ]);
});

test("ContractAside: setting a contract aside says what follows for the contracts that start after it", () => {
  const lead = "Nothing is built from it. It keeps its versions and your words, and Reopen proposes it again.";
  assert.equal(asideSentence(historyId, tideDesign()), `${lead} The other three contracts do not start after it.`);
  assert.equal(asideSentence(feedId, tideDesign()), `${lead} office-alerts and pilot-push start after it, and cannot start while it is set aside.`);
  assert.equal(asideSentence(officeId, tideDesign()), `${lead} alert-history starts after it, and cannot start while it is set aside.`);
  assert.equal(asideSentence(officeId, undefined), lead);
});
