import assert from "node:assert/strict";
import { test } from "node:test";

import { render } from "preact";
import { act } from "preact/test-utils";

import { DesignPage, type DesignPageProps } from "./designpage";
import { at } from "./fixtures/clock";
import { designOf, ideaOf, proposedAll, recordOf } from "./fixtures/design";
import { noticeClock } from "./noticewords";
import { assertNone, installTestDom, removeTestDom } from "./testdom";

// now is 14:41, the fixtures' instant. The idea's times are fixed in the fixtures, so no clock is read.
const now = Number(at("@14:41"));

// noAnswer is the answer a press that is not under test sends: it resolves and records nothing.
const noAnswer = async () => {};

// withPage renders DesignPage with the props given into a fresh container, runs check on it, and removes it.
async function withPage(props: Partial<DesignPageProps>, check: (container: HTMLElement) => Promise<void> | void): Promise<void> {
  const window = installTestDom();
  const container = document.createElement("div");
  document.body.append(container);
  try {
    await act(() => {
      render(
        <DesignPage design={designOf()} get={null} error="" now={now} onOpenContract={() => undefined} onAnswer={noAnswer} {...props} />,
        container,
      );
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

// textOf is an element's text with its runs of space made one, or null for no element.
function textOf(element: Element | null | undefined): string | null {
  return element === null || element === undefined ? null : (element.textContent ?? "").replace(/\s+/g, " ").trim();
}

// lededBy returns the lede of the page: the section labelled what you asked for, and fails when none is drawn.
function lededBy(root: ParentNode): HTMLElement {
  const found = root.querySelector<HTMLElement>('section[aria-label="what you asked for"]');
  assert.ok(found, "the lede is drawn");
  return found;
}

test("DesignIdeaWeb: a design with an idea opens on What you asked for: the idea as its summary, then the door", async () => {
  const design = designOf(proposedAll, [], ideaOf);
  await withPage(
    { design, get: recordOf(design), conversation: { label: "tidepool · Stale tables", endedAt: null, onOpen: () => undefined } },
    (container) => {
      const lede = lededBy(container);
      assert.deepEqual(
        [...lede.children].map((child) => child.className),
        ["idea", "doors"],
        "the idea block is the lede's first thing, and the door follows it",
      );
      const idea = lede.querySelector<HTMLElement>(".idea");
      assert.equal(textOf(idea?.querySelector(".lbl")), "What you asked for");
      assert.equal(textOf(idea?.querySelector(".summary")), "Alert the harbour office and the pilots on shift when the publisher changes a tide table (tables/publish.go), so no pilot is shown yesterday’s table.");
      assert.equal(textOf(idea?.querySelector(".why")), `written by the Director from this conversation, ${noticeClock(at("@13:06"))}`);
    },
  );
});

test("DesignIdeaWeb: the idea's code spans are drawn as code, as the page draws its other Markdown text", async () => {
  const design = designOf(proposedAll, [], ideaOf);
  await withPage({ design, get: recordOf(design) }, (container) => {
    const summary = lededBy(container).querySelector<HTMLElement>(".idea .summary");
    assert.ok(summary, "the idea's summary is drawn");
    const code = [...summary.querySelectorAll("code")];
    assert.deepEqual(code.map(textOf), ["tables/publish.go"], "the span in backticks is code, and the backticks are gone");
    assert.ok(!(summary.textContent ?? "").includes("`"), "a backtick is left in the summary");
  });
});

test("DesignIdeaWeb: the why line's time is the newest of the owner's messages, whatever their order, and the idea's own time when it names none", async () => {
  const newest = designOf(proposedAll, [], { ...ideaOf, ideaMessages: [at("@13:02"), at("@13:06"), at("@13:04")] });
  await withPage({ design: newest, get: recordOf(newest) }, (container) => {
    assert.equal(
      textOf(lededBy(container).querySelector(".idea .why")),
      `written by the Director from this conversation, ${noticeClock(at("@13:06"))}`,
      "the why line names the newest message, not the first or the last",
    );
  });
  const unnamed = designOf(proposedAll, [], { ...ideaOf, ideaMessages: [] });
  await withPage({ design: unnamed, get: recordOf(unnamed) }, (container) => {
    assert.equal(
      textOf(lededBy(container).querySelector(".idea .why")),
      `written by the Director from this conversation, ${noticeClock(at("@13:07"))}`,
      "the why line names the idea's time when no message is named",
    );
  });
});

test("DesignIdeaWeb: a design with no idea opens on no idea block, and the lede holds nothing, not even an empty section", async () => {
  const none = designOf(proposedAll);
  await withPage({ design: none, get: recordOf(none) }, (container) => {
    const lede = lededBy(container);
    assertNone(lede.querySelector(".idea"), "an idea block is drawn for a design with no idea");
    assert.equal(lede.children.length, 0, "the lede draws something for a design with no idea");
  });
  // A design whose idea is empty draws no block, though it names messages and a time.
  const emptied = designOf(proposedAll, [], { idea: "", ideaMessages: [at("@13:06")], ideaTime: at("@13:07") });
  await withPage({ design: emptied, get: recordOf(emptied) }, (container) => {
    assertNone(lededBy(container).querySelector(".idea"), "an idea block is drawn for an empty idea");
    assert.equal(lededBy(container).children.length, 0, "the lede draws something for an empty idea");
  });
});
