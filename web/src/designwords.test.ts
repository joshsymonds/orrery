import assert from "node:assert/strict";
import { test } from "node:test";

import { create } from "@bufbuild/protobuf";

import {
  afterChipsOf,
  agoSentence,
  contractsNoteOf,
  type DesignFacts,
  delegatedDidOf,
  designStillOpen,
  logLineWordsOf,
  logShownOf,
  needsOf,
  nowSentenceOf,
  openClauseOf,
  type Phrase,
  reachedOf,
  researchNoteOf,
  scoutReportOf,
  stageToneOf,
  stageWordsOf,
  standOf,
  steelmanNoteOf,
  steelmanReturnOf,
} from "./designwords";
import { designAsks, designNowSentence, designStateWords } from "./designrows";
import { designPills } from "./heldhead";
import { designWaits } from "./tree";
import { at } from "./fixtures/clock";
import {
  acceptedAll,
  allSettled,
  approaches,
  chosen,
  closureStep,
  contractGet,
  delegation,
  designOf,
  directorOnly,
  discoveryStep,
  feed,
  history,
  ledgerOf,
  logLines,
  office,
  pilots,
  proposedAll,
  proposedGets,
  questionsOf,
  recordOf,
  researchSteps,
} from "./fixtures/design";
import type { ContractsGetResponse } from "./gen/orrery/v1/contracts_pb";
import {
  type Design,
  DesignLogLineSchema,
  type DesignsGetResponse,
  DesignStageSchema,
  RecordMakerSchema,
} from "./gen/orrery/v1/designs_pb";

// now is 14:41, the fixtures' instant.
const now = Number(at("@14:41"));

// factsOf is the facts of a design and its record, with the contracts' answers given. A record with no stage reads as an
// empty one.
function factsOf(design: Design, record: DesignsGetResponse, gets: ReadonlyMap<string, ContractsGetResponse> = new Map()): DesignFacts {
  return { design, record, stage: record.stage ?? create(DesignStageSchema), gets, now };
}

// textOf is a sentence's phrases as plain text, ids marked **bold** and commands `code`.
function textOf(phrases: Phrase[]): string {
  return phrases.map((phrase) => ("bold" in phrase ? `**${phrase.bold}**` : "code" in phrase ? `\`${phrase.code}\`` : phrase.text)).join("");
}

const asked = questionsOf({ Q1: {}, Q2: {}, Q3: {}, Q4: {} });
const settledAll = questionsOf({
  Q1: { answer: "As guessed" },
  Q2: { answer: "The office and the pilots on shift" },
  Q3: { answer: "The next two days only", by: "director", reason: "The office plans two days out." },
  Q4: { answer: "Let the research decide" },
});
const back = [researchSteps.hash, researchSteps.office, researchSteps.shift, researchSteps.stale];

test("DesignWords: the reached stage is the first rule that holds, and Research stays current while a scout runs with questions out", () => {
  const empty = recordOf(designOf());
  const cases: [string, Design, DesignsGetResponse, string][] = [
    ["nothing yet", designOf(), empty, "Research"],
    ["questions with a scout running", designOf(), recordOf(designOf(), { stage: { steps: [researchSteps.push], questions: asked } }), "Research"],
    ["questions with every scout back", designOf(), recordOf(designOf(), { stage: { steps: back, questions: asked } }), "Questions"],
    ["approaches", designOf(), recordOf(designOf(), { stage: { questions: asked }, approaches }), "Design"],
    ["discovery", designOf(), recordOf(designOf(), { stage: { steps: [discoveryStep(null)] } }), "Steelman"],
    ["a contract proposed", designOf(proposedAll), recordOf(designOf(proposedAll)), "Proposed"],
    ["one set aside and the rest accepted", designOf({ [feed]: { state: "accepted" }, [office]: { state: "set_aside" } }), empty, "Proposed"],
    ["every contract accepted", designOf(acceptedAll(["", "", "", ""])), empty, "done"],
  ];
  for (const [words, design, record, reached] of cases) {
    assert.equal(reachedOf(record.stage ?? create(DesignStageSchema), record.approaches, design.contracts), reached, words);
  }
});

test("DesignWords: the current stage is in attention while the design waits on the owner, and live otherwise", () => {
  const design = designOf();
  assert.equal(stageToneOf(factsOf(design, recordOf(design, { stage: { steps: [researchSteps.push], questions: asked } }))), "attention", "open questions");
  assert.equal(stageToneOf(factsOf(design, recordOf(design, { stage: { steps: [researchSteps.push] } }))), "live", "a scout running");
  assert.equal(stageToneOf(factsOf(design, recordOf(design, { approaches }))), "attention", "approaches put to him");
  assert.equal(stageToneOf(factsOf(design, recordOf(design, { approaches, choice: chosen }))), "live", "an approach chosen");
  assert.equal(
    stageToneOf(factsOf(design, recordOf(design, { stage: { steps: [discoveryStep("NEEDS_DECISION")], ledger: ledgerOf(directorOnly) } }))),
    "attention",
    "findings wait on him",
  );
  const proposed = designOf(proposedAll);
  assert.equal(stageToneOf(factsOf(proposed, recordOf(proposed))), "attention", "contracts proposed");
});

test("DesignWords: Research's words say how its steps stand while current, and what research found once passed", () => {
  const design = designOf();
  const running = recordOf(design, { stage: { steps: [...back, researchSteps.push], questions: asked } });
  assert.deepEqual(stageWordsOf(factsOf(design, running), "Research"), {
    Research: "3 back · 1 running · 1 blocked",
    Questions: "4 asked · 0 settled",
  });
  const allOut = recordOf(design, { stage: { steps: [researchSteps.push] } });
  assert.equal(stageWordsOf(factsOf(design, allOut), "Research").Research, "1 scout out");
  assert.equal(stageWordsOf(factsOf(design, recordOf(design)), "Research").Research, "starting");
  const passed = recordOf(design, { stage: { steps: [...back, researchSteps.replay], questions: asked }, approaches });
  assert.equal(stageWordsOf(factsOf(design, passed), "Design").Research, "4 scouts · 1 reproduction · 2 not found · 1 blocked");
});

test("DesignWords: Questions' words count asked and settled, name the one open, and say which the Director settled", () => {
  const design = designOf();
  const words = (questions: ReturnType<typeof questionsOf>, log = [logLines.asked]) =>
    stageWordsOf(factsOf(design, recordOf(design, { stage: { steps: back, questions }, log })), "Questions").Questions;
  assert.equal(words(asked), "4 asked · 0 settled");
  const oneOpen = questionsOf({ Q1: { answer: "As guessed" }, Q2: { answer: "Office" }, Q3: {}, Q4: { answer: "However" } });
  assert.equal(words(oneOpen), "3 of 4 settled · Q3 open");
  assert.equal(words(oneOpen, [logLines.q3Asked, logLines.q3Answered]), "3 of 4 settled · Q3: the Director answered you");
  assert.equal(words(questionsOf({ Q1: { answer: "As guessed" }, Q2: {}, Q3: {} })), "1 of 3 settled · 2 open");
  assert.equal(words(settledAll), "4 settled · 1 by the Director");
});

test("DesignWords: Design's words compare the approaches until one is chosen, then name it, with the contracts once passed", () => {
  const design = designOf();
  assert.equal(stageWordsOf(factsOf(design, recordOf(design, { approaches })), "Design").Design, "3 approaches · A recommended");
  assert.equal(stageWordsOf(factsOf(design, recordOf(design, { approaches, choice: chosen })), "Design").Design, "A sender on the change record");
  const proposed = designOf(proposedAll);
  assert.equal(
    stageWordsOf(factsOf(proposed, recordOf(proposed, { approaches, choice: chosen })), "Proposed").Design,
    "A sender on the change record · 4 contracts",
  );
});

test("DesignWords: the Steelman's words follow discovery: running with its clock, again after a failure, blocked, and its findings", () => {
  const design = designOf();
  const words = (init: Parameters<typeof recordOf>[1], reached: "Steelman" | "Closure" = "Steelman") =>
    stageWordsOf(factsOf(design, recordOf(design, init)), reached).Steelman;
  // Discovery started at 14:08; read at 14:41 its clock is 33 minutes.
  assert.equal(words({ stage: { steps: [discoveryStep(null)] } }), "discovery running · 33:00");
  assert.equal(words({ stage: { steps: [discoveryStep("", "s0"), discoveryStep(null)] } }), "the step failed · running again");
  assert.equal(words({ stage: { steps: [discoveryStep("BLOCKED")] } }), "blocked · the pass is still left");
  assert.equal(words({ stage: { steps: [discoveryStep("")] } }), "the step failed · the pass is still left");
  assert.equal(words({ stage: { steps: [discoveryStep("READY")] } }), "ready · no findings");
  assert.equal(
    words({ stage: { steps: [discoveryStep("NEEDS_DECISION")], ledger: ledgerOf(directorOnly) } }),
    "6 findings · 4 handled · 2 are yours",
  );
  assert.equal(words({ stage: { steps: [discoveryStep("NEEDS_DECISION")], ledger: ledgerOf(allSettled) } }), "6 findings · all decided");
  assert.equal(
    words({ stage: { steps: [discoveryStep("NEEDS_DECISION"), closureStep(null)], ledger: ledgerOf(allSettled) } }, "Closure"),
    "discovery: 6 findings · 2 were yours",
  );
});

test("DesignWords: Closure's words say running, and what it came back with", () => {
  const design = designOf();
  const words = (init: Parameters<typeof recordOf>[1]) => stageWordsOf(factsOf(design, recordOf(design, init)), "Closure").Closure;
  // Closure started at 14:50; read at 14:52 its clock is two minutes.
  const running = recordOf(design, { stage: { steps: [closureStep(null)] } });
  assert.equal(stageWordsOf({ ...factsOf(design, running), now: Number(at("@14:52")) }, "Closure").Closure, "running · 2:00");
  assert.equal(words({ stage: { steps: [closureStep("READY")] } }), "ready");
  assert.equal(
    words({ stage: { steps: [closureStep("STILL_OPEN")], ledger: ledgerOf({ S3: { ...allSettled.S3, closure: "not_satisfied" } }) } }),
    "still open · S3",
  );
  assert.equal(
    words({ stage: { steps: [closureStep("CHANGE_INDUCED_CONCERN")], ledger: [{ id: "C1", origin: "closure", impact: "x", disposition: "open" }] } }),
    "1 concern",
  );
});

test("DesignWords: Proposed's words count accepted of all, those accepted for him, set aside, and all released", () => {
  const words = (design: Design, record = recordOf(design)) => stageWordsOf(factsOf(design, record), "Proposed").Proposed;
  assert.equal(words(designOf(proposedAll)), "0 of 4 accepted");
  assert.equal(words(designOf({ ...proposedAll, [feed]: { state: "accepted" }, [pilots]: { state: "set_aside" } })), "1 of 4 accepted · 1 set aside");
  const forYou = designOf({ ...proposedAll, [office]: { state: "accepted" } });
  assert.equal(words(forYou, recordOf(forYou, { delegations: [delegation] })), "1 of 4 accepted · 1 for you");
  const released = designOf(acceptedAll(["released", "done", "released", "closed_shipped"]));
  assert.equal(stageWordsOf(factsOf(released, recordOf(released)), "done").Proposed, "4 of 4 accepted · 4 released");
});

test("DesignWords: a contract stands by its Contracts.Get before acceptance and by its epic after, against what it starts after", () => {
  const proposed = designOf(proposedAll);
  const gets = proposedGets();
  const stand = (design: Design, id: string, answers: ReadonlyMap<string, ContractsGetResponse> = gets) => {
    const contract = design.contracts.find((candidate) => candidate.id === id);
    assert.ok(contract);
    const { key, words, tone, blocker } = standOf(contract, design.contracts, answers);
    return { key, words, tone, blocker };
  };
  assert.deepEqual(stand(proposed, feed), { key: "ready", words: "proposed · nothing left", tone: "attention", blocker: "" });
  assert.deepEqual(stand(proposed, office), {
    key: "proposed",
    words: "proposed",
    tone: "attention",
    blocker: "1 decision · 1 added row · read “can’t be undone”",
  });
  assert.equal(stand(proposed, feed, new Map()).key, "proposed", "a contract whose answer has not come is proposed");
  const revising = new Map([[feed, contractGet(feed, [["revising", feed]])]]);
  assert.deepEqual(stand(proposed, feed, revising), { key: "revising", words: "being revised", tone: "live", blocker: "" });
  const refused = new Map([[feed, contractGet(feed, [["refused", "R2"]])]]);
  assert.equal(stand(proposed, feed, refused).words, "refused by the checks");
  const accepted = designOf(acceptedAll(["released", "built", "clean", "held"]));
  assert.deepEqual(stand(accepted, feed), { key: "released", words: "released", tone: "ok", blocker: "" });
  assert.deepEqual(stand(accepted, office), { key: "building", words: "building", tone: "live", blocker: "" });
  assert.deepEqual(stand(accepted, pilots), { key: "releasing", words: "releasing", tone: "engine", blocker: "" });
  assert.deepEqual(stand(accepted, history), { key: "waiting", words: "waits for office-alerts and pilot-push", tone: "", blocker: "" });
  const gaps = designOf(acceptedAll(["released", "released", "ended_with_gaps", "held"]));
  assert.deepEqual(stand(gaps, history), {
    key: "blocked",
    words: "cannot start",
    tone: "attention",
    blocker: "starts after pilot-push, which ended with gaps",
  });
  const aside = designOf({ [feed]: { state: "accepted", phase: "built" }, [office]: { state: "accepted", phase: "held" }, [pilots]: { state: "set_aside" }, [history]: { state: "proposed" } });
  assert.deepEqual(stand(aside, pilots), { key: "aside", words: "set aside", tone: "", blocker: "" });
  assert.equal(stand(aside, history).blocker, "starts after pilot-push, which is set aside", "a proposed contract after a set-aside one says so");
  assert.equal(stand(aside, office).words, "waits for change-feed");
});

test("DesignWords: what a contract starts after is met once it released and broken once it will not", () => {
  const design = designOf(acceptedAll(["released", "built", "ended_with_gaps", "held"]));
  const after = (id: string) => {
    const contract = design.contracts.find((candidate) => candidate.id === id);
    assert.ok(contract);
    return afterChipsOf(contract, design.contracts, new Map()).map(({ name, met, broken }) => ({ name, met, broken }));
  };
  assert.deepEqual(after(feed), []);
  assert.deepEqual(after(office), [{ name: "change-feed", met: true, broken: false }]);
  assert.deepEqual(after(history), [
    { name: "office-alerts", met: false, broken: false },
    { name: "pilot-push", met: false, broken: true },
  ]);
});

test("DesignWords: the contracts' note counts them by state before acceptance, and by their epics after", () => {
  const note = (design: Design) => contractsNoteOf(design.contracts, new Map());
  assert.equal(note(designOf(proposedAll)), "4 proposed · 0 accepted");
  assert.equal(
    note(designOf({ [feed]: { state: "accepted" }, [office]: { state: "accepted" }, [pilots]: { state: "set_aside" }, [history]: { state: "proposed" } })),
    "2 accepted · 1 set aside · 1 proposed",
  );
  assert.equal(note(designOf(acceptedAll(["built", "held", "held", "held"]))), "4 accepted · 1 building · 3 wait their turn");
  assert.equal(note(designOf(acceptedAll(["released", "built", "accepted", "held"]))), "4 accepted · 1 released · 2 building · 1 waits");
  assert.equal(note(designOf(acceptedAll(["released", "released", "done", "released"]))), "4 released");
  assert.equal(note(designOf(acceptedAll(["released", "released", "ended_with_gaps", "held"]))), "2 released · 1 ended with gaps · 1 cannot start");
});

test("DesignWords: Research's note counts returned, failed, running again, running and blocked", () => {
  const design = designOf();
  const again = { ...researchSteps.push, subject: researchSteps.failed.subject, step: "step-again" };
  assert.equal(researchNoteOf(recordOf(design, { stage: { steps: [...back, researchSteps.push] } }).stage!), "3 returned · 1 running · 1 blocked");
  assert.equal(researchNoteOf(recordOf(design, { stage: { steps: [researchSteps.failed, again, ...back] } }).stage!), "3 returned · 1 failed · 1 running again · 1 blocked");
});

test("DesignWords: the Steelman's note says the passes used and what waits on him, in attention, or how closure stands", () => {
  const note = (init: Parameters<typeof recordOf>[1]) => steelmanNoteOf(recordOf(designOf(), init).stage!);
  assert.deepEqual(note({ stage: { steps: [discoveryStep("NEEDS_DECISION")], ledger: ledgerOf(directorOnly) } }), {
    note: "discovery used · 2 findings wait on you",
    attention: true,
  });
  assert.deepEqual(note({ stage: { steps: [discoveryStep("NEEDS_DECISION"), closureStep("READY")], ledger: ledgerOf(allSettled), frozen: true } }), {
    note: "discovery and closure used · ready",
    attention: false,
  });
  assert.equal(note({ stage: { steps: [discoveryStep("NEEDS_DECISION")], ledger: ledgerOf(allSettled) } }).note, "discovery used · closure left");
  assert.equal(note({ stage: { steps: [discoveryStep("NEEDS_DECISION"), closureStep(null)] } }).note, "discovery used · closure running");
  assert.equal(note({ stage: { steps: [discoveryStep(null)] } }).note, "discovery running");
});

test("DesignWords: what waits on him: one open question by its text, several under Questions, findings, and each proposed contract", () => {
  const design = designOf(proposedAll);
  const one = questionsOf({ Q1: { answer: "As guessed" }, Q3: {} });
  const needs = needsOf(factsOf(design, recordOf(design, { stage: { questions: one, ledger: ledgerOf(directorOnly) } }), proposedGets()));
  assert.deepEqual(
    needs.map(({ icon, ids, bold, text, act, go }) => ({ icon, ids, bold, text, act, go })),
    [
      {
        icon: "question",
        ids: ["Q3"],
        bold: "office-alerts",
        text: ": Alert on every change, or only on changes to the next two days’ tables?",
        act: "Go to it",
        go: { anchor: "Q3" },
      },
      { icon: "steel", ids: ["S4", "S5"], bold: "", text: "two findings the steelman raised wait on you", act: "Go to them", go: { anchor: "ledger" } },
      { icon: "doc", ids: [], bold: "change-feed", text: " has nothing left: accept it", act: "Read", go: { contract: feed } },
      {
        icon: "question",
        ids: ["Q3"],
        bold: "office-alerts",
        text: ": Alert on every change, or only on changes to the next two days’ tables? Also one added row and a step that cannot be undone",
        act: "Read and decide",
        go: { contract: office },
      },
      { icon: "warn", ids: [], bold: "pilot-push", text: ": a step that cannot be undone, not read yet", act: "Read", go: { contract: pilots } },
      { icon: "plus", ids: ["A1"], bold: "alert-history", text: ": one added row. Keep it or strike it", act: "Decide", go: { contract: history } },
    ],
  );
  const many = needsOf(factsOf(designOf(), recordOf(designOf(), { stage: { questions: asked } })));
  assert.deepEqual(many[0]?.ids, ["Q1", "Q2", "Q3", "Q4"]);
  assert.equal(many[0]?.text, "each has its own box under Questions");
  assert.deepEqual(many[0]?.go, { anchor: "questions" });
});

test("DesignWords: the Now sentence is composed for the stage the design is at, and says when its conversation ended", () => {
  const sentence = (design: Design, record: DesignsGetResponse, endedAt: number | null = null, gets = new Map<string, ContractsGetResponse>()) => {
    const facts = factsOf(design, record, gets);
    return nowSentenceOf(facts, reachedOf(facts.stage, record.approaches, design.contracts), endedAt);
  };
  const plain = designOf();
  assert.equal(
    sentence(plain, recordOf(plain, { stage: { steps: [...back, researchSteps.push], questions: asked } })),
    "Three scouts are back, one is still reading, and one could not run. Four questions are open in the conversation.",
  );
  assert.equal(
    sentence(plain, recordOf(plain, { stage: { steps: back, questions: questionsOf({ Q1: { answer: "x" }, Q2: { answer: "y" }, Q3: {} }) }, log: [logLines.q3Answered] })),
    "Two questions are settled, each in its own thread. On Q3 the Director answered you there, and it stays open until you say.",
  );
  assert.equal(
    sentence(plain, recordOf(plain, { approaches })),
    "The Director compared three approaches and recommends A sender on the change record. It goes on with that one unless you say otherwise.",
  );
  assert.equal(
    sentence(plain, recordOf(plain, { stage: { steps: [discoveryStep("NEEDS_DECISION")], ledger: ledgerOf(directorOnly) } })),
    "Discovery returned six findings. The Director adopted three and deferred one. Two wait on you.",
  );
  assert.equal(sentence(plain, recordOf(plain, { stage: { steps: [closureStep(null)] } })), "The steelman’s closure is checking the revisions against the ledger.");
  const proposed = designOf(proposedAll);
  assert.equal(
    sentence(proposed, recordOf(proposed), Number(at("@-2d 14:00"))),
    "All four contracts are proposed. Each is accepted on its own: here, or by saying so in the conversation. The conversation that worked this design ended two days ago.",
  );
  const running = designOf(acceptedAll(["released", "built", "accepted", "held"]));
  assert.equal(
    sentence(running, recordOf(running)),
    "All four contracts are accepted. change-feed released. office-alerts and pilot-push are building. alert-history starts when what it waits for has released.",
  );
  const done = designOf(acceptedAll(["released", "released", "released", "released"]));
  assert.equal(sentence(done, recordOf(done)), "Every contract of this design has released.");
});

test("DesignWords: each log line is a sentence with its ids in bold, and its reason his words or the Director's", () => {
  const settled = questionsOf({ Q1: { answer: "As guessed" }, Q2: { answer: "Office and pilots", by: "conversation", words: "Office and the pilots, please." } });
  const record = recordOf(designOf(), {
    stage: { questions: settled, steps: [discoveryStep("READY"), closureStep("READY")], ledger: ledgerOf(directorOnly) },
    approaches,
  });
  const line = (kind: string, what: string, ids: string[], words = "") =>
    create(DesignLogLineSchema, { seq: 1n, time: at("@13:00"), maker: create(RecordMakerSchema, { kind }), session: "s", what, ids, words });
  const words = (logged: ReturnType<typeof line>) => {
    const read = logLineWordsOf(logged, record);
    return [read.who, textOf(read.sentence), read.reason];
  };
  assert.deepEqual(words(line("owner", "answered", ["Q1"], "As guessed")), ["you", "Settled **Q1**: As guessed. You accepted the recommendation.", ""]);
  assert.deepEqual(words(line("owner", "answered", ["Q2"], "Office and pilots")), ["you", "Settled **Q2**: Office and pilots.", "Office and the pilots, please."]);
  assert.deepEqual(words(line("conversation", "disposed", ["S1"], "It needs only the text changed.")), [
    "director",
    "Adopted **S1** for you.",
    "It needs only the text changed.",
  ]);
  assert.deepEqual(words(line("owner", "approach chosen", ["1"], "Yes, the sender.")), ["you", "Chose the approach: A sender on the change record.", "Yes, the sender."]);
  assert.deepEqual(words(line("conversation", "steelman started", ["step-closure"], "S1 adopted.")), ["director", "Started the steelman’s closure.", "S1 adopted."]);
  assert.deepEqual(words(line("conversation", "reproduce started", ["s"], "go test ./tables")), ["director", "Started a reproduction: `go test ./tables`", ""]);
  assert.deepEqual(words(line("conversation", "struck", ["A1", "R2"], "Not asked for.")), ["director", "Struck **A1** for you; **R2** goes with it.", "Not asked for."]);
  assert.deepEqual(words(line("owner", "accepted", [feed], "Accept it.")), ["you", "Accepted change-feed.", "Accept it."]);
  assert.deepEqual(words(line("conversation", "revised to version 2", [office], "R1 changed.")), ["director", "Revised office-alerts to v2.", "R1 changed."]);
  assert.deepEqual(words(line("orreryd", "continued", ["s2"])), ["orreryd", "Continued the design in a new conversation.", ""]);
  assert.deepEqual(words(line("conversation", "something new", ["X1"], "why")), ["director", "Something new **X1**.", "why"]);
});

test("DesignWords: a done design's log shows its newest five lines, and one being worked shows them all", () => {
  assert.equal(logShownOf(14, true), 5);
  assert.equal(logShownOf(4, true), 4);
  assert.equal(logShownOf(14, false), 14);
});

test("DesignWords: what the Director did under the delegation, the clause of a still-open design, and when it is still open", () => {
  const design = designOf(proposedAll);
  assert.equal(
    delegatedDidOf(recordOf(design, { delegations: [delegation] })),
    "Under it the Director settled one question, decided one finding, kept or struck one added row and accepted one contract.",
  );
  assert.equal(openClauseOf(designOf(proposedAll).contracts), "four contracts are proposed");
  assert.equal(openClauseOf(designOf({ ...proposedAll, [feed]: { state: "accepted" } }).contracts), "one of four contracts is accepted");
  assert.equal(openClauseOf(designOf().contracts), "no contract is proposed yet");
  assert.equal(designStillOpen(designOf(proposedAll).contracts), true);
  assert.equal(designStillOpen(designOf(acceptedAll(["", "", "", ""])).contracts), false);
  assert.equal(designStillOpen(designOf({ [feed]: { state: "set_aside" } }).contracts), false);
  assert.equal(agoSentence(Number(at("@-2d 14:00")), now), "two days ago");
  assert.equal(agoSentence(now - 300, now), "five minutes ago");
  assert.equal(agoSentence(now - 10, now), "just now");
});

test("DesignWords: a scout's and a steelman's returns are read from their reports, and any other text is no return", () => {
  assert.deepEqual(scoutReportOf(researchSteps.stale.report), {
    status: "blocked",
    answer: "the reproduction writes fixtures, so it was not run",
    evidence: [],
    notInspected: "Everything the reproduction would have shown.",
    reproduction: "go test ./tables -run StaleAfterPublish",
    rootCause: "",
  });
  assert.equal(scoutReportOf("not json"), null);
  assert.equal(scoutReportOf(JSON.stringify({ status: "maybe", answer: "", evidence: [] })), null);
  const returned = steelmanReturnOf(closureStep("STILL_OPEN", [{ id: "S3", word: "not_satisfied", note: "n" }]).report);
  assert.equal(returned?.verdict, "STILL_OPEN");
  assert.deepEqual(returned?.ledger, [{ id: "S3", word: "not_satisfied", note: "n" }]);
  assert.equal(steelmanReturnOf("[]"), null);
});


test("Delivery: the Design's combined state outranks the shipment of its individual Changes", () => {
  const released = designOf(acceptedAll(["released", "done", "released", "closed_shipped"]));
  for (const [state, words, tone] of [
    ["active", "active", "live"],
    ["awaiting_owner", "waiting for your decision", "attention"],
    ["verifying", "verifying", "live"],
    ["needs_work", "needs work", "bad"],
    ["fulfilled", "fulfilled", "ok"],
  ] as const) {
    const design = { ...released, state };
    const record = recordOf(design);
    const facts = factsOf(design, record);
    assert.equal(designStateWords(design, record, now), words);
    assert.deepEqual(designPills(design, record, now, false), [{ text: words, tone }]);
    assert.equal(stageWordsOf(facts, "done").Proposed, words);
    assert.equal(nowSentenceOf(facts, "done", null), designNowSentence(design, record));
    assert.doesNotMatch(nowSentenceOf(facts, "done", null), /Every contract of this design has released/);
    assert.equal(designWaits({ kind: "design", key: design.id, design, hung: [] }), state === "awaiting_owner");
    assert.equal(designAsks(design, record) !== "", state === "awaiting_owner");
  }
});
