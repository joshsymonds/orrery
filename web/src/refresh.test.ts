import assert from "node:assert/strict";
import { test } from "node:test";

import { create, type MessageInitShape } from "@bufbuild/protobuf";

import { WatchResponseSchema } from "./gen/orrery/v1/orrery_pb";
import { changesRows } from "./refresh";

// A headless session the page lists as a row.
const session = "0123456789abcdef0123456789abcdef";

type Payload = NonNullable<MessageInitShape<typeof WatchResponseSchema>["event"]>;

function changes(event: Payload, sessionId = session): boolean {
  return changesRows(create(WatchResponseSchema, { seq: 8n, sessionId, event }));
}

test("changesRows: a pane session's events change the rows", () => {
  assert.equal(changes({ case: "sessionAdded", value: { pane: "%1" } }, "%1"), true);
  assert.equal(changes({ case: "sessionChanged", value: {} }, "%1"), true);
  assert.equal(changes({ case: "sessionRemoved", value: {} }, "%1"), true);
});

test("changesRows: a headless session's start, state change and prompt change the rows", () => {
  assert.equal(changes({ case: "engineAdded", value: { dir: "/work/agent", state: "working" } }), true);
  assert.equal(changes({ case: "engineChanged", value: { state: "idle" } }), true);
  assert.equal(changes({ case: "enginePrompt", value: { text: "go on" } }), true);
});

test("changesRows: only a finished main-conversation reply block changes a row", () => {
  assert.equal(changes({ case: "engineBlock", value: { kind: "text", role: "assistant", text: "done" } }), true);
  const others: Payload[] = [
    { case: "engineBlock", value: { kind: "tool_call", role: "assistant", name: "Bash" } },
    { case: "engineBlock", value: { kind: "tool_result", role: "user" } },
    { case: "engineBlock", value: { kind: "thinking", role: "assistant" } },
    { case: "engineBlock", value: { kind: "text", role: "assistant", parentToolUseId: "tu1" } },
    { case: "engineBlock", value: { kind: "text", role: "user" } },
  ];
  for (const block of others) {
    assert.equal(changes(block), false, JSON.stringify(block.value));
  }
});

test("changesRows: a request changes a row's newest reply unless it was refused", () => {
  assert.equal(changes({ case: "engineRequest", value: { kind: "permission" } }), true);
  assert.equal(changes({ case: "engineRequest", value: { kind: "permission", refused: true } }), false);
});

test("changesRows: streaming text, a background task, a turn's end, an interrupt and a withdrawn request change no row", () => {
  const payloads: Payload[] = [
    { case: "engineText", value: { messageId: "m1", index: 0, kind: "text", text: "so far" } },
    { case: "engineTask", value: { taskId: "t1", status: "running" } },
    { case: "engineTurnEnded", value: { subtype: "success" } },
    { case: "engineInterrupt", value: { turning: true } },
    { case: "engineRequestCanceled", value: { requestId: "r1" } },
  ];
  for (const payload of payloads) {
    assert.equal(changes(payload), false, payload.case);
  }
});

test("changesRows: an event of a kind the page does not know changes the rows", () => {
  assert.equal(changes({ case: undefined }), true);
});
