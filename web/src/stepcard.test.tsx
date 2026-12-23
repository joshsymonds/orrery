import assert from "node:assert/strict";
import { test, type TestContext } from "node:test";

import { create } from "@bufbuild/protobuf";
import type { JSX } from "preact";
import { render } from "preact";
import { act } from "preact/test-utils";

import type { Conversation } from "./conversation";
import {
  type ConversationItem,
  ConversationItemSchema,
  ConversationStateSchema,
  PendingEventSchema,
} from "./gen/orrery/v1/orrery_pb";
import { clock, Reader } from "./reader";
import { StepCard, stepEventOf } from "./stepcard";
import { assertNone, installTestDom, removeTestDom } from "./testdom";
import { turn, until } from "./testwait";

// The step's end card, on its own and in the reader. A block is written as store.StepEndBlock writes it.

// stepBlock is the block of step's end: its attributes after the id, its brief, then the line that points to the return.
function stepBlock(step: string, attributes: string, brief: string[]): string {
  const lines = [...brief, `More: step_result id ${step}`];
  return `<orrery-event kind="step_end" id="step:${step}"${attributes}>\n${lines.join("\n")}\n</orrery-event>`;
}

const doneBlock = stepBlock("s1", ' agent="builder" end="done" status="passed"', ["Added the index.", "Ran the suite."]);

// eventItem is the prompt a caller event is delivered as.
function eventItem(text: string): ConversationItem {
  return create(ConversationItemSchema, { kind: "prompt", time: 100n, sender: "event", text });
}

// readerOf is a reader over items, of a session that holds one more step's end it has not taken.
function readerOf(items: ConversationItem[], stepResult?: (id: string) => Promise<string>): JSX.Element {
  const conversation: Conversation = {
    transcript: "t1",
    seq: 1n,
    items,
    oldest: 0n,
    more: false,
    state: create(ConversationStateSchema, {
      pending: [create(PendingEventSchema, { id: "step:s9", kind: "step_end", step: "s9", brief: "Held.", waits: "speak" })],
    }),
    unfinished: [],
    queued: [],
    unsent: [],
  };
  return <Reader conversation={conversation} seenAt={Number.POSITIVE_INFINITY} open={false} stepResult={stepResult} />;
}

// withDrawn draws element into a fresh DOM, runs check on its container, then removes it.
async function withDrawn(element: JSX.Element, check: (container: HTMLElement) => Promise<void> | void): Promise<void> {
  const window = installTestDom();
  const container = document.createElement("div");
  document.body.append(container);
  try {
    await act(() => {
      render(element, container);
    });
    await check(container);
  } finally {
    await act(() => {
      render(null, container);
    });
    container.remove();
    await removeTestDom(window);
  }
}

// settle waits until check holds, each round running inside act, so the renders a fold's read causes are applied before
// the next check.
function settle(t: TestContext, check: () => boolean, what: string): Promise<void> {
  return until(t.signal, check, what, { step: () => act(turn) });
}

function textsOf(root: ParentNode, selector: string): string[] {
  return [...root.querySelectorAll(selector)].map((element) => element.textContent ?? "");
}

// pressReturn clicks the summary of the card's return fold.
async function pressReturn(container: HTMLElement): Promise<void> {
  const summary = container.querySelector<HTMLElement>(".step-return > summary");
  assert.ok(summary !== null, "the card draws its return fold");
  await act(() => {
    summary.click();
  });
}

test("StepCard: a block's agent, end and brief are read unescaped, once, without its More line", () => {
  const text = stepBlock("s1", ' agent="a &amp; b" end="done" status="passed"', ["Kept &lt;b&gt; and &amp;lt;."]);
  assert.deepEqual(stepEventOf(text), { step: "s1", agent: "a & b", end: "done", brief: ["Kept <b> and &lt;."] });
});

test("StepCard: text that is no step's end, or a block with no end or status, is not read", () => {
  for (const text of [
    "Ship it.",
    stepBlock("s1", "", ["Added the index."]),
    stepBlock("s1", ' end="done"', ["Added the index."]),
    doneBlock.replace("step_end", "invented_end"),
  ]) {
    assert.equal(stepEventOf(text), null, text);
  }
});

test("StepCard: a delivered step end draws one card with its step, agent, end and brief, and a held one draws none", () =>
  withDrawn(readerOf([eventItem(doneBlock)]), (container) => {
    assert.equal(container.querySelectorAll(".step-card").length, 1, "only the delivered end draws a card");
    assert.deepEqual(textsOf(container, ".label"), ["STEP ENDED"]);
    assert.deepEqual(textsOf(container, ".who"), ["s1"]);
    assert.deepEqual(textsOf(container, ".words"), ["builder"]);
    assert.deepEqual(textsOf(container, ".head .at"), [clock(100n)]);
    assert.deepEqual(textsOf(container, ".end .chip"), ["done"]);
    assert.deepEqual(textsOf(container, ".step-summary"), ["Added the index.", "Ran the suite."]);
    assertNone(container.querySelector(".block.event"), "no EVENT block is drawn");
    assertNone(container.querySelector(".step-return"), "a reader with no result call draws no fold");
  }));

test("StepCard: an event that is no step's end, and an owner's prompt holding a block, draw as they are", () => {
  const owners = create(ConversationItemSchema, { kind: "prompt", time: 101n, sender: "owner", text: doneBlock });
  return withDrawn(readerOf([eventItem("The background build finished."), owners]), (container) => {
    assertNone(container.querySelector(".step-card"), "no step card is drawn");
    assert.deepEqual(textsOf(container, ".label"), ["EVENT", "YOU"]);
  });
});

test("StepCard: a brief draws its Markdown, and marks the find's current match in the line that holds it", () => {
  const event = { step: "s1", agent: "", end: "stopped", brief: ["Stopped at `just check`.", "Reason: check failed."] };
  const second = "Stopped at just check.\nReason: check failed.".lastIndexOf("check");
  return withDrawn(<StepCard event={event} query="check" current={second} />, (container) => {
    assert.deepEqual(textsOf(container, ".step-summary code"), ["just check"]);
    const current = [...container.querySelectorAll(".step-summary")].map((line) => line.querySelectorAll("mark.current").length);
    assert.equal(container.querySelectorAll("mark").length, 2, "both matches are marked");
    assert.deepEqual(current, [0, 1], "only the second line holds the current match");
    assertNone(container.querySelector(".words"), "a step with no agent names none");
  });
});

test("StepCard: each end draws its tone and its chip", async () => {
  const ends = [
    ["done", "ok", "done"],
    ["returned", "ok", "returned"],
    ["stopped", "quiet", "stopped"],
    ["failed", "bad", "failed"],
    ["checks_failed", "bad", "checks failed"],
    ["engine_restarted", "bad", "engine restarted"],
  ];
  for (const [end, tone, word] of ends) {
    await withDrawn(<StepCard event={{ step: "s1", agent: "builder", end, brief: [] }} />, (container) => {
      assert.equal(container.querySelector(".block.stepend")?.getAttribute("data-tone"), tone, end);
      assert.deepEqual(textsOf(container, ".end .chip"), [word], end);
    });
  }
});

test("StepCard: opening the return reads the step's result once, and draws JSON pretty-printed and other text whole", async (t) => {
  const returns = [
    ['{"answer":"Finished."}', '{\n  "answer": "Finished."\n}'],
    ["Finished.\n\n12 passed.\n", "Finished.\n\n12 passed.\n"],
  ];
  for (const [result, drawn] of returns) {
    const asked: string[] = [];
    const stepResult = async (id: string) => {
      asked.push(id);
      return result;
    };
    await withDrawn(readerOf([eventItem(doneBlock)], stepResult), async (container) => {
      assert.equal(container.querySelector("details")?.open, false, "the return is folded at first");
      assert.deepEqual(asked, [], "a folded return is not read");
      await pressReturn(container);
      await settle(t, () => container.querySelector(".step-return pre") !== null, "the return is drawn");
      assert.deepEqual(textsOf(container, ".step-return pre"), [drawn]);
      await pressReturn(container);
      await pressReturn(container);
      await act(turn);
      assert.deepEqual(asked, ["s1"], "the return is read once, by the step's id");
    });
  }
});

test("StepCard: a return that cannot be read says so, without the server's text", async (t) => {
  const stepResult = () => Promise.reject(new Error("server text: secret detail"));
  await withDrawn(readerOf([eventItem(doneBlock)], stepResult), async (container) => {
    await pressReturn(container);
    await settle(t, () => container.querySelector(".step-return .error") !== null, "the failed read draws its line");
    assert.deepEqual(textsOf(container, ".step-return .error"), ["return could not be loaded"]);
    assert.equal(container.textContent?.includes("secret detail"), false);
  });
});
