import assert from "node:assert/strict";
import { test } from "node:test";

import { type JSX, render } from "preact";

import { Icon, StateGlyph } from "./glyphs";
import { installTestDom, removeTestDom } from "./testdom";

// Each test's name carries the token Glyphs: the glyphs draw on their own, outside any page.

// drawn renders element into a fresh DOM, runs check on the container, and removes the DOM again.
async function drawn(element: JSX.Element, check: (container: HTMLElement) => void): Promise<void> {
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

// one returns the first element of container that matches selector, which the drawing must hold.
function one(container: ParentNode, selector: string): Element {
  const found = container.querySelector(selector);
  assert.ok(found !== null, `no element matches ${selector}`);
  return found;
}

test("Glyphs: a StateGlyph names its state's word in its accessible name and title, and carries data-state", () =>
  drawn(<StateGlyph state="waiting" />, (container) => {
    const glyph = one(container, "svg.glyph");
    assert.equal(glyph.getAttribute("data-state"), "waiting");
    assert.equal(glyph.getAttribute("aria-label"), "waiting on you");
    assert.equal(one(glyph, "title").textContent, "waiting on you");
  }));

test("Glyphs: a StateGlyph of a limit names it apart from a held one, which shares its drawing", async () => {
  await drawn(<StateGlyph state="limited" />, (container) => {
    assert.equal(one(container, "svg.glyph").getAttribute("aria-label"), "waiting on a limit");
  });
  await drawn(<StateGlyph state="held" />, (container) => {
    assert.equal(one(container, "svg.glyph").getAttribute("aria-label"), "held");
  });
});

test("Glyphs: a StateGlyph of a state it does not know draws idle", () =>
  drawn(<StateGlyph state="bogus" />, (container) => {
    const glyph = one(container, "svg.glyph");
    assert.equal(glyph.getAttribute("data-state"), "idle");
    assert.equal(glyph.getAttribute("aria-label"), "idle");
  }));

// shapes is a glyph's drawing: the markup of each shape it draws, without its title.
function shapes(glyph: Element): string {
  return [...glyph.children]
    .filter((child) => child.localName !== "title")
    .map((child) => child.outerHTML)
    .join("");
}

test("Glyphs: a StateGlyph of a broken state names it broken and draws its own drawing, apart from failed's cross and idle's ring", async () => {
  let brokenShapes = "";
  await drawn(<StateGlyph state="broken" />, (container) => {
    const glyph = one(container, "svg.glyph");
    assert.equal(glyph.getAttribute("data-state"), "broken");
    assert.equal(glyph.getAttribute("aria-label"), "broken");
    assert.equal(one(glyph, "title").textContent, "broken");
    brokenShapes = shapes(glyph);
  });
  await drawn(<StateGlyph state="failed" />, (container) => {
    assert.notEqual(shapes(one(container, "svg.glyph")), brokenShapes, "failed keeps its own drawing");
  });
  await drawn(<StateGlyph state="idle" />, (container) => {
    assert.notEqual(shapes(one(container, "svg.glyph")), brokenShapes, "broken is not the idle ring");
  });
});

test("Glyphs: an Icon with a label is named, and one without is hidden", async () => {
  await drawn(<Icon name="back" label="Back" />, (container) => {
    const icon = one(container, "svg.icon");
    assert.equal(icon.getAttribute("role"), "img");
    assert.equal(icon.getAttribute("aria-label"), "Back");
    assert.equal(icon.getAttribute("aria-hidden"), null);
  });
  await drawn(<Icon name="back" />, (container) => {
    const icon = one(container, "svg.icon");
    assert.equal(icon.getAttribute("aria-hidden"), "true");
    assert.equal(icon.getAttribute("role"), null);
    assert.equal(icon.getAttribute("aria-label"), null);
  });
});

test("Glyphs: a filled Icon draws its path filled with currentColor and no stroke", () =>
  drawn(<Icon name="play" />, (container) => {
    const path = one(container, "svg.icon > path");
    assert.equal(path.getAttribute("fill"), "currentColor");
    assert.equal(path.getAttribute("stroke"), "none");
  }));
