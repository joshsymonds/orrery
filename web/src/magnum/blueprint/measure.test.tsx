import assert from "node:assert/strict";
import { test } from "node:test";

import { render } from "preact";

import { blueprintRecordOf } from "../../fixtures/magnum";
import type { BlueprintPart, BlueprintRecord, Sheet, SheetMeasure } from "../../gen/orrery/v1/blueprint_pb";
import { mockTimers } from "../../testclock";
import { assertNone, installTestDom, removeTestDom } from "../../testdom";
import type { Moment } from "./model";
import { Regions, type RegionsProps } from "./regions";

// The moments the tests draw cf-flight's sheets at, of their only revision. The start is before any part. At ordinal 3 the first
// two parts have landed, with the work reached as far as their landings. At ordinal 4 the third part's batch has passed and its
// work is not yet reached, so that part is still to come. The goal is every part landed.
const start: Moment = { revision: 1, column: { kind: "start" }, reached: 0 };
const mid: Moment = { revision: 1, column: { kind: "capture", ordinal: 3 }, reached: 3 };
const toCome: Moment = { revision: 1, column: { kind: "capture", ordinal: 4 }, reached: 3 };
const goal: Moment = { revision: 1, column: { kind: "goal" }, reached: 6 };

// sheetOf is the sheet of a record with id, which the record must hold.
function sheetOf(record: BlueprintRecord, id: string): Sheet {
  const sheet = record.sheets.find((s) => s.id === id);
  if (sheet === undefined) {
    throw new Error(`${record.design} has no sheet ${id} in the fixtures`);
  }
  return sheet;
}

// measureOf is the measure of a sheet, which the sheet must hold.
function measureOf(sheet: Sheet): SheetMeasure {
  if (sheet.measure === undefined) {
    throw new Error(`${sheet.id} has no measure in the fixtures`);
  }
  return sheet.measure;
}

// partOf is the part of epic in the record, which the record must hold.
function partOf(record: BlueprintRecord, epic: string): BlueprintPart {
  const part = record.parts.find((p) => p.epic === epic);
  if (part === undefined) {
    throw new Error(`${record.design} has no part for epic ${epic}`);
  }
  return part;
}

// propsOf is one sheet of cf-flight drawn at a moment, with no pins and no title block, so a test looks at the measure alone.
function propsOf(sheetId: string, moment: Moment): RegionsProps {
  const record = blueprintRecordOf("cf-flight");
  return { record, sheet: sheetOf(record, sheetId), moment, roomWidth: 864, pins: [], title: [] };
}

// drawnInto draws props into a fresh DOM, runs check with the container it draws into, then removes the DOM. The DOM is drawn
// synchronously; a test that draws calls mockTimers first, so a timer the drawing starts runs on the mocked clock.
async function drawnInto(props: RegionsProps, check: (container: HTMLElement) => void): Promise<void> {
  const window = installTestDom();
  const container = document.createElement("div");
  document.body.append(container);
  try {
    render(<Regions {...props} />, container);
    check(container);
  } finally {
    render(null, container);
    container.remove();
    await removeTestDom(window);
  }
}

// svgIn is the measure drawn in container, which must be drawn.
function svgIn(container: HTMLElement): Element {
  const el = container.querySelector(".bp-measure");
  assert.ok(el !== null, "the measure is not drawn");
  return el;
}

// numberOf is the number an attribute of el holds, which el must set.
function numberOf(el: Element, name: string): number {
  const value = el.getAttribute(name);
  assert.ok(value !== null, `the element has no ${name}`);
  return Number(value);
}

// stepIn is the step of epic drawn in container, which must be drawn.
function stepIn(container: HTMLElement, epic: string): Element {
  const el = container.querySelector(`[data-step="${epic}"]`);
  assert.ok(el !== null, `the step of ${epic} is not drawn`);
  return el;
}

// stepsIn gives the epics of the steps drawn in container, in the order they are drawn.
function stepsIn(container: HTMLElement): string[] {
  return [...container.querySelectorAll("[data-step]")].map((el) => el.getAttribute("data-step") ?? "");
}

// lookOf is the look a step is drawn in.
function lookOf(container: HTMLElement, epic: string): string | null {
  return stepIn(container, epic).getAttribute("data-look");
}

// bandRectIn is the rectangle of the goal's band, which must be drawn.
function bandRectIn(container: HTMLElement): Element {
  const el = container.querySelector(".bp-measure-band rect");
  assert.ok(el !== null, "the goal's band is not drawn");
  return el;
}

// whiskerLengthOf is the length in the sheet's units of the whisker of a step: the span from its top to its foot.
function whiskerLengthOf(step: Element): number {
  const d = step.querySelector(".bp-measure-whisker")?.getAttribute("d") ?? "";
  const match = /^M[-\d.]+ ([-\d.]+)V([-\d.]+)/.exec(d);
  assert.ok(match !== null, `the whisker's path ${d} has no vertical line`);
  return Number(match[2]) - Number(match[1]);
}

// nowTextIn is the words of the value at the moment, which must be drawn.
function nowTextIn(container: HTMLElement): string {
  const text = container.querySelector(".bp-measure-now text")?.textContent;
  assert.ok(text !== undefined, "the value at the moment is not drawn");
  return text;
}

test("MagnumSheetKinds: at the start the measure draws its histogram over a stone line at the base, with no band and no step", async (t) => {
  mockTimers(t, ["setTimeout"]);
  const sheet = sheetOf(blueprintRecordOf("cf-flight"), "ms");
  const measured = measureOf(sheet);
  await drawnInto(propsOf("ms", start), (container) => {
    const bins = [...container.querySelectorAll(".bp-measure-bin")];
    assert.equal(bins.length, measured.histogram.length, "the histogram does not draw each of its bins");
    measured.histogram.forEach((bin, i) => {
      assert.equal(numberOf(bins[i], "data-value"), bin.value, `bin ${i} is not at its value`);
      assert.equal(numberOf(bins[i], "data-count"), bin.count, `bin ${i} does not hold its count`);
    });
    assert.ok(container.querySelector(".bp-measure-base") !== null, "the start has no stone line at the base");
    assert.equal(
      container.querySelector(".bp-measure-today text")?.textContent,
      `today: ${measured.base.toFixed(measured.decimals)} ${measured.unit} · ${measured.baseSay}`,
      "the base line does not say what the base is",
    );
    assertNone(container.querySelector(".bp-measure-band"), "the start draws the goal's band");
    assert.deepEqual(stepsIn(container), [], "the start draws a step");
  });
});

test("MagnumSheetKinds: the goal's band is a chalk dashed band at the bottom of the axis, where less is better", async (t) => {
  mockTimers(t, ["setTimeout"]);
  for (const [sheetId, moment] of [
    ["ms", goal],
    ["drift", goal],
  ] as const) {
    const measured = measureOf(sheetOf(blueprintRecordOf("cf-flight"), sheetId));
    assert.ok(measured.lessIsBetter, `${sheetId} does not say less is better`);
    await drawnInto(propsOf(sheetId, moment), (container) => {
      const band = bandRectIn(container);
      const bottom = numberOf(svgIn(container), "data-bottom");
      assert.equal(numberOf(band, "y") + numberOf(band, "height"), bottom, `${sheetId}'s band does not stand on the bottom of the axis`);
      assert.ok(numberOf(band, "height") > 0, `${sheetId}'s band has no height`);
      assert.equal(
        container.querySelector(".bp-measure-band")?.getAttribute("data-low"),
        String(measured.bandLow),
        `${sheetId}'s band does not start at its low end`,
      );
    });
  }
});

test("MagnumSheetKinds: each part is a step in its colour over its number and title, with a whisker for its spread", async (t) => {
  mockTimers(t, ["setTimeout"]);
  const record = blueprintRecordOf("cf-flight");
  const measured = measureOf(sheetOf(record, "ms"));
  await drawnInto(propsOf("ms", goal), (container) => {
    assert.deepEqual(
      stepsIn(container),
      measured.steps.map((step) => step.epic),
      "each part is not drawn as a step",
    );
    const svg = svgIn(container);
    const scale = (numberOf(svg, "data-bottom") - numberOf(svg, "data-top")) / (measured.high - measured.low);
    for (const step of measured.steps) {
      const part = partOf(record, step.epic);
      const el = stepIn(container, step.epic);
      assert.equal(el.querySelector(".bp-measure-tab")?.textContent, String(part.number), `${step.epic} is not numbered ${part.number}`);
      assert.ok(
        el.getAttribute("style")?.includes(`var(--o-blueprint-pigment-${part.number})`),
        `${step.epic} is not drawn in part ${part.number}'s colour`,
      );
      const words = [...el.querySelectorAll("tspan")].map((line) => line.textContent ?? "");
      assert.equal(words.join(" "), part.title, `${step.epic} is not titled with its part's title`);
      assert.equal(el.querySelectorAll(".bp-measure-whisker").length, 1, `${step.epic} has no whisker`);
      assert.ok(
        Math.abs(whiskerLengthOf(el) - 2 * step.spread * scale) < 1e-6,
        `${step.epic}'s whisker does not span twice its spread of ${step.spread}`,
      );
    }
  });
});

test("MagnumSheetKinds: a step smaller than its spread is dashed grey, within noise, and credited to no one", async (t) => {
  mockTimers(t, ["setTimeout"]);
  const cases: [string, string[]][] = [
    ["ms", ["cf-flight-dust"]],
    ["drift", ["cf-flight-clipmap", "cf-flight-stars", "cf-flight-bakes"]],
  ];
  for (const [sheetId, epics] of cases) {
    await drawnInto(propsOf(sheetId, goal), (container) => {
      const noise = [...container.querySelectorAll(".bp-measure-within-noise")].map((el) => el.getAttribute("data-step"));
      assert.deepEqual(noise, epics, `${sheetId}'s steps within noise are not the ones smaller than their spread`);
      for (const epic of epics) {
        const el = stepIn(container, epic);
        assert.equal(el.querySelector(".bp-measure-value")?.textContent, "within noise", `${epic} does not say within noise`);
        assert.equal(el.querySelector(".bp-measure-note")?.textContent, "credited to no one", `${epic} is not credited to no one`);
      }
    });
  }
});

test("MagnumSheetKinds: a step away from the band is verdigris and hatched, and says a step back", async (t) => {
  mockTimers(t, ["setTimeout"]);
  const cases: [string, string][] = [
    ["ms", "cf-flight-stars"],
    ["drift", "cf-flight-dust"],
  ];
  for (const [sheetId, epic] of cases) {
    await drawnInto(propsOf(sheetId, goal), (container) => {
      const el = stepIn(container, epic);
      assert.equal(lookOf(container, epic), "step-back", `${epic} on ${sheetId} is not drawn as a step back`);
      assert.ok(el.querySelector(".bp-measure-tarn") !== null, `${epic} is not hatched`);
      assert.equal(el.querySelector(".bp-measure-note")?.textContent, "a step back", `${epic} does not say a step back`);
    });
  }
});

test("MagnumSheetKinds: a part still to come is an outline in its colour reaching to the band, and says still to come", async (t) => {
  mockTimers(t, ["setTimeout"]);
  await drawnInto(propsOf("ms", toCome), (container) => {
    const el = stepIn(container, "cf-flight-dust");
    assert.equal(lookOf(container, "cf-flight-dust"), "still-to-come", "the part still to come is not drawn as still to come");
    assert.equal(el.querySelector(".bp-measure-value")?.textContent, "still to come", "the part does not say still to come");
    assert.ok(el.querySelector(".bp-measure-tab-plan") !== null, "the part's number is not outlined");
    assert.equal(el.querySelectorAll(".bp-measure-whisker").length, 0, "a part still to come has a whisker");
    const bar = el.querySelector(".bp-measure-bar");
    assert.ok(bar !== null, "the outline is not drawn");
    assert.equal(
      numberOf(bar, "y") + numberOf(bar, "height"),
      numberOf(bandRectIn(container), "y"),
      "the outline does not reach the band",
    );
  });
});

test("MagnumSheetKinds: at this moment gives the value at the chosen column in the record's decimals, and a step within noise does not move it", async (t) => {
  mockTimers(t, ["setTimeout"]);
  const cases: [string, Moment, string][] = [
    ["ms", start, "at this moment: 24.8 ms"],
    ["ms", mid, "at this moment: 21.6 ms"],
    ["ms", toCome, "at this moment: 21.6 ms"],
    ["ms", goal, "at this moment: 16.4 ms"],
    ["drift", goal, "at this moment: 0.31 %"],
  ];
  for (const [sheetId, moment, words] of cases) {
    await drawnInto(propsOf(sheetId, moment), (container) => {
      assert.equal(nowTextIn(container), words, `${sheetId} at ${JSON.stringify(moment.column)} does not give its value`);
    });
  }
});

test("MagnumSheetKinds: the axis runs from low to high in steps of its tick, labelled in the record's decimals with its unit", async (t) => {
  mockTimers(t, ["setTimeout"]);
  const cases: [string, string[], string][] = [
    ["ms", ["12.0", "16.0", "20.0", "24.0", "28.0"], "ms"],
    ["drift", ["0.00", "0.25", "0.50", "0.75", "1.00"], "%"],
  ];
  for (const [sheetId, labels, unit] of cases) {
    await drawnInto(propsOf(sheetId, goal), (container) => {
      const ticks = [...container.querySelectorAll(".bp-measure-tick text")].map((el) => el.textContent ?? "");
      assert.deepEqual(ticks, labels, `${sheetId}'s ticks are not from low to high by its tick`);
      assert.equal(container.querySelector(".bp-measure-unit")?.textContent, unit, `${sheetId}'s axis has no unit`);
    });
  }
});

test("MagnumSheetKinds: a step is drawn once the moment shows its part, so a part whose batch has not passed is not drawn at a moment before it", async (t) => {
  mockTimers(t, ["setTimeout"]);
  await drawnInto(propsOf("ms", mid), (container) => {
    assert.deepEqual(stepsIn(container), ["cf-flight-clipmap", "cf-flight-stars"], "the moment draws steps for parts it does not show");
    assert.equal(lookOf(container, "cf-flight-clipmap"), "landed", "a landed part is not drawn as landed");
    assert.equal(lookOf(container, "cf-flight-stars"), "step-back", "a step up is not drawn as a step back");
  });
});
