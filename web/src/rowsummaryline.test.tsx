import assert from "node:assert/strict";
import { test } from "node:test";

import { type JSX, render } from "preact";

import { InboxRow, type RowMore } from "./inboxrow";
import type { Row } from "./rows";
import { styleDeclaration } from "./teststyle";
import { assertNone, installTestDom, removeTestDom } from "./testdom";

// Each test's name starts with the words RowSummaryLine: a row's second line is its conversation summary, clamped to two
// lines, and a waiting, failed or tool-running row keeps the one line it drew before.

const now = 1000;

const more: RowMore = { open: false, items: [], toggle: () => {}, close: () => {} };

// A waiting pane whose stored question asks which way, with two options.
const waitingQuestion = JSON.stringify({
  questions: [{ question: "Which way?", options: [{ label: "1 Left" }, { label: "2 Right" }] }],
});

// rowOf is an idle pane row, which a test overrides in the fields it names.
function rowOf(init: Partial<Row>): Row {
  return {
    key: "pane:box:%3",
    id: "%3",
    archiveId: "",
    kind: "pane",
    label: "build",
    project: "/work/app",
    host: "box",
    state: "idle",
    summary: "",
    question: "",
    questionHash: "",
    tool: "",
    changed: now - 60,
    seen: now - 60,
    unseen: false,
    archived: false,
    putOff: false,
    archiveKind: "none",
    ...init,
  };
}

// headlessRow is an idle headless session, whose summary is its newest reply and whose conversation summary is given.
function headlessRow(init: Partial<Row>): Row {
  return rowOf({
    key: "session:h1",
    id: "h1",
    archiveId: "h1",
    kind: "session",
    label: "notes",
    project: "/work/notes",
    archiveKind: "headless",
    summary: "the newest reply",
    ...init,
  });
}

async function withRow(element: JSX.Element, check: (container: HTMLElement) => void): Promise<void> {
  const window = installTestDom();
  const container = document.createElement("div");
  try {
    render(element, container);
    check(container);
  } finally {
    render(null, container);
    await removeTestDom(window);
  }
}

function lineOf(row: Row): JSX.Element {
  return <InboxRow row={row} now={now} cursor={false} more={more} onOpen={() => {}} onSeen={() => {}} />;
}

test("RowSummaryLine: an idle pane row draws its conversation summary as its second line, in the two-line class", () =>
  withRow(lineOf(rowOf({ conversationSummary: "Plans the import in two passes." })), (container) => {
    const line = container.querySelector(".l2");
    assert.equal(line?.textContent, "Plans the import in two passes.", "the summary is the second line");
    assert.equal(line?.getAttribute("class"), "l2 two", "the line is in the two-line class");
  }));

test("RowSummaryLine: an idle headless row draws its conversation summary, not its newest reply, as its second line", () =>
  withRow(lineOf(headlessRow({ conversationSummary: "Drafts the guide." })), (container) => {
    const line = container.querySelector(".l2");
    assert.equal(line?.textContent, "Drafts the guide.", "the conversation summary is the second line");
    assert.equal(line?.getAttribute("class"), "l2 two", "the line is in the two-line class");
  }));

test("RowSummaryLine: the stylesheet clamps the two-line class to two lines, wrapping its text", () => {
  assert.equal(styleDeclaration(".inbox .row .l2.two", "display"), "-webkit-box", "the line is a box");
  assert.equal(styleDeclaration(".inbox .row .l2.two", "-webkit-line-clamp"), "2", "the line is clamped to two lines");
  assert.equal(styleDeclaration(".inbox .row .l2.two", "white-space"), "normal", "the line wraps where the base line does not");
});

test("RowSummaryLine: a waiting, a failed and a tool-running row keep today's one line", async () => {
  await withRow(
    lineOf(
      rowOf({
        state: "waiting",
        question: waitingQuestion,
        questionHash: "hash",
        unseen: true,
        conversationSummary: "Plans the import in two passes.",
      }),
    ),
    (container) => {
      const line = container.querySelector(".l2");
      assert.equal(line?.textContent, "Which way?", "the waiting row asks its question");
      assert.equal(line?.getAttribute("class"), "l2 asks", "the waiting line keeps its asks style and not the two-line class");
    },
  );
  await withRow(
    lineOf(headlessRow({ state: "failed", summary: "exit 2: tests failed", conversationSummary: "Fixes the build." })),
    (container) => {
      const line = container.querySelector(".l2");
      assert.equal(line?.textContent, "exit 2: tests failed", "the failed row draws its reason");
      assert.equal(line?.getAttribute("class"), "l2 one", "the failed line keeps its one-line class");
    },
  );
  const tool = JSON.stringify({ id: "toolu_1", name: "Bash", input: "go test ./...", start: now - 75 });
  await withRow(
    lineOf(rowOf({ state: "working", tool, conversationSummary: "Plans the import in two passes." })),
    (container) => {
      const line = container.querySelector(".l2");
      assert.equal(line?.textContent, "Shell go test ./... · 1:15", "the tool-running row draws its tool");
      assert.equal(line?.getAttribute("class"), "l2 one", "the tool line keeps its one-line class");
    },
  );
});

test("RowSummaryLine: a row with no summary draws no second line, and a headless row's newest reply is not drawn", async () => {
  await withRow(lineOf(rowOf({ conversationSummary: "" })), (container) => {
    assertNone(container.querySelector(".l2"), "the pane with no summary draws no second line");
  });
  await withRow(lineOf(headlessRow({ conversationSummary: "" })), (container) => {
    assertNone(container.querySelector(".l2"), "the headless row with no summary draws no second line");
  });
});
