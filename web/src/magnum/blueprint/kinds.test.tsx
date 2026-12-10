import assert from "node:assert/strict";
import { test } from "node:test";

import { render } from "preact";

import type { BlueprintRecord, Region, Sheet } from "../../gen/orrery/v1/blueprint_pb";
import { RegionDisposition } from "../../gen/orrery/v1/blueprint_pb";
import { blueprintRecordOf } from "../../fixtures/magnum";
import { mockTimers } from "../../testclock";
import { assertNone, installTestDom, removeTestDom } from "../../testdom";
import type { SheetKind } from "./kinds";
import type { DrawnPin, Moment } from "./model";
import { Regions, type RegionsProps } from "./regions";
import { regionsAt } from "./regionstate";

// The moments the tests draw at, as regions.test.tsx draws them. at is a capture's moment with the work reached as far as
// reached; goal is the goal with the work reached as far as reached.
const at = (ordinal: number, reached: number, revision = 2): Moment => ({
  revision,
  column: { kind: "capture", ordinal },
  reached,
});
const goal = (reached: number, revision = 2): Moment => ({ revision, column: { kind: "goal" }, reached });
const done = goal(10);
const phoneDone = goal(10, 1);

// SheetCase names a sheet of a design's fixture record and the moment it is drawn at.
interface SheetCase {
  design: string;
  sheet: string;
  moment: Moment;
}

// TextCase is a sheet of one of the six text kinds. comes and goes say whether the sheet has a region that comes and one that
// goes, as its dispositions in the fixtures at the base give.
interface TextCase extends SheetCase {
  comes: boolean;
  goes: boolean;
}

const webPage: SheetCase = { design: "accounts-round9", sheet: "head", moment: done };
const phoneScreen: SheetCase = { design: "accounts-round9", sheet: "phone", moment: phoneDone };
const terminalScreen: TextCase = { design: "hosts-push", sheet: "tree", moment: at(2, 2, 1), comes: true, goes: false };
const commandOutput: TextCase = { design: "hosts-push", sheet: "pools", moment: at(2, 2, 1), comes: true, goes: true };
const requestAnswer: TextCase = { design: "sc-link", sheet: "answer", moment: at(2, 2, 1), comes: true, goes: true };
// The unit has no region that comes, so config's + is drawn from cf-flight's quality sheet, a config sheet that has one.
const configUnit: TextCase = { design: "hosts-push", sheet: "unit", moment: at(2, 2, 1), comes: false, goes: true };
const configFlight: TextCase = { design: "cf-flight", sheet: "quality", moment: at(3, 3, 1), comes: true, goes: false };
const schemaStore: TextCase = { design: "accounts-round9", sheet: "store", moment: at(2, 2, 1), comes: true, goes: false };
const codeShape: TextCase = { design: "hosts-push", sheet: "node", moment: at(2, 2, 1), comes: true, goes: true };

// textKinds names each of the six text kinds with the sheets it is drawn from.
const textKinds: Array<{ kind: SheetKind; label: string; cases: TextCase[] }> = [
  { kind: "tui", label: "a terminal screen", cases: [terminalScreen] },
  { kind: "cli", label: "command output", cases: [commandOutput] },
  { kind: "api", label: "a request and answer", cases: [requestAnswer] },
  { kind: "config", label: "config", cases: [configUnit, configFlight] },
  { kind: "schema", label: "a schema", cases: [schemaStore] },
  { kind: "code", label: "a code shape", cases: [codeShape] },
];

// sheetOf is the sheet of a record with id, which the record must hold.
function sheetOf(record: BlueprintRecord, id: string): Sheet {
  const sheet = record.sheets.find((s) => s.id === id);
  if (sheet === undefined) {
    throw new Error(`${record.design} has no sheet ${id}`);
  }
  return sheet;
}

// propsOf is what a sheet of a case is drawn from at its moment: every pin the record puts on the sheet, with no ruling yet, and
// a title line for each that says its words.
function propsOf({ design, sheet, moment }: SheetCase, roomWidth = 864): RegionsProps {
  const record = blueprintRecordOf(design);
  const found = sheetOf(record, sheet);
  const pins = record.pins
    .filter((pin) => pin.sheet === sheet)
    .map((pin): DrawnPin => ({ pin, standing: { kind: "none" } }));
  const title = pins.map(({ pin }) => ({ pins: [pin.number], text: pin.words }));
  return { record, sheet: found, moment, roomWidth, pins, title };
}

// keysWith gives the keys of the regions of a sheet with disposition, as the fixture names them.
function keysWith(sheet: Sheet, disposition: RegionDisposition): string[] {
  return sheet.regions.filter((region) => region.disposition === disposition).map((region) => region.key);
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

// regionIn is the element that draws the region with key, which must be drawn.
function regionIn(container: HTMLElement, key: string): HTMLElement {
  const el = container.querySelector<HTMLElement>(`[data-key="${key}"]`);
  assert.ok(el !== null, `the region ${key} is not drawn`);
  return el;
}

// signOf is the mark a drawn line wears beside its text.
function signOf(el: HTMLElement): string | undefined {
  return el.querySelector(".bp-sign")?.textContent ?? undefined;
}

// assertBoxAt checks that el draws region as a box: at the region's place, with the region's own words.
function assertBoxAt(el: HTMLElement, region: Region): void {
  const place = region.place;
  assert.ok(place !== undefined, `the region ${region.key} has no place to draw its box at`);
  assert.ok(el.classList.contains("bp-region"), `the region ${region.key} is not drawn as a box`);
  assert.equal(el.style.left, `${place.x}px`, `the box of ${region.key} is not at its place's left`);
  assert.equal(el.style.top, `${place.y}px`, `the box of ${region.key} is not at its place's top`);
  assert.equal(el.style.width, `${place.width}px`, `the box of ${region.key} is not as wide as its place`);
  assert.equal(el.style.height, `${place.height}px`, `the box of ${region.key} is not as high as its place`);
  assert.equal(el.querySelector(".bp-in")?.textContent, region.words, `the box of ${region.key} does not show its words`);
}

test("MagnumSheetKinds: a web page draws each region as a box at its place with the page's own words, and not inside a phone's frame", async (t) => {
  mockTimers(t, ["setTimeout"]);
  const props = propsOf(webPage);
  const drawn = regionsAt(props.record, props.sheet.id, props.moment);
  assert.ok(drawn.length > 0, "the web page draws no region");
  await drawnInto(props, (container) => {
    assertNone(container.querySelector("[data-frame]"), "a web page is drawn inside a phone's frame");
    assert.equal(container.querySelectorAll(".bp-region").length, drawn.length, "a region of the page is not drawn as a box");
    for (const { key, region } of drawn) {
      assertBoxAt(regionIn(container, key), region);
    }
  });
});

test("MagnumSheetKinds: a phone screen draws each region as a box at its place with its words, inside a phone's frame", async (t) => {
  mockTimers(t, ["setTimeout"]);
  const props = propsOf(phoneScreen, 640);
  const drawn = regionsAt(props.record, props.sheet.id, props.moment);
  assert.ok(drawn.length > 0, "the phone screen draws no region");
  await drawnInto(props, (container) => {
    const frame = container.querySelector<HTMLElement>('[data-frame="phone"]');
    assert.ok(frame !== null, "the phone's screen is not drawn inside a phone's frame");
    assert.equal(frame.querySelectorAll(".bp-region").length, drawn.length, "a region of the screen is not drawn as a box");
    for (const { key, region } of drawn) {
      const el = regionIn(container, key);
      assert.ok(frame.contains(el), `the region ${key} is not drawn inside the phone's frame`);
      assertBoxAt(el, region);
    }
  });
});

for (const { kind, label, cases } of textKinds) {
  test(`MagnumSheetKinds: ${label} (${kind}) draws each region as a line of its text, + for what comes and − and struck for what goes`, async (t) => {
    mockTimers(t, ["setTimeout"]);
    for (const c of cases) {
      const props = propsOf(c);
      const { sheet } = props;
      assert.equal(sheet.kind, kind, `${c.design} ${c.sheet} is not a ${kind} sheet`);
      const comes = keysWith(sheet, RegionDisposition.COMES);
      const goes = keysWith(sheet, RegionDisposition.GOES);
      assert.equal(comes.length > 0, c.comes, `${c.design} ${c.sheet} has ${comes.length} regions that come`);
      assert.equal(goes.length > 0, c.goes, `${c.design} ${c.sheet} has ${goes.length} regions that go`);
      const drawn = regionsAt(props.record, sheet.id, props.moment);
      await drawnInto(props, (container) => {
        assert.equal(container.querySelectorAll(".bp-line").length, drawn.length, `${c.sheet} does not draw each region as a line`);
        for (const { key, region } of drawn) {
          const el = regionIn(container, key);
          assert.ok(el.classList.contains("bp-line"), `the region ${key} of ${c.sheet} is not drawn as a line`);
          assert.equal(el.querySelector(".bp-text")?.textContent, region.text, `the line of ${key} does not hold its text`);
        }
        for (const key of comes) {
          assert.equal(signOf(regionIn(container, key)), "+", `the region ${key} comes but is not signed +`);
        }
        for (const key of goes) {
          const el = regionIn(container, key);
          assert.equal(signOf(el), "−", `the region ${key} goes but is not signed −`);
          assert.ok(el.classList.contains("bp-goes"), `the region ${key} goes but is not struck`);
        }
      });
    }
  });
}

test("MagnumSheetKinds: the drawing table gives boxes to web and phone, and lines to tui, cli, api, config, schema and code, as the drawn DOM shows", async (t) => {
  mockTimers(t, ["setTimeout"]);
  const table: Array<[SheetKind, SheetCase]> = [
    ["web", webPage],
    ["phone", phoneScreen],
    ["tui", terminalScreen],
    ["cli", commandOutput],
    ["api", requestAnswer],
    ["config", configUnit],
    ["schema", schemaStore],
    ["code", codeShape],
  ];
  for (const [kind, c] of table) {
    const props = propsOf(c);
    assert.equal(props.sheet.kind, kind, `${c.design} ${c.sheet} is not a ${kind} sheet`);
    const drawn = regionsAt(props.record, props.sheet.id, props.moment).length;
    assert.ok(drawn > 0, `the ${kind} sheet draws no region`);
    await drawnInto(props, (container) => {
      const figure = container.querySelector<HTMLElement>("[data-kind]");
      assert.equal(figure?.dataset.kind, kind, `the ${c.sheet} sheet is not drawn as its kind`);
      if (kind === "web") {
        assert.equal(container.querySelectorAll(".bp-boxes > .bp-region").length, drawn, "the web page is not drawn as boxes");
        assertNone(container.querySelector("[data-frame]"), "a web page is drawn inside a phone's frame");
      } else if (kind === "phone") {
        assert.equal(
          container.querySelectorAll('[data-frame="phone"] .bp-region').length,
          drawn,
          "the phone screen is not drawn as boxes inside its frame",
        );
      } else {
        assert.equal(container.querySelectorAll(".bp-lines > .bp-line").length, drawn, `the ${kind} sheet is not drawn as lines`);
        assertNone(container.querySelector(".bp-region"), `the ${kind} sheet is drawn as boxes`);
      }
    });
  }
});
