import assert from "node:assert/strict";
import { test } from "node:test";

import { create, type MessageInitShape } from "@bufbuild/protobuf";

import {
  ContractSchema,
  ContractsGetResponseSchema,
  ContractStateChangeSchema,
  ContractVersionSchema,
} from "./gen/orrery/v1/contracts_pb";
import {
  DesignApproachSchema,
  DesignChoiceSchema,
  DesignContractSchema,
  DesignDecisionSchema,
  DesignDelegationSchema,
  DesignLedgerItemSchema,
  DesignQuestionSchema,
  DesignSchema,
  DesignsGetResponseSchema,
  DesignStageSchema,
  DesignStepSchema,
  RecordMakerSchema,
} from "./gen/orrery/v1/designs_pb";
import { EpicSchema, EpicsGetResponseSchema } from "./gen/orrery/v1/epics_pb";
import { contractPills, contractTone, designDots, designPills, epicPills, type HeldPill } from "./heldhead";
import { noticeClock } from "./noticewords";

// Each test reads the held head's words from invented records, at an invented now, and checks the pills, tones and stands
// they give. Nothing reads the clock.

const now = 100_000;

// listed is a design's contract: its id under the invented repository, its state and its epic's phase.
function listed(name: string, state: string, epicPhase = "", after: string[] = [], position = 1n) {
  return create(DesignContractSchema, {
    id: `invented-repo/${name}`,
    state,
    epic: epicPhase === "" ? "" : `invented-repo/${name}`,
    epicPhase,
    after: after.map((id) => `invented-repo/${id}`),
    position,
  });
}

// designOf is an invented design with the contracts given, made at now less an hour.
function designOf(contracts: ReturnType<typeof listed>[] = []) {
  return create(DesignSchema, { id: "invented-repo-1234567/tide-alerts", title: "Tide alerts", created: BigInt(now - 3600), contracts });
}

// recordOf is an invented design record with the stage and parts given.
function recordOf(init: MessageInitShape<typeof DesignsGetResponseSchema> = {}) {
  return create(DesignsGetResponseSchema, { stage: create(DesignStageSchema, {}), ...init });
}

// step is a stage step of kind, started seconds before now, with its status and verdict. A pass that returned with a verdict
// other than blocked counted toward the budget, as the server records it.
function step(kind: string, ago: number, status: string, verdict = "", subject = "a question") {
  const counted = status !== "running" && status !== "" && verdict !== "" && verdict !== "BLOCKED";
  return create(DesignStepSchema, { kind, created: BigInt(now - ago), status, verdict, subject, counted });
}

// question is an open question with its id, or a settled one, answered a minute before now, when answer is given.
function question(id: bigint, answer = "") {
  return create(DesignQuestionSchema, { id, answer, answered: answer === "" ? 0n : BigInt(now - 60) });
}

// texts is the words and tones of pills, for one comparison.
function texts(pills: HeldPill[]): [string, string][] {
  return pills.map((pill) => [pill.text, pill.tone]);
}

test("HeldHead designDots: one dot per contract in position order, toned as the design page reads its stand and round 8's dotOf tones it", () => {
  const design = designOf([
    listed("history", "proposed", "", [], 4n),
    listed("feed", "accepted", "released", [], 1n),
    listed("office", "accepted", "building", [], 2n),
    listed("pilots", "set_aside", "", [], 3n),
  ]);
  assert.deepEqual(designDots(design), ["ok", "live", "draft", "attention"]);
  assert.deepEqual(designDots(designOf([listed("a", "accepted", "held")])), ["quiet"], "an epic waiting its turn is a quiet dot");
  assert.deepEqual(designDots(designOf([listed("a", "accepted", "releasing")])), ["engine"]);
  assert.deepEqual(
    designDots(designOf([listed("feed", "accepted", "ended_with_gaps", [], 1n), listed("office", "accepted", "held", ["feed"], 2n)])),
    ["attention", "attention"],
    "an epic that ended with gaps, and one that cannot start after it, are attention",
  );
  assert.deepEqual(designDots(designOf()), [], "a design with no contracts has no dots: its face is its mark");
});

// contractOf is an invented listed contract, proposed by default, changed six minutes before now.
function contractOf(init: MessageInitShape<typeof ContractSchema> = {}) {
  return create(ContractSchema, {
    id: "invented-repo/office-alerts",
    state: "proposed",
    version: 1n,
    openDecisions: 1n,
    changed: BigInt(now - 360),
    ...init,
  });
}

// getOf is an invented Get of the contract with versions up to newest, leaving a decision unless init says otherwise.
function getOf(newest: bigint, init: MessageInitShape<typeof ContractsGetResponseSchema> = {}) {
  const versions = Array.from({ length: Number(newest) }, (_, index) => create(ContractVersionSchema, { version: BigInt(index + 1) }));
  return create(ContractsGetResponseSchema, { versions, left: [{ kind: "decision", ref: "D1", text: "a decision" }], ...init });
}

// leaving is a Get's left list of one item of the kind given, as the stage records what it left.
function leaving(kind: string) {
  return [{ kind, ref: "", text: "" }];
}

test("HeldHead contractPills: a proposal says its version and how long ago it changed, in attention", () => {
  assert.deepEqual(texts(contractPills(contractOf(), null, undefined, now)), [["proposed · v1 · 6m", "attention"]]);
  assert.equal(contractTone(contractOf(), null), "attention");
});

test("HeldHead contractPills: a proposal with nothing left is ready, one the stage is revising is being revised, and a refused proposal says it was not proposed, as the design page reads its Get", () => {
  const ready = getOf(1n, { left: [] });
  assert.deepEqual(texts(contractPills(contractOf({ openDecisions: 0n }), ready, undefined, now)), [
    ["proposed · nothing left · v1 · 6m", "attention"],
  ]);
  const revising = getOf(1n, { left: leaving("revising") });
  assert.deepEqual(texts(contractPills(contractOf(), revising, undefined, now)), [["being revised · v1 · 6m", "live"]]);
  assert.equal(contractTone(contractOf(), revising), "live");
  const refused = getOf(1n, { left: leaving("refused") });
  assert.deepEqual(texts(contractPills(contractOf(), refused, undefined, now)), [["refused by the checks · not proposed", "bad"]]);
  assert.equal(contractTone(contractOf(), refused), "bad");
});

test("HeldHead contractPills: an accepted contract says where its epic stands, and that the conversation accepted it for him when it did", () => {
  const accepted = contractOf({ state: "accepted", version: 2n });
  const office = listed("office-alerts", "accepted", "building");
  const epic = { contract: office, contracts: [office] };
  assert.deepEqual(texts(contractPills(accepted, null, epic, now)), [["accepted · v2 · its epic is building", "ok"]]);
  const forYou = getOf(2n, {
    states: [create(ContractStateChangeSchema, { state: "accepted", maker: create(RecordMakerSchema, { kind: "conversation" }) })],
  });
  assert.deepEqual(texts(contractPills(accepted, forYou, epic, now)), [["accepted for you · v2 · its epic is building", "ok"]]);
  const waiting = listed("office-alerts", "accepted", "held");
  assert.deepEqual(texts(contractPills(accepted, null, { contract: waiting, contracts: [waiting] }, now)), [
    ["accepted · v2 · its epic waits its turn", "ok"],
  ]);
  const feed = listed("change-feed", "accepted", "building");
  const after = listed("office-alerts", "accepted", "held", ["change-feed"]);
  assert.deepEqual(texts(contractPills(accepted, null, { contract: after, contracts: [feed, after] }, now)), [
    ["accepted · v2 · its epic waits for change-feed", "ok"],
  ], "a waiting epic says what it waits for, as the design page says it");
  assert.equal(contractTone(accepted, null), "ok");
});

test("HeldHead contractPills: a contract set aside says so plainly, and its mark is at ink 4", () => {
  const aside = contractOf({ state: "set_aside" });
  assert.deepEqual(texts(contractPills(aside, null, undefined, now)), [["set aside · v1 · 6m", "quiet"]]);
  assert.equal(contractTone(aside, null), "aside");
});

test("HeldHead designPills: proposed contracts are counted, and a design partly accepted counts both and names what is set aside", () => {
  const four = designOf(["feed", "office", "pilots", "history"].map((name) => listed(name, "proposed")));
  assert.deepEqual(texts(designPills(four, null, now, false)), [["4 contracts proposed", "attention"]]);
  assert.deepEqual(texts(designPills(designOf([listed("office", "proposed")]), null, now, false)), [["1 contract proposed", "attention"]]);
  const mixed = designOf([
    listed("change-feed", "accepted"),
    listed("office-alerts", "accepted"),
    listed("pilot-push", "set_aside"),
    listed("alert-history", "proposed"),
  ]);
  assert.deepEqual(texts(designPills(mixed, null, now, false)), [
    ["2 of 4 accepted", "ok"],
    ["1 proposed", "attention"],
    ["pilot-push set aside", "quiet"],
  ]);
  assert.deepEqual(texts(designPills(four, null, now, true)).at(-1), ["its conversation ended", "quiet"]);
});

test("HeldHead designPills: once every contract is accepted, the pills say what is released, what is building and what cannot go on", () => {
  const building = designOf([
    listed("change-feed", "accepted", "building"),
    listed("office-alerts", "accepted", "held", ["change-feed"]),
    listed("pilot-push", "accepted", "held", ["change-feed"]),
    listed("alert-history", "accepted", "held", ["office-alerts"]),
  ]);
  assert.deepEqual(texts(designPills(building, null, now, false)), [
    ["4 of 4 accepted", "ok"],
    ["change-feed is building", "live"],
  ]);
  const running = designOf([
    listed("change-feed", "accepted", "released"),
    listed("office-alerts", "accepted", "building"),
    listed("pilot-push", "accepted", "reviewing"),
    listed("alert-history", "accepted", "held", ["office-alerts"]),
  ]);
  assert.deepEqual(texts(designPills(running, null, now, false)), [
    ["1 of 4 released", "ok"],
    ["2 building", "live"],
  ]);
  const released = designOf(["a", "b", "c", "d"].map((name) => listed(name, "accepted", "released")));
  assert.deepEqual(texts(designPills(released, null, now, false)), [["released · 4 of 4", "ok"]]);
  const gaps = designOf([
    listed("change-feed", "accepted", "released"),
    listed("office-alerts", "accepted", "done"),
    listed("pilot-push", "accepted", "ended_with_gaps"),
    listed("alert-history", "accepted", "held", ["pilot-push"]),
  ]);
  assert.deepEqual(texts(designPills(gaps, null, now, false)), [
    ["2 of 4 released", "ok"],
    ["pilot-push ended with gaps", "attention"],
    ["alert-history cannot start", "attention"],
  ]);
});

test("HeldHead designPills: what the conversation accepted for him under his delegation is counted in the engine's tone", () => {
  const design = designOf([
    listed("change-feed", "accepted"),
    listed("office-alerts", "accepted"),
    listed("pilot-push", "accepted"),
    listed("alert-history", "proposed"),
  ]);
  const record = recordOf({
    delegations: [
      create(DesignDelegationSchema, {
        decisions: ["change-feed", "office-alerts", "pilot-push"].map((name) =>
          create(DesignDecisionSchema, { kind: "accept", ref: `invented-repo/${name}` }),
        ),
      }),
    ],
  });
  assert.deepEqual(texts(designPills(design, record, now, false)), [
    ["3 accepted for you", "engine"],
    ["1 proposed", "attention"],
  ]);
});

test("HeldHead designPills: a design with no contracts says nothing until its record is read, then when it started", () => {
  assert.deepEqual(designPills(designOf(), null, now, false), []);
  assert.deepEqual(texts(designPills(designOf(), recordOf(), now, false)), [
    [`started ${noticeClock(BigInt(now - 3600))}`, "live"],
  ]);
});

test("HeldHead designPills: research says how long it has run while a scout is out, how many scouts failed and were started again, and what it asks", () => {
  const steps = [
    step("research", 240, "done"),
    step("research", 200, "", "", "office volume"),
    step("research", 60, "running", "", "office volume"),
  ];
  const record = recordOf({
    stage: create(DesignStageSchema, { steps, questions: [question(1n), question(2n), question(3n), question(4n)] }),
  });
  assert.deepEqual(texts(designPills(designOf(), record, now, false)), [
    ["research · 4m", "live"],
    ["1 step failed · started again", "bad"],
    ["4 questions for you", "attention"],
  ]);
});

test("HeldHead designPills: compared approaches wait on him, a chosen one is being drafted, and one open question is named by its id", () => {
  const approaches = [1n, 2n, 3n].map((seq) => create(DesignApproachSchema, { seq }));
  const asked = create(DesignStageSchema, { steps: [step("research", 600, "done")], questions: [question(1n, "yes"), question(3n)] });
  assert.deepEqual(texts(designPills(designOf(), recordOf({ stage: asked, approaches }), now, false)), [
    ["3 approaches compared", "attention"],
    ["Q3 is open", "attention"],
  ]);
  const chosen = recordOf({ stage: asked, approaches, choice: create(DesignChoiceSchema, { approach: 1n }) });
  assert.deepEqual(texts(designPills(designOf(), chosen, now, false)), [
    ["drafting", "live"],
    ["Q3 is open", "attention"],
  ]);
});

test("HeldHead designPills: the steelman's newest pass says its clock while it runs, its verdict once it returns, and running again after a failed or blocked pass", () => {
  const pills = (steps: ReturnType<typeof step>[], ledger: string[] = [], init: MessageInitShape<typeof DesignStageSchema> = {}) =>
    texts(
      designPills(
        designOf(),
        recordOf({
          stage: create(DesignStageSchema, {
            steps,
            ledger: ledger.map((disposition) => create(DesignLedgerItemSchema, { disposition })),
            ...init,
          }),
        }),
        now,
        false,
      ),
    );
  assert.deepEqual(pills([step("discovery", 192, "running")]), [["steelman: discovery · 3:12", "live"]]);
  assert.deepEqual(pills([step("discovery", 900, "done", "NEEDS_DECISION")], ["open", "adopted"]), [
    ["steelman: needs your decision", "attention"],
  ]);
  assert.deepEqual(pills([step("discovery", 900, "done", "NEEDS_DECISION")], ["adopted"]), [["revising after discovery", "live"]]);
  assert.deepEqual(pills([step("discovery", 900, "done", "READY")]), [["steelman: ready", "ok"]]);
  assert.deepEqual(pills([step("discovery", 900, ""), step("discovery", 30, "running")]), [
    ["steelman: the step failed", "bad"],
    ["running again", "live"],
  ]);
  assert.deepEqual(pills([step("discovery", 900, "done", "REVISE"), step("closure", 127, "running")]), [
    ["steelman: closure · 2:07", "live"],
  ]);
  assert.deepEqual(pills([step("discovery", 900, "done", "REVISE"), step("closure", 300, "done", "BLOCKED"), step("closure", 30, "running")]), [
    ["closure: blocked", "bad"],
    ["running again", "live"],
  ]);
  assert.deepEqual(pills([step("discovery", 900, "done", "REVISE"), step("closure", 300, "done", "STILL_OPEN")]), [
    ["closure: still open", "quiet"],
  ]);
  assert.deepEqual(pills([step("discovery", 900, "done", "REVISE"), step("closure", 300, "done", "CHANGE_INDUCED_CONCERN")]), [
    ["closure: a change raised a concern", "quiet"],
  ]);
  assert.deepEqual(pills([step("discovery", 900, "done", "REVISE")], [], { closureSkipped: true }), [["closure: skipped", "quiet"]]);
});

test("HeldHead designPills: decisions delegated to the conversation lead, in the engine's tone, until it has accepted anything for him", () => {
  const record = recordOf({
    stage: create(DesignStageSchema, { steps: [step("discovery", 20, "running")] }),
    delegations: [create(DesignDelegationSchema, { kinds: ["answer"] })],
  });
  assert.deepEqual(texts(designPills(designOf(), record, now, false)), [
    ["decisions delegated", "engine"],
    ["steelman: discovery · 0:20", "live"],
  ]);
});

test("HeldHead epicPills: an epic's pills are its state and, when something blocks it, its blocker, as its page's title row words them", () => {
  const paused = create(EpicsGetResponseSchema, { epic: create(EpicSchema, { slug: "office-alerts", live: true }), paused: true });
  assert.deepEqual(texts(epicPills(paused, now)), [["paused", "quiet"]]);
});
