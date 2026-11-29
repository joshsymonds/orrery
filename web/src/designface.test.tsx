import assert from "node:assert/strict";
import { test } from "node:test";

import { render } from "preact";

import { iconPath } from "./glyphs";
import { DesignFace } from "./designface";
import type { DotTone } from "./heldhead";
import { assertNone, installTestDom, removeTestDom } from "./testdom";
import { styleDeclaration } from "./teststyle";

// Each test renders DesignFace into a container on a fresh DOM and checks the dots it draws, or the mark. Colours are read
// only as the style sheet declares them.

// withFace renders the face of dots into a container and runs check on it.
async function withFace(dots: readonly DotTone[], check: (container: HTMLElement) => void): Promise<void> {
  const window = installTestDom();
  const container = document.createElement("div");
  document.body.appendChild(container);
  try {
    render(<DesignFace dots={dots} />, container);
    check(container);
  } finally {
    render(null, container);
    container.remove();
    await removeTestDom(window);
  }
}

test("DesignFace: a design with contracts is a grid of one dot per contract, each in its tone", () =>
  withFace(["ok", "live", "attention", "draft"], (container) => {
    const dots = Array.from(container.querySelectorAll<HTMLElement>(".dotgrid > i"));
    assert.deepEqual(
      dots.map((dot) => dot.dataset.tone),
      ["ok", "live", "attention", "draft"],
    );
    assert.equal(container.querySelector(".dotgrid")?.getAttribute("aria-hidden"), "true");
  }));

test("DesignFace: the grid is one column for one dot, two for up to four, and three past that, and draws nine dots at most", () =>
  withFace(["ok"], (container) => {
    assert.equal(container.querySelector<HTMLElement>(".dotgrid")?.dataset.columns, "1");
    render(<DesignFace dots={["ok", "ok", "ok", "ok"]} />, container);
    assert.equal(container.querySelector<HTMLElement>(".dotgrid")?.dataset.columns, "2");
    render(<DesignFace dots={Array.from({ length: 11 }, (): DotTone => "quiet")} />, container);
    assert.equal(container.querySelector<HTMLElement>(".dotgrid")?.dataset.columns, "3");
    assert.equal(container.querySelectorAll(".dotgrid > i").length, 9);
  }));

test("DesignFace: a design with no contract yet is its mark", () =>
  withFace([], (container) => {
    assertNone(container.querySelector(".dotgrid"), "a design with no contract draws no dots");
    assert.equal(container.querySelector("svg.design-mark path")?.getAttribute("d"), iconPath("design"));
  }));

test("DesignFace: each tone is its role's colour, a quiet dot ink 4 and a draft dot a hollow ring", () => {
  assert.equal(styleDeclaration('.dotgrid > i[data-tone="attention"]', "background"), "var(--o-role-attention)");
  assert.equal(styleDeclaration('.dotgrid > i[data-tone="live"]', "background"), "var(--o-role-live)");
  assert.equal(styleDeclaration('.dotgrid > i[data-tone="ok"]', "background"), "var(--o-role-ok)");
  assert.equal(styleDeclaration('.dotgrid > i[data-tone="engine"]', "background"), "var(--o-role-engine)");
  assert.equal(styleDeclaration(".dotgrid > i", "background"), "var(--o-ink-4)");
  assert.equal(styleDeclaration('.dotgrid > i[data-tone="draft"]', "background"), "none");
});
