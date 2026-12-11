import assert from "node:assert/strict";
import { test } from "node:test";

import { create, type MessageInitShape } from "@bufbuild/protobuf";

import {
  contractLeftWords,
  contractQuestionsOf,
  designAsks,
  orderWaitOf,
  ownsNothingState,
  runningStepsOf,
  stepOfRecords,
  stepSubject,
  stepWords,
} from "./designrows";
import { listWords } from "./designwords";
import {
  type Design,
  DesignSchema,
  type DesignStep,
  DesignStepSchema,
  type DesignsGetResponse,
  DesignsGetResponseSchema,
} from "./gen/orrery/v1/designs_pb";

// Each test's name carries the word DesignRows: the words a design and the things it owns read in the inbox's tree, its
// rail and its project's page (round 8, section 4).

const now = 100_000;

// design is a design of the conversation, with the contracts the init gives.
function design(init: MessageInitShape<typeof DesignSchema> = {}): Design {
  return create(DesignSchema, { id: "work/tide-alerts", title: "Tide alerts", conversation: "conv", created: BigInt(now - 30), ...init });
}

// record is a design's record whose stage holds the steps and questions the init gives.
function record(stage: MessageInitShape<typeof DesignsGetResponseSchema>["stage"] = {}): DesignsGetResponse {
  return create(DesignsGetResponseSchema, { stage });
}

// stepOf is a step of the work/d design of the kind, looking into the subject.
function stepOf(kind: string, subject: string): DesignStep {
  return create(DesignStepSchema, { step: "st1", kind, subject });
}

test("DesignRows a step goes by its kind's word: a research step is a scout, a pass is the steelman's, led by its kind", () => {
  assert.deepEqual(stepWords(stepOf("research", "How is a table published?\nmore"), "work/d"), { who: "scout", what: "How is a table published?" });
  assert.deepEqual(stepWords(stepOf("reproduce", "go test ./tables"), "work/d"), { who: "reproduce", what: "go test ./tables" });
  assert.deepEqual(stepWords(stepOf("discovery", "the four drafts"), "work/d"), { who: "steelman", what: "discovery · the four drafts" });
  assert.deepEqual(stepWords(stepOf("closure", ""), "work/d"), { who: "steelman", what: "closure" });
});

test("DesignRows a pass of the steelman, whose subject is its own design's id, looks into nothing more than its design", () => {
  assert.equal(stepSubject(stepOf("discovery", "work/d"), "work/d"), "");
  assert.deepEqual(stepWords(stepOf("closure", "work/d"), "work/d"), { who: "steelman", what: "closure" });
  assert.equal(stepSubject(stepOf("research", "Who is on shift?"), "work/d"), "Who is on shift?");
});

test("DesignRows the running steps are the record's steps that run, in the order they started, keyed running:<id>", () => {
  const held = record({
    steps: [
      { step: "s3", kind: "discovery", subject: "the drafts", status: "running", created: 30n },
      { step: "s1", kind: "research", subject: "Who is on shift?", status: "running", created: 10n },
      { step: "s2", kind: "research", subject: "Where is it sent?", status: "returned", created: 20n },
    ],
  });
  assert.deepEqual(
    runningStepsOf("work/tide-alerts", held).map((step) => [step.key, step.who, step.what, step.started]),
    [
      ["running:s1", "scout", "Who is on shift?", 10],
      ["running:s3", "steelman", "discovery · the drafts", 30],
    ],
  );
  assert.deepEqual(runningStepsOf("work/tide-alerts", undefined), [], "a record not held runs nothing");
});

test("DesignRows stepOfRecords finds a step among the held records, with its design", () => {
  const records = new Map([
    ["work/a", { get: record({ steps: [{ step: "s1", kind: "research", subject: "q" }] }) }],
    ["work/b", { get: null }],
  ]);
  assert.equal(stepOfRecords(records, "s1")?.design, "work/a");
  assert.equal(stepOfRecords(records, "s9"), null);
});

test("DesignRows a design asks its open questions, then what its proposed contracts leave", () => {
  const proposed = (id: string) => ({ id, state: "proposed" });
  const all = design({ contracts: [proposed("work/a"), proposed("work/b"), proposed("work/c")] });
  assert.equal(designAsks(all, undefined), "each contract has something for you");
  const asked = record({ questions: [{ id: 1n, text: "a?" }, { id: 2n, text: "b?" }, { id: 3n, text: "c?", answer: "yes", answered: 5n }] });
  assert.equal(designAsks(all, asked), "2 questions open · each contract has something for you");
  const some = design({ contracts: [proposed("work/a"), { id: "work/b", state: "accepted" }, { id: "work/c", state: "set_aside" }] });
  assert.equal(designAsks(some, undefined), "1 contract has something for you");
  assert.equal(designAsks(design({ contracts: [proposed("work/a")] }), undefined), "its contract has something for you");
  assert.equal(designAsks(design({ contracts: [{ id: "work/a", state: "accepted" }] }), undefined), "", "an accepted design asks nothing");
});

test("DesignRows a design that owns nothing says when it started, that it researches, the steelman's pass, and its questions", () => {
  assert.deepEqual(ownsNothingState(design(), undefined, now), [{ text: "started just now", asks: false }]);
  assert.deepEqual(ownsNothingState(design({ created: BigInt(now - 300) }), undefined, now), [{ text: "started 5m ago", asks: false }]);
  const researching = record({
    steps: [{ step: "s1", kind: "research", status: "running" }],
    questions: [{ id: 1n }, { id: 2n }, { id: 3n }, { id: 4n }],
  });
  assert.deepEqual(ownsNothingState(design(), researching, now), [
    { text: "researching", asks: false },
    { text: "4 questions for you", asks: true },
  ]);
  const passing = record({ steps: [{ step: "s2", kind: "discovery", status: "running" }] });
  assert.deepEqual(ownsNothingState(design(), passing, now), [{ text: "steelman: discovery running", asks: false }]);
});

test("DesignRows an epic its design's order holds waits for the contracts it starts after that have not shipped", () => {
  const tide = design({
    contracts: [
      { id: "work/change-feed", state: "accepted", epic: "work/change-feed", epicPhase: "released" },
      { id: "work/office-alerts", state: "accepted", epic: "work/office-alerts", epicPhase: "building", after: ["work/change-feed"] },
      { id: "work/pilot-push", state: "accepted", epic: "work/pilot-push", epicPhase: "building", after: ["work/change-feed"] },
      {
        id: "work/alert-history",
        state: "accepted",
        epic: "work/alert-history",
        epicPhase: "held",
        after: ["work/office-alerts", "work/pilot-push"],
      },
    ],
  });
  assert.equal(orderWaitOf(tide, "work/alert-history"), "waits for office-alerts and pilot-push");
  assert.equal(orderWaitOf(tide, "work/office-alerts"), "", "an epic that is building waits on no order");
  const gaps = design({
    contracts: [
      { id: "work/pilot-push", state: "accepted", epic: "work/pilot-push", epicPhase: "ended_with_gaps" },
      { id: "work/alert-history", state: "accepted", epic: "work/alert-history", epicPhase: "held", after: ["work/pilot-push"] },
    ],
  });
  assert.equal(orderWaitOf(gaps, "work/alert-history"), "cannot start: pilot-push ended with gaps");
  const aside = design({
    contracts: [
      { id: "work/pilot-push", state: "set_aside" },
      { id: "work/alert-history", state: "accepted", epic: "work/alert-history", epicPhase: "held", after: ["work/pilot-push"] },
    ],
  });
  assert.equal(orderWaitOf(aside, "work/alert-history"), "cannot start: pilot-push was set aside");
  const shipped = design({
    contracts: [
      { id: "work/a", state: "accepted", epicPhase: "released" },
      { id: "work/b", state: "accepted", epic: "work/b", epicPhase: "held", after: ["work/a"] },
    ],
  });
  assert.equal(orderWaitOf(shipped, "work/b"), "waits its turn");
  // A draft is not one of the design's contracts and has no epic to ship, so the epic waits for it by name.
  const drafted = design({
    contracts: [
      { id: "work/a", state: "accepted", epicPhase: "released" },
      { id: "work/b", state: "accepted", epic: "work/b", epicPhase: "held", after: ["work/a", "work/port-names"] },
    ],
    drafts: [{ id: "work/port-names" }],
  });
  assert.equal(orderWaitOf(drafted, "work/b"), "waits for port-names");
});

test("DesignRows a contract leaves its decisions and its design's questions about it, else waits to be read and accepted", () => {
  assert.equal(contractLeftWords(1, 0), "1 decision");
  assert.equal(contractLeftWords(2, 1), "2 decisions · 1 question");
  assert.equal(contractLeftWords(0, 0), "ready for you to read and accept");
  const asked = record({ questions: [{ id: 1n, contract: "work/a" }, { id: 2n, contract: "work/b" }, { id: 3n, contract: "work/a", answer: "x", answered: 5n }] });
  assert.equal(contractQuestionsOf(asked, "work/a"), 1);
});

test("DesignRows a row's names are joined as the design page's listWords joins them, as a sentence lists them", () => {
  assert.equal(listWords(["a"]), "a");
  assert.equal(listWords(["a", "b"]), "a and b");
  assert.equal(listWords(["a", "b", "c"]), "a, b and c");
});
