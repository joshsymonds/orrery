import assert from "node:assert/strict";
import { test } from "node:test";

import { create } from "@bufbuild/protobuf";
import { type JSX, render } from "preact";
import { act } from "preact/test-utils";

import type { Conversation } from "./conversation";
import type { DesignRecord } from "./designrecords";
import { at } from "./fixtures/clock";
import { closureStep, designId, designOf, discoveryStep, lifeLines, proposedAll, recordOf, unorderedLine } from "./fixtures/design";
import type { DesignLogLine, DesignsGetResponse } from "./gen/orrery/v1/designs_pb";
import { type ConversationItem, ConversationItemSchema } from "./gen/orrery/v1/orrery_pb";
import { type DesignCalls, Reader, withDesignCalls } from "./reader";
import { installTestDom, removeTestDom } from "./testdom";

// Each test's name carries the token DesignBlockWeb: a design's started, split and returned records as round 8's section 4
// draws them, each a one-line DesignBlock in the conversation: the design started from it, its contracts ordered and split
// into, a scout or a reproduction that came back or ended, and a steelman pass that returned its verdict. The records are
// the fixture log lines, read with the design's record they name, at fixed times and a fixed now.

// now is 14:41, the fixtures' instant, after every line here.
const now = Number(at("@14:41"));

// itemOf is the conversation item the server draws for a log line of the design: its time, its what and ids, and its text,
// the what then the words on a new line.
function itemOf(line: DesignLogLine): ConversationItem {
  return create(ConversationItemSchema, {
    kind: "design",
    time: line.time,
    text: line.words === "" ? line.what : `${line.what}\n${line.words}`,
    design: { design: designId, what: line.what, ids: line.ids },
  });
}

// conversationOf is a conversation holding the items given.
function conversationOf(items: ConversationItem[]): Conversation {
  return { transcript: "t", seq: 1n, items, oldest: 0n, more: false, state: undefined, unfinished: [], queued: [], unsent: [] };
}

// callsOf is the design calls over the record given, which is held for the design when it is given, and recording each
// design a link opens with its anchor in opened.
function callsOf(record: DesignsGetResponse | undefined, opened: string[] = []): DesignCalls {
  const records = new Map<string, DesignRecord>();
  if (record !== undefined) {
    records.set(designId, { get: record, error: "" });
  }
  return { records, answer: async () => {}, openDesign: (design, anchor) => opened.push(`${design}#${anchor}`) };
}

// readerOf is the conversation of the items given, drawn by a reader at now.
function readerOf(items: ConversationItem[]): JSX.Element {
  return <Reader conversation={conversationOf(items)} seenAt={Infinity} now={now} open={false} />;
}

// linesOf reads each design block the reader drew as its tone, its mark, its label and its body's words.
function linesOf(container: HTMLElement): string[][] {
  return [...container.querySelectorAll<HTMLElement>(".design-record")].map((block) => [
    block.getAttribute("data-tone") ?? "",
    block.getAttribute("data-mark") ?? "",
    block.querySelector(".label")?.textContent ?? "",
    block.querySelector(".body")?.textContent ?? "",
  ]);
}

// withDom gives the check a container on the document, and removes it and the DOM however the check ends.
async function withDom(check: (container: HTMLElement) => void): Promise<void> {
  const window = installTestDom();
  const container = document.createElement("div");
  document.body.append(container);
  try {
    check(container);
  } finally {
    render(null, container);
    container.remove();
    await removeTestDom(window);
  }
}

// draw renders the element into the container, and flushes its effects.
function draw(container: HTMLElement, element: JSX.Element): void {
  act(() => {
    render(element, container);
  });
}

test("DesignBlockWeb: a design started from the conversation draws Started a design from this conversation, as a one-line block that opens the design", () =>
  withDom((container) => {
    const opened: string[] = [];
    draw(container, withDesignCalls(callsOf(undefined, opened), readerOf([itemOf(lifeLines.created)])));
    const block = container.querySelector<HTMLElement>(".design-record");
    assert.ok(block !== null, "the started line is drawn");
    assert.ok(block.classList.contains("oneline"), "the line is a one-line block");
    assert.deepEqual(linesOf(container), [["engine", "design", "Design", "Started a design from this conversation."]]);
    assert.equal(block.querySelector(".design-ref")?.textContent, "tide-alerts", "the line names the design by its short name");
    act(() => {
      block.querySelector<HTMLElement>(".design-ref")?.click();
    });
    assert.deepEqual(opened, [`${designId}#`], "the line's link opens the design");
  }));

test("DesignBlockWeb: the idea written line draws quietly, as the Director rewriting what was asked", () =>
  withDom((container) => {
    draw(container, withDesignCalls(callsOf(undefined), readerOf([itemOf(lifeLines.idea)])));
    assert.deepEqual(linesOf(container), [["quiet", "design", "Design", "The Director rewrote what you asked for."]]);
  }));

test("DesignBlockWeb: the first ordered line of a held record draws Split into N contracts, with the contracts' short names after a middot", () =>
  withDom((container) => {
    const record = recordOf(designOf(proposedAll), { log: Object.values(lifeLines) });
    draw(container, withDesignCalls(callsOf(record), readerOf([itemOf(lifeLines.first)])));
    assert.deepEqual(linesOf(container), [
      ["engine", "design", "Design", "Split into 4 contracts. · change-feed · office-alerts · pilot-push · alert-history"],
    ]);
  }));

test("DesignBlockWeb: a later ordered line reads Ordered with its contract and what it starts after, and so does the first with no record held", () =>
  withDom((container) => {
    const record = recordOf(designOf(proposedAll), { log: Object.values(lifeLines) });
    draw(container, withDesignCalls(callsOf(record), readerOf([itemOf(lifeLines.second)])));
    assert.deepEqual(linesOf(container), [["engine", "design", "Design", "Ordered office-alerts after change-feed."]]);
    draw(container, withDesignCalls(callsOf(undefined), readerOf([itemOf(lifeLines.first)])));
    assert.deepEqual(linesOf(container), [["engine", "design", "Design", "Ordered change-feed."]], "with no record held, the first ordered line is not a split");
  }));

test("DesignBlockWeb: an ordered line that orders the same contract again, after the first, reads Ordered and not Split", () =>
  withDom((container) => {
    const record = recordOf(designOf(proposedAll), { log: Object.values(lifeLines) });
    draw(container, withDesignCalls(callsOf(record), readerOf([itemOf(lifeLines.reordered)])));
    assert.deepEqual(linesOf(container), [["engine", "design", "Design", "Ordered change-feed."]], "only the first ordered line of the log splits");
  }));

test("DesignBlockWeb: an unordered line reads that its contract no longer starts after the contract whose edge was removed", () =>
  withDom((container) => {
    const record = recordOf(designOf(proposedAll), { log: [...Object.values(lifeLines), unorderedLine] });
    draw(container, withDesignCalls(callsOf(record), readerOf([itemOf(unorderedLine)])));
    assert.deepEqual(linesOf(container), [["engine", "design", "Design", "office-alerts no longer starts after change-feed."]]);
  }));

test("DesignBlockWeb: a discovery pass that returned needs your decision draws its verdict in round 8's words, in the attention tone", () =>
  withDom((container) => {
    const record = recordOf(designOf(proposedAll), { stage: { steps: [discoveryStep("NEEDS_DECISION")] }, log: Object.values(lifeLines) });
    draw(container, withDesignCalls(callsOf(record), readerOf([itemOf(lifeLines.discoveryReturned)])));
    assert.deepEqual(linesOf(container), [["attention", "steel", "Steelman", "Discovery returned: needs your decision."]]);
  }));

test("DesignBlockWeb: a discovery pass that returned blocked draws its verdict in the bad tone", () =>
  withDom((container) => {
    const record = recordOf(designOf(proposedAll), { stage: { steps: [discoveryStep("BLOCKED")] }, log: Object.values(lifeLines) });
    draw(container, withDesignCalls(callsOf(record), readerOf([itemOf(lifeLines.discoveryReturned)])));
    assert.deepEqual(linesOf(container), [["bad", "steel", "Steelman", "Discovery returned: blocked."]]);
  }));

test("DesignBlockWeb: a closure pass that returned ready draws its verdict in the engine's tone, and with no record held draws no verdict", () =>
  withDom((container) => {
    const record = recordOf(designOf(proposedAll), { stage: { steps: [closureStep("READY")] }, log: Object.values(lifeLines) });
    draw(container, withDesignCalls(callsOf(record), readerOf([itemOf(lifeLines.closureReturned)])));
    assert.deepEqual(linesOf(container), [["engine", "steel", "Steelman", "Closure returned: ready."]]);
    draw(container, withDesignCalls(callsOf(undefined), readerOf([itemOf(lifeLines.closureReturned)])));
    assert.deepEqual(linesOf(container), [["engine", "steel", "Steelman", "Closure returned."]]);
  }));

test("DesignBlockWeb: a scout or a reproduction that came back draws quietly, and a scout that ended draws its reason in the bad tone", () =>
  withDom((container) => {
    const items = [itemOf(lifeLines.scoutReturned), itemOf(lifeLines.scoutEnded), itemOf(lifeLines.reproduceReturned)];
    draw(container, withDesignCalls(callsOf(undefined), readerOf(items)));
    assert.deepEqual(linesOf(container), [
      ["quiet", "design", "Design", "The scout came back."],
      ["bad", "cross", "Design", "The scout ended without a return. · the API refused the request"],
      ["quiet", "design", "Design", "The reproduction came back."],
    ]);
  }));
