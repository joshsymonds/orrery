import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { type TestContext, test } from "node:test";
import { fileURLToPath } from "node:url";

import { createClient } from "@connectrpc/connect";
import { render } from "preact";
import { act } from "preact/test-utils";

import { createFixtureTransport } from "../../fixtures/transport";
import { Blueprints } from "../../gen/orrery/v1/blueprints_pb";
import { installTestDom, removeTestDom } from "../../testdom";
import { turn, until } from "../../testwait";
import { BlueprintLanguage } from "./language";
import type { Moment } from "./model";
import { pinsAt } from "./pinstate";
import { regionsAt } from "./regionstate";

// Each test's name carries the token MagnumSheetLanguage. The language is the fixtures' Blueprints.Language, read through the fixture
// transport, and the file the fixture answers it from is read as text for the entries the language must draw.

// The repository root is four directories above this file, as it is when bundled to web/build/magnum/blueprint/.
const repo = fileURLToPath(new URL("../../../../", import.meta.url));
const language: { sections: { heading: string; entries: { key: string; name: string; text: string }[] }[] } = JSON.parse(
  readFileSync(join(repo, "testdata/magnum/json/blueprints_language.json"), "utf8"),
);

// fixtureClient is a Blueprints client on a fresh fixture transport.
function fixtureClient() {
  return createClient(Blueprints, createFixtureTransport().transport);
}

// drawn renders the language through blueprints, waits until it has been read and drawn or refused, and runs check on its container.
// The wait is on the language's own state, and the DOM is removed when check returns or throws.
async function drawn(
  t: TestContext,
  blueprints: ReturnType<typeof fixtureClient>,
  check: (container: HTMLElement) => void,
): Promise<void> {
  const window = installTestDom();
  const container = document.createElement("div");
  document.body.append(container);
  try {
    await act(() => {
      render(<BlueprintLanguage blueprints={blueprints} />, container);
    });
    await until(
      t.signal,
      () => container.querySelector('[data-language-state]:not([data-language-state="loading"])') !== null,
      "the language is read",
      { step: () => act(turn) },
    );
    assert.equal(
      container.querySelector("[data-language-state]")?.getAttribute("data-language-state"),
      "shown",
      "the language is not drawn",
    );
    check(container);
  } finally {
    await act(() => {
      render(null, container);
    });
    container.remove();
    await removeTestDom(window);
  }
}

// regionLooks gives each entry whose swatch the region code draws, by its section and key, with the state the swatch is drawn in.
const regionLooks: [section: string, key: string, state: string][] = [
  ["Inks", "was", "atStart"],
  ["Inks", "goes", "goes"],
  ["Inks", "todo", "goal"],
  ["Inks", "skel", "skeleton"],
  ["Inks", "plan", "toCome"],
  ["Inks", "wash", "building"],
  ["Inks", "set", "landed"],
  ["Inks", "two", "twoParts"],
  ["Inks", "wont", "wontBuild"],
  ["Inks", "var", "varies"],
  ["The epic graph", "end", "stays"],
  ["The epic graph", "endg", "goal"],
  ["The epic graph", "ndone", "landed"],
  ["The epic graph", "nbuild", "building"],
  ["The epic graph", "nwait", "skeleton"],
  ["The epic graph", "nblock", "toCome"],
  ["A track", "station", "landed"],
  ["A track", "lsolid", "landed"],
  ["A track", "lwash", "building"],
  ["A track", "ldash", "toCome"],
  ["On a sheet", "was", "atStart"],
];

// partLooks are the states whose region is drawn in a part's colour, which a swatch must take from a token ink.
const partLooks = new Set(["skeleton", "toCome", "building", "landed", "twoParts"]);

test("MagnumSheetLanguage: every entry of blueprints_language.json is drawn under its section, with its name, its text and a swatch", async (t) => {
  await drawn(t, fixtureClient(), (container) => {
    assert.deepEqual(
      [...container.querySelectorAll("[data-section]")].map((section) => section.getAttribute("data-section")),
      language.sections.map((section) => section.heading),
      "the sections are not drawn in the order the language reads them",
    );
    for (const section of language.sections) {
      const drawnSection = container.querySelector(`[data-section="${section.heading}"]`);
      assert.ok(drawnSection !== null, `${section.heading} is not drawn`);
      const entries = [...drawnSection.querySelectorAll(".blang-entry")];
      assert.deepEqual(
        entries.map((entry) => entry.getAttribute("data-key")),
        section.entries.map((entry) => entry.key),
        `${section.heading} does not draw its entries in the order the language reads them`,
      );
      section.entries.forEach((entry, i) => {
        const shown = entries[i];
        assert.equal(shown.querySelector(".blang-name")?.textContent, entry.name, `${entry.key} is not drawn with its name`);
        assert.equal(shown.querySelector(".blang-text")?.textContent, entry.text, `${entry.key} is not drawn with its text`);
        assert.ok(shown.querySelector(".blang-swatch") !== null, `${entry.key} is drawn with no swatch`);
      });
    }
  });
});

test("MagnumSheetLanguage: each ink, and each graph or track mark that wears a region's look, has a swatch the region code draws in that look", async (t) => {
  await drawn(t, fixtureClient(), (container) => {
    for (const [section, key, state] of regionLooks) {
      const region = container.querySelector(`[data-section="${section}"] .blang-entry[data-key="${key}"] .blang-swatch .bp-region`);
      assert.ok(region !== null, `${section}: ${key} has no region in its swatch`);
      assert.equal(region.getAttribute("data-state"), state, `${section}: ${key}'s swatch is not drawn in its look`);
      if (partLooks.has(state)) {
        assert.match(
          region.getAttribute("style") ?? "",
          /--t: var\(--o-blueprint-pigment-\d\)/,
          `${section}: ${key}'s swatch is not drawn in a token ink`,
        );
      }
    }
  });
});

test("MagnumSheetLanguage: the pin and the gold pin are drawn by the pin code, in the look of the standing the worked example gives them", async (t) => {
  await drawn(t, fixtureClient(), (container) => {
    const plain = container.querySelector('[data-section="Marks"] .blang-entry[data-key="pin"] .blang-swatch .pin');
    assert.ok(plain?.classList.contains("pin-none"), "the pin is not drawn by the pin code, unruled");
    const gold = container.querySelector('[data-section="Marks"] .blang-entry[data-key="pinh"] .blang-swatch .pin');
    assert.ok(gold?.classList.contains("pin-holds"), "the gold pin is not drawn by the pin code, as a judge says it holds");
  });
});

test("MagnumSheetLanguage: an epic's number is drawn as the tab on its colour, and each mark that neither the region code nor the pin code draws is a chip of its own", async (t) => {
  await drawn(t, fixtureClient(), (container) => {
    const tab = container.querySelector('[data-section="Marks"] .blang-entry[data-key="num"] .blang-swatch .bp-tab');
    assert.ok(tab !== null, "the epic's number is not drawn as a tab");
    assert.ok(tab.getAttribute("style")?.includes("--o-blueprint-pigment-"), "the epic's number is not in a token ink");
    for (const key of ["arrow", "here", "bub", "ldrawn", "group"]) {
      assert.ok(
        container.querySelector(`.blang-entry[data-key="${key}"] .blang-swatch .blang-chip-${key}`) !== null,
        `${key} is not drawn as a chip of its own`,
      );
    }
  });
});

test("MagnumSheetLanguage: the worked example is a Sheet drawn from the example record, with its regions at the goal and its pins", async (t) => {
  const blueprints = fixtureClient();
  const { example } = await blueprints.language({});
  assert.ok(example !== undefined, "the language holds no worked example");
  const sheet = example.sheets[0];
  assert.ok(sheet !== undefined, "the worked example holds no sheet");
  const goal: Moment = {
    revision: sheet.revisions.at(-1)?.number ?? 0,
    column: { kind: "goal" },
    reached: Math.max(...example.captures.map((capture) => capture.ordinal)),
  };
  const expectedKeys = regionsAt(example, sheet.id, goal).map((region) => region.key);
  await drawn(t, blueprints, (container) => {
    const worked = container.querySelector(".blang-example");
    assert.ok(worked !== null, "the worked example is not drawn");
    assert.ok(worked.querySelector(`.sheet .sheet-head[data-sheet="${sheet.id}"]`) !== null, "the worked example has no sheet head");
    const keys = [...worked.querySelectorAll(`.bp-sheet[data-sheet="${sheet.id}"] .bp-region[data-key]`)].map(
      (region) => region.getAttribute("data-key") ?? "",
    );
    assert.deepEqual(keys, expectedKeys, "the worked example does not draw the regions the record has at the goal");
    assert.equal(
      worked.querySelectorAll(".pin[data-pin]").length,
      pinsAt(example, sheet.id, goal).length,
      "the worked example does not draw the pins the record has at the goal",
    );
  });
});
