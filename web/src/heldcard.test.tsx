import assert from "node:assert/strict";
import { test } from "node:test";

import { render } from "preact";

import { HeldCard, type HeldPill, HeldSheet } from "./heldcard";
import { assertNone, assertSame, installTestDom, removeTestDom } from "./testdom";
import { styleDeclaration } from "./teststyle";

// Each test renders HeldCard or HeldSheet on its own, into a container on a fresh DOM, and checks the DOM it draws. Colours
// are read only as the style sheet declares them, and no test reads the clock.

const title = "Explore · Find every caller of keeperFor";
const pill: HeldPill = { text: "running · 2:05", tone: "live" };

const noop = () => undefined;

// withDom gives the check a container on a fresh DOM, and removes the container and the DOM however the check ends.
async function withDom(check: (container: HTMLElement) => void): Promise<void> {
  const window = installTestDom();
  const container = document.createElement("div");
  document.body.appendChild(container);
  try {
    check(container);
  } finally {
    render(null, container);
    container.remove();
    await removeTestDom(window);
  }
}

// one returns the first element under root that matches selector, which must be there.
function one(root: ParentNode, selector: string): HTMLElement {
  const found = root.querySelector<HTMLElement>(selector);
  assert.ok(found !== null, `no element matches ${selector}`);
  return found;
}

// all returns the elements under root that match selector, in document order.
function all(root: ParentNode, selector: string): HTMLElement[] {
  return Array.from(root.querySelectorAll<HTMLElement>(selector));
}

// card draws a HeldCard of a running sub-agent into the container, with what it did in its body and onFoldBack as its press.
function card(container: HTMLElement, onFoldBack: () => void = noop): void {
  render(
    <HeldCard title={title} pill={pill} move="" onFoldBack={onFoldBack}>
      <p>what it did</p>
    </HeldCard>,
    container,
  );
}

test("HeldCard FoldBack: the head's first line begins with Fold back, with its arrow and its words", () =>
  withDom((container) => {
    card(container);
    const first = one(container, ".held-head > .held-line").firstElementChild;
    assert.ok(first !== null && first.matches("button.fold-back"), "the head's first element is the Fold back button");
    assert.equal(first.getAttribute("aria-label"), "Fold back");
    assert.ok(first.querySelector("svg") !== null, "Fold back holds an arrow");
    assert.equal(one(first, "span").textContent, "Fold back");
    assert.ok(first.querySelector("kbd") === null);
  }));

test("HeldCard FoldBack: a press on Fold back calls onFoldBack once", () =>
  withDom((container) => {
    let presses = 0;
    card(container, () => {
      presses += 1;
    });
    one(container, "button.fold-back").click();
    assert.equal(presses, 1);
  }));

test("HeldCard FoldBack: the head holds no New window, no Close and no bare Back, and its only button is Fold back", () =>
  withDom((container) => {
    card(container);
    const head = one(container, ".held-head");
    assert.doesNotMatch(head.textContent ?? "", /New window/);
    assert.deepEqual(
      all(head, "button").map((button) => button.getAttribute("aria-label")),
      ["Fold back"],
    );
    assert.deepEqual(
      all(head, "kbd").map((key) => key.parentElement?.className),
      [],
    );
  }));

test("HeldCard: the head names the running thing after its working glyph, with its pill on the second line and its body under it", () =>
  withDom((container) => {
    card(container);
    assert.deepEqual(
      Array.from(one(container, ".held-head > .held-line").children).map((part) => part.className),
      ["fold-back", "held-mark", "held-kind", "held-title"],
    );
    assert.equal(one(container, ".held-kind").textContent, "running");
    assert.equal(one(container, ".held-title").textContent, title);
    assert.ok(one(container, ".held-mark").firstElementChild !== null, "no glyph is drawn");
    assert.deepEqual(
      all(container, ".held-head > .held-pills > .pill").map((drawn) => [drawn.textContent, drawn.dataset.tone]),
      [["running · 2:05", "live"]],
    );
    const body = one(container, ".held-card > .held-body");
    assert.equal(body.textContent, "what it did");
    assertSame(body.previousElementSibling, one(container, ".held-head"));
  }));

test("HeldCard OpenColour: the spine and Fold back are on var(--vada-ground-open), and Fold back's hover is on var(--vada-ground-open-hover)", () =>
  withDom((container) => {
    card(container);
    one(container, ".held-card > .held-spine");
    one(container, ".held-head > .held-line > button.fold-back");
    assert.equal(styleDeclaration(".held-spine", "background"), "var(--vada-ground-open)");
    assert.equal(styleDeclaration(".fold-back", "background"), "var(--vada-ground-open)");
    assert.equal(styleDeclaration(".fold-back:hover", "background"), "var(--vada-ground-open-hover)");
  }));

test("HeldLayout: the phone's sheet heads with its glyph, its kind word and its title, keeps its X at the right, has no Fold back, and a press on the X calls onClose", () =>
  withDom((container) => {
    let closes = 0;
    render(
      <HeldSheet
        title={title}
        pill={pill}
        move=""
        onClose={() => {
          closes += 1;
        }}
      >
        <p>what it did</p>
      </HeldSheet>,
      container,
    );
    const head = one(container, "section.held-sheet > .held-head > .held-line");
    assert.deepEqual(
      Array.from(head.children).map((part) => part.className),
      ["held-mark", "held-kind", "held-title", "held-close"],
    );
    assert.equal(one(head, ".held-kind").textContent, "running");
    assert.equal(one(head, ".held-title").textContent, title);
    assert.equal(one(container, ".held-sheet .held-pills > .pill").textContent, "running · 2:05");
    const close = one(head, "button.held-close");
    assert.equal(close.getAttribute("aria-label"), "Close");
    assertSame(head.lastElementChild, close, "the X is the head's last part");
    assertNone(container.querySelector(".fold-back"), "the sheet has no Fold back");
    close.click();
    assert.equal(closes, 1);
  }));
