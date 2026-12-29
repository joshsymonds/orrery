import assert from "node:assert/strict";
import { test } from "node:test";

import { type VNode, render } from "preact";

import { ConvoRow, type RunItem } from "./convorow";
import { sampleSlices } from "./fixtures/slices";
import type { HeldThing } from "./held";
import { type Row, rowsFrom } from "./rows";
import { styleDeclaration } from "./teststyle";
import { assertNone, installTestDom, removeTestDom } from "./testdom";
import { buildTree, type Convo } from "./tree";

// Each test's name carries the word OpenColour, for the colours the held rows and tab are drawn in, or HeldLayout, for the
// necks. The tests read the DOM and the declarations of style.css, never pixels.

// tree is the inbox tree of the fixtures, as the page places it on the serving host.
const tree = buildTree({
  rows: rowsFrom(sampleSlices.panes.panes, sampleSlices.sessions.sessions, sampleSlices.headless.sessions),
  host: sampleSlices.host.host,
  view: "inbox",
});

// lampKey is the conversation the tests draw, and explore and dev the sub-agent and the shell running for it, of which the
// sub-agent is held open.
const lampKey = "pane:halyard:%11";
const explore: RunItem = { key: "running:t1", who: "Explore", what: "Find every caller of keeperFor", quiet: false };
const dev: RunItem = { key: "running:t2", who: "shell", what: "just dev", quiet: true };
const heldRun: HeldThing = { key: explore.key, convo: lampKey };

// lampConvo is the lamp's conversation as the tree draws it, which the fixtures must hold.
function lampConvo(): Convo {
  const convo = tree.flatMap((project) => project.convos).find((candidate) => candidate.key === lampKey);
  if (convo === undefined) {
    throw new Error(`the fixture tree draws no conversation for ${lampKey}`);
  }
  return convo;
}

// callerRow draws the conversation's own row as the caller would, marked with its key so the test can find it.
function callerRow(row: Row): VNode {
  return <p class="caller" data-key={row.key} />;
}

// draw renders the conversation's ConvoRow with held and running, runs check on the container, and removes the DOM again.
async function draw(
  held: HeldThing | null,
  running: readonly RunItem[],
  check: (container: HTMLElement) => void,
): Promise<void> {
  const window = installTestDom();
  const container = document.createElement("div");
  try {
    render(
      <ConvoRow convo={lampConvo()} renderRow={callerRow} onSelect={() => {}} held={held} running={running} />,
      container,
    );
    check(container);
  } finally {
    render(null, container);
    await removeTestDom(window);
  }
}

test("OpenColour the held thing's row is the only row data-held=open, and its row and neck are on var(--vada-ground-open)", () => {
  assert.equal(styleDeclaration('.inbox .row[data-held="open"]', "background"), "var(--vada-ground-open)", "the open row is on the open ground");
  assert.equal(styleDeclaration('.inbox .row[data-held="open"]', "--held-ground"), "var(--vada-ground-open)", "the open row's neck takes the open ground");
  assert.ok(styleDeclaration(".inbox .row[data-held]::before", "background")?.includes("var(--held-ground)"), "the neck is drawn on the held ground");
  return draw(heldRun, [explore, dev], (container) => {
    const open = container.querySelectorAll('[data-held="open"]');
    assert.equal(open.length, 1, "one row is held open");
    assert.equal(open[0].getAttribute("data-key"), explore.key, "the held sub-agent's row is the one open");
    assert.equal(open[0].classList.contains("run"), true, "the open row is a running thing's");
  });
});

test("OpenColour the open row is on var(--vada-ground-open-hover) under the pointer", () => {
  assert.equal(styleDeclaration('.inbox .row[data-held="open"]:hover', "background"), "var(--vada-ground-open-hover)", "the hovered open row is the hover colour");
  assert.equal(styleDeclaration('.inbox .row[data-held="open"]:hover', "--held-ground"), "var(--vada-ground-open-hover)", "the hovered neck is the hover colour");
});

test("OpenColour the conversation's row is data-held=convo, on surface-page", () => {
  assert.equal(styleDeclaration('.inbox .row[data-held="convo"]', "background"), "var(--vada-surface-page)", "the conversation's row is on the page's ground");
  return draw(heldRun, [explore, dev], (container) => {
    const row = container.querySelector('[data-held="convo"]');
    assert.equal(row?.getAttribute("data-key"), lampKey, "the conversation's row is marked convo");
  });
});

test("OpenColour the conversation's block is the tab, data-held=tab, on surface-raised", () => {
  assert.equal(styleDeclaration('.inbox .convo-block[data-held="tab"]', "background"), "var(--vada-surface-raised)", "the tab is on the bracket's ground");
  return draw(heldRun, [explore, dev], (container) => {
    assert.equal(container.querySelector(".convo-block")?.getAttribute("data-held"), "tab", "the conversation's block is the tab");
  });
});

test("OpenColour a conversation that holds a thing its list does not draw marks its own row alone, with no tab", () =>
  draw(heldRun, [], (container) => {
    assert.equal(container.querySelector('[data-held="convo"]')?.getAttribute("data-key"), lampKey, "the conversation's row is marked convo");
    assert.equal(container.querySelectorAll("[data-held]").length, 1, "nothing else is marked");
  }));

test("OpenColour rows of a conversation that holds nothing carry no data-held, nor does one that holds another conversation's thing", async () => {
  await draw(null, [explore, dev], (container) => {
    assertNone(container.querySelector("[data-held]"), "no row is marked when nothing is held");
  });
  await draw({ key: explore.key, convo: "pane:halyard:%22" }, [explore, dev], (container) => {
    assertNone(container.querySelector("[data-held]"), "no row is marked for a thing another conversation holds");
  });
});

test("HeldLayout the necks of the conversation's row and of the open row are drawn inside their rows, and the list clips them at its edge", () => {
  assert.equal(styleDeclaration(".inbox .row", "position"), "relative", "a row is the containing block of its neck");
  assert.equal(styleDeclaration(".inbox .row[data-held]::before", "position"), "absolute", "a neck is positioned in its row");
  assert.equal(styleDeclaration(".inbox .row[data-held]::before", "left"), "100%", "a neck starts at its row's right edge");
  assert.equal(styleDeclaration(".inbox-rows", "overflow-x"), "hidden", "the scrolling list clips a neck at its right edge");
});
