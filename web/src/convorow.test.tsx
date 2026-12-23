import assert from "node:assert/strict";
import { test } from "node:test";

import { type VNode, render } from "preact";

import { ConvoRow, type RunItem } from "./convorow";
import { shippedSlices } from "./fixtures/slices";
import type { HeldMove, HeldThing } from "./held";
import { rowsFrom, type Row } from "./rows";
import { assertNone, installTestDom, removeTestDom } from "./testdom";
import { buildTree, type Convo } from "./tree";

// Each test's name carries the words InboxTree ConvoRow: the conversation's row with what runs for it under it.

// tree is the inbox tree of the fixtures, as the page places them on the serving host.
const tree = buildTree({
  rows: rowsFrom(shippedSlices.panes.panes, shippedSlices.sessions.sessions, shippedSlices.headless.sessions),
  host: shippedSlices.host.host,
  view: "inbox",
});

// convoOf is the conversation the tree draws for the row key, which the fixtures must hold.
function convoOf(rowKey: string): Convo {
  const convo = tree.flatMap((project) => project.convos).find((candidate) => candidate.row.key === rowKey);
  if (convo === undefined) {
    throw new Error(`the fixture tree draws no conversation for ${rowKey}`);
  }
  return convo;
}

// lamp is the key of the conversation every test draws, and explore and dev are a sub-agent and a shell that run for it.
const lamp = "pane:halyard:%11";
const explore: RunItem = { key: "running:t1", who: "Explore", what: "Find every caller of keeperFor", quiet: false };
const dev: RunItem = { key: "running:t2", who: "shell", what: "just dev", quiet: true };

// callerRow draws the conversation's own row as the caller would, marked with its key so the test can find it.
function callerRow(row: Row): VNode {
  return <p class="caller" data-key={row.key} />;
}

// withConvo draws the lamp's conversation row in a fresh DOM, runs check on the container, and removes the DOM again.
async function withConvo(
  options: { running?: readonly RunItem[]; held?: HeldThing | null; move?: HeldMove; onSelect?: (key: string) => void },
  check: (container: HTMLElement) => void,
): Promise<void> {
  const window = installTestDom();
  const container = document.createElement("div");
  try {
    render(
      <ConvoRow
        convo={convoOf(lamp)}
        renderRow={callerRow}
        onSelect={options.onSelect ?? (() => {})}
        held={options.held}
        move={options.move}
        running={options.running}
      />,
      container,
    );
    check(container);
  } finally {
    render(null, container);
    await removeTestDom(window);
  }
}

// runRow is the drawn row of a running thing, which must be there.
function runRow(container: HTMLElement, item: RunItem): HTMLElement {
  const row = container.querySelector<HTMLElement>(`.steers > .row.run[data-key="${item.key}"]`);
  assert.ok(row !== null, `no row is drawn for ${item.key}`);
  return row;
}

test("InboxTree ConvoRow draws the caller's row first, then each running thing in order under it", () =>
  withConvo({ running: [explore, dev] }, (container) => {
    const first = container.querySelector(".convo-block")?.firstElementChild;
    assert.equal(first?.getAttribute("data-key"), lamp, "the caller's row heads the conversation's block");
    const under = first?.nextElementSibling;
    assert.equal(under?.className, "steers", "the running things follow the caller's row");
    assert.deepEqual(
      [...(under?.children ?? [])].map((row) => [
        row.getAttribute("data-key"),
        row.querySelector(".label")?.textContent,
        row.querySelector(".doing")?.textContent,
      ]),
      [
        ["running:t1", "Explore", "Find every caller of keeperFor"],
        ["running:t2", "shell", "just dev"],
      ],
    );
  }));

test("InboxTree ConvoRow draws the conversation's row alone when nothing runs for it", () =>
  withConvo({}, (container) => {
    assert.equal(container.children.length, 1, "more than the caller's row is drawn");
    assert.equal(container.firstElementChild?.getAttribute("data-key"), lamp);
    assertNone(container.querySelector(".convo-block"), "a conversation with nothing running draws a block");
    assertNone(container.querySelector(".steers"), "a conversation with nothing running draws rows under it");
  }));

test("InboxTree ConvoRow presses call onSelect with the pressed thing's key", () => {
  const pressed: string[] = [];
  return withConvo({ running: [explore, dev], onSelect: (key) => pressed.push(key) }, (container) => {
    runRow(container, dev).click();
    runRow(container, explore).click();
    assert.deepEqual(pressed, ["running:t2", "running:t1"]);
  });
});
