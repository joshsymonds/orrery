// The fixture slice variants of the head's page stories: each is a copy of the sample slices with what its story draws, and
// importing them leaves the sample slices as they are.

import assert from "node:assert/strict";
import { test } from "node:test";

import type { ConversationState, SessionsWatchConversationResponse } from "../gen/orrery/v1/orrery_pb";
import { fullSlices, hotSlices, warmupSession } from "./head";
import { sampleSlices, type Slices } from "./slices";

// warmupStream is the warm-up session's stream of the slices. It fails the test when the slices hold none.
function warmupStream(slices: Slices): SessionsWatchConversationResponse {
  const stream = slices.sessionStreams.get(warmupSession);
  assert.ok(stream !== undefined, "the slices hold the warm-up session's stream");
  return stream;
}

// warmupState is the state of the warm-up session's stream. It fails the test when the stream holds none.
function warmupState(slices: Slices): ConversationState {
  const state = warmupStream(slices).state;
  assert.ok(state !== undefined, "the warm-up session's stream holds its state");
  return state;
}

test("fixtures/head: importing head.ts leaves the sample slices as they are", () => {
  assert.deepEqual(sampleSlices.host.stats.map((stat) => stat.level), ["ok", "ok", "ok", "ok"]);
  assert.deepEqual(warmupState(sampleSlices).background, []);
  assert.equal(warmupState(sampleSlices).context?.tokens, 152000n);
});

test("fixtures/head: hotSlices' host has cpu warn, ram crit, disk and net ok", () => {
  assert.deepEqual(
    hotSlices.host.stats.map((stat) => [stat.label, stat.level]),
    [["cpu", "warn"], ["ram", "crit"], ["disk", "ok"], ["net", "ok"]],
  );
});

test("fixtures/head: hotSlices' warm-up context is 174000 of 200000", () => {
  const context = warmupState(hotSlices).context;
  assert.ok(context !== undefined, "the warm-up session's state holds its context");
  assert.deepEqual([context.tokens, context.window], [174000n, 200000n]);
});

test("fixtures/head: fullSlices' warm-up has the two running agents and the running shell", () => {
  const state = warmupState(fullSlices);
  assert.deepEqual(
    state.background.map((task) => [task.type, task.subagentType, task.description, task.status]),
    [
      ["agent", "Explore", "Find every caller of keeperFor", "running"],
      ["agent", "reviewer", "Review the query change", "running"],
      ["shell", "", "pnpm dev --port 5173", "running"],
    ],
  );
});

test("fixtures/head: fullSlices' warm-up transcript is long enough to scroll, at least 30 items", () => {
  assert.ok(warmupStream(fullSlices).items.length >= 30, "the transcript holds at least 30 items");
});
