import assert from "node:assert/strict";
import { test } from "node:test";

import { create } from "@bufbuild/protobuf";
import { render } from "preact";

import type { Conversation } from "./conversation";
import { type ConversationItem, ConversationItemSchema, ConversationStateSchema } from "./gen/orrery/v1/orrery_pb";
import { Reader } from "./reader";
import { assertNone, assertSame, installTestDom, removeTestDom } from "./testdom";

// The blocked item is the transcript's one line for a turn that blocked the conversation: the total tool time and the turn's
// blocked time, then the longest call's tool, its label and its time. The tests mount the reader over invented items, with
// a fixed clock given as now, so no timer runs and no wall clock is read.

// localAt is the unix seconds of a minute of 20 November 2026 in local time, as the reader's items carry them.
function localAt(hour: number, minute: number): bigint {
  return BigInt(Math.floor(new Date(2026, 10, 20, hour, minute).getTime() / 1000));
}

// now is the clock the reader is given: noon that day, so no item is ahead of it.
const now = Number(localAt(12, 0));

// seenAt is the owner's last look, after every item the tests draw, so none of them is new.
const seenAt = Number(localAt(23, 59));

// blockedItem is the blocked item of a turn drawn at 14:02: its longest call's tool, input and seconds, and the turn's
// blocked seconds.
function blockedItem(tool: string, input: string, seconds: bigint, blockedSeconds: bigint): ConversationItem {
  return create(ConversationItemSchema, { kind: "blocked", time: localAt(14, 2), tool, input, seconds, blockedSeconds });
}

// callItem is a tool call of tool with input, under id, drawn at 14:00.
function callItem(id: string, tool: string, input: string): ConversationItem {
  return create(ConversationItemSchema, { kind: "tool", time: localAt(14, 0), tool, input, id });
}

// conversationOf is a conversation that holds the items given and nothing else.
function conversationOf(items: ConversationItem[]): Conversation {
  return {
    transcript: "t1",
    seq: 1n,
    items,
    oldest: 0n,
    more: false,
    state: create(ConversationStateSchema, {}),
    unfinished: [],
    queued: [],
    unsent: [],
  };
}

// withReader draws the reader over the items given, with now as its clock, and removes its DOM however the check ends.
async function withReader(items: ConversationItem[], check: (container: HTMLElement) => void, detailed = true): Promise<void> {
  const window = installTestDom();
  const container = document.createElement("div");
  try {
    render(<Reader detailed={detailed} conversation={conversationOf(items)} seenAt={seenAt} now={now} open={false} />, container);
    check(container);
  } finally {
    render(null, container);
    await removeTestDom(window);
  }
}

// blockedLinesOf returns the blocked lines the reader draws, in order.
function blockedLinesOf(container: HTMLElement): HTMLElement[] {
  return [...container.querySelectorAll<HTMLElement>(".reader > .t .line.blocked")];
}

test("BlockedTurnLine: the detailed view draws one line that reads Tool time, the turn's blocked time, then the longest Bash call's tool, its label as machine text and its time", () =>
  withReader([blockedItem("Bash", "go test ./internal/rota -count=1", 125n, 130n)], (container) => {
    const lines = blockedLinesOf(container);
    assert.equal(lines.length, 1, "one line is drawn for the turn");
    assert.deepEqual(
      [...lines[0].children].map((part) => part.textContent),
      ["Tool time", "2:10", "Shell", "go test ./internal/rota -count=1", "2:05"],
      "the line reads the word, the blocked time, the tool, the label and the call's time",
    );
    assert.equal(
      lines[0].querySelector("code.arg")?.textContent,
      "go test ./internal/rota -count=1",
      "a Bash call's label is machine text",
    );
  }));

test("BlockedTurnLine: a call of another tool draws its label as words, not as machine text", () =>
  withReader([blockedItem("Read", "internal/rota/keeper.go", 4n, 130n)], (container) => {
    const [line] = blockedLinesOf(container);
    assert.equal(line.querySelector(".name")?.textContent, "Read", "the tool is drawn as the call's name");
    assert.equal(line.querySelector(".arg")?.textContent, "internal/rota/keeper.go", "the label is drawn");
    assert.equal(line.querySelector(".arg")?.tagName, "SPAN", "the label is words, not a code element");
    assertNone(line.querySelector("code"), "no part of a Read call's line is machine text");
  }));

test("BlockedTurnLine: the blocked line is a row of its own after the calls before it, and it is not a button, so a press opens nothing", () =>
  withReader(
    [
      callItem("c1", "Read", "internal/rota/query.go"),
      callItem("c2", "Read", "internal/rota/keeper.go"),
      callItem("c3", "Grep", "keeperFor"),
      blockedItem("Grep", "keeperFor", 9n, 12n),
    ],
    (container) => {
      const rows = container.querySelectorAll(".reader > .t");
      assert.equal(rows.length, 2, "the three calls are one run row, and the blocked line is the row after it");
      const [line] = blockedLinesOf(container);
      assert.equal(line.tagName, "DIV", "the blocked line is drawn as a line, not as a button");
      assertSame(rows[1].querySelector(".line.blocked"), line, "the blocked line is the second row");
    },
  ));

test("a long successful call does not leave a blocked notice in the conversation", () =>
  withReader(
    [callItem("c", "Bash", "make"), blockedItem("Bash", "make", 600n, 600n)],
    container => {
      assert.equal(blockedLinesOf(container).length, 0);
      assert.ok(container.textContent?.includes("make"));
      assertNone(container.querySelector(".running"));
    },
    false,
  ));
