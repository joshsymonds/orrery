import assert from "node:assert/strict";
import { test } from "node:test";

import { create } from "@bufbuild/protobuf";

import type { Conversation } from "./conversation";
import {
  ConversationItemSchema,
  ConversationStateSchema,
  QueuedMessageSchema,
  type ConversationItem,
  type QueuedMessage,
} from "./gen/orrery/v1/orrery_pb";
import { promptHeld, sendingEntry, unsentEntries, withoutTexts, type Sending } from "./sending";

// prompt makes a prompt item of text whose message is the id of the client message that sent it, or none.
function prompt(text: string, message = ""): ConversationItem {
  return create(ConversationItemSchema, { kind: "prompt", text, message, time: 100n });
}

function reply(text: string): ConversationItem {
  return create(ConversationItemSchema, { kind: "reply", text, time: 101n });
}

function queuedMessage(promptId: string, text: string): QueuedMessage {
  return create(QueuedMessageSchema, { promptId, text, state: "queued" });
}

function held(items: ConversationItem[], queued: QueuedMessage[] = []): Conversation {
  return {
    transcript: "t1",
    seq: 1n,
    items,
    oldest: 0n,
    more: false,
    state: create(ConversationStateSchema, {}),
    unfinished: [],
    queued,
    unsent: [],
  };
}

// entry makes a sent message under promptId, whose delivered receipt has or has not arrived.
function entry(text: string, promptId: string, delivered = false): Sending {
  return { promptId, text, delivered };
}

test("an entry is sent once a prompt item whose message is its id is held, whatever its text", () => {
  const entries = [entry("fix the build", "p1"), entry("run the tests", "p2")];
  const conversation = held([prompt("fix the build", "p1")]);
  assert.deepEqual(unsentEntries(entries, conversation), [entries[1]]);
});

test("an entry is sent by the held prompt with its id wherever that prompt sits among the items", () => {
  const entries = [entry("fix the build", "p1")];
  assert.deepEqual(unsentEntries(entries, held([prompt("fix the build", "p1"), reply("done")])), []);
  assert.deepEqual(unsentEntries(entries, held([reply("done"), prompt("fix the build", "p1")])), []);
});

test("an entry with the same text as a held prompt under another message id is unsent", () => {
  const entries = [entry("fix the build", "p2")];
  const conversation = held([prompt("fix the build", "p1")]);
  assert.deepEqual(unsentEntries(entries, conversation), entries);
});

test("a transcript that echoes an entry's text with no message id leaves the entry unsent", () => {
  const entries = [entry("fix the build", "p1")];
  assert.equal(unsentEntries(entries, held([prompt("fix the build")])), entries);
  assert.equal(unsentEntries(entries, held([prompt("fix the build "), reply("done")])), entries);
});

test("an entry is sent once its message is in the held queued set, and is still unsent for another id", () => {
  const entries = [entry("fix the build", "p1"), entry("run the tests", "p2")];
  const conversation = held([], [queuedMessage("p1", "fix the build")]);
  assert.deepEqual(unsentEntries(entries, conversation), [entries[1]]);
});

test("a delivered entry is still unsent until a prompt with its id is held", () => {
  const entries = [entry("fix the build", "p1", true)];
  assert.equal(unsentEntries(entries, held([prompt("fix the build")])), entries);
  assert.deepEqual(unsentEntries(entries, held([prompt("fix the build", "p1")])), []);
});

test("with no conversation held every entry is unsent, and the same array comes back when none is sent", () => {
  const entries = [entry("fix the build", "p1")];
  assert.equal(unsentEntries(entries, null), entries);
  const conversation = held([prompt("other", "p9")]);
  assert.equal(unsentEntries(entries, conversation), entries);
});

test("promptHeld holds a prompt item whose message is the id, and no prompt for an empty id", () => {
  assert.equal(promptHeld("p1", [prompt("fix", "p1")]), true);
  assert.equal(promptHeld("p1", [prompt("fix")]), false);
  assert.equal(promptHeld("", [prompt("fix")]), false);
});

test("sendingEntry makes the entry of a send whose delivered receipt has not arrived", () => {
  assert.deepEqual(sendingEntry({ promptId: "p2", text: "fix" }), { promptId: "p2", text: "fix", delivered: false });
});

test("withoutTexts takes one entry for each text, in order, and matches text trimmed", () => {
  const entries = [entry("fix", "p1"), entry("tests", "p2"), entry("fix", "p3")];
  assert.deepEqual(withoutTexts(entries, [" fix\n", "tests"]), [entries[2]]);
});

test("withoutTexts returns the same array when no text matches", () => {
  const entries = [entry("fix", "p1")];
  assert.equal(withoutTexts(entries, ["other"]), entries);
  assert.equal(withoutTexts(entries, []), entries);
});
