import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { test } from "node:test";
import { fileURLToPath } from "node:url";

import { createClient } from "@connectrpc/connect";
import type { JSX } from "preact";
import { render } from "preact";

import { blueprintRecordOf } from "../../fixtures/magnum";
import { createFixtureTransport } from "../../fixtures/transport";
import type { BlueprintRecord, Sheet as SheetRecord } from "../../gen/orrery/v1/blueprint_pb";
import { Blueprints } from "../../gen/orrery/v1/blueprints_pb";
import { installTestDom, removeTestDom } from "../../testdom";
import { boxes } from "./boxes";
import { inkOf, type Moment, type SheetView } from "./model";
import { pinsAt } from "./pinstate";
import { Regions } from "./regions";
import { regionsAt } from "./regionstate";
import { Sheet, SheetCloseUp, SheetSmall } from "./sheet";
import { DesignSheets } from "./sheets";

// The blueprint's stylesheet, read as text: the looks of the states are its rules. The repository root is four directories above
// this file, as it is when bundled to web/build/magnum/blueprint/.
const repo = fileURLToPath(new URL("../../../../", import.meta.url));
const stylesheet = readFileSync(join(repo, "web/src/magnum/blueprint/blueprint.css"), "utf8");

// ruleOf gives the declarations of the stylesheet's rule for one selector, as written.
function ruleOf(selector: string): string {
  const escaped = selector.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
  const rule = stylesheet.match(new RegExp(`${escaped}\\s*\\{([^}]*)\\}`));
  assert.ok(rule, `the stylesheet has no rule for ${selector}`);
  return rule[1];
}

// The design records the sizes are drawn from: round 9, whose head has a revision the viewer may not have seen and four pins, and
// whose store is drawn from text, and cf-moons, whose seventh part is the first to come round again.
const round9 = blueprintRecordOf("accounts-round9");
const moons = blueprintRecordOf("cf-moons");
const blueprints = createClient(Blueprints, createFixtureTransport().transport);

// The moments the sizes are drawn at: the head at its first batch, the head at the goal, and the store at the goal.
const headMid: Moment = { revision: 2, column: { kind: "capture", ordinal: 7 }, reached: 7 };
const headDone: Moment = { revision: 2, column: { kind: "goal" }, reached: 10 };
const storeDone: Moment = { revision: 1, column: { kind: "goal" }, reached: 10 };

// sheetOf gives a sheet of a record by its id, failing the test when the record holds no such sheet.
function sheetOf(record: BlueprintRecord, id: string): SheetRecord {
  const found = record.sheets.find((s) => s.id === id);
  assert.ok(found, `the record holds no sheet ${id}`);
  return found;
}

// viewOf is the view of a sheet drawn in a room of roomWidth, with no pin picked and no part opened.
function viewOf(roomWidth: number, proposal = false): SheetView {
  return { proposal, pickedPin: null, openedPart: null, roomWidth };
}

// inDom draws an element in a fresh DOM and runs check on its container. The DOM is removed when check returns or throws.
async function inDom(element: JSX.Element, check: (container: HTMLElement) => void): Promise<void> {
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

// keysOf gives the keys of the regions drawn in a container, in the order they are drawn.
function keysOf(container: HTMLElement, within = ""): string[] {
  return [...container.querySelectorAll<HTMLElement>(`${within} [data-key]`)].map((el) => el.getAttribute("data-key") ?? "");
}

test("MagnumSheetSizes: the sheet whole draws its head, its regions as the region code draws them, its pins and its title block", async () => {
  const head = sheetOf(round9, "head");
  const expectedKeys = regionsAt(round9, head.id, headDone).map((region) => region.key);
  let regionKeys: string[] = [];
  await inDom(<Regions record={round9} sheet={head} moment={headDone} roomWidth={640} pins={[]} title={[]} />, (c) => {
    regionKeys = keysOf(c);
  });
  assert.deepEqual(regionKeys, expectedKeys, "the region code draws other regions than the regions the moment has");

  await inDom(<Sheet record={round9} sheet={head} moment={headDone} view={viewOf(640)} blueprints={blueprints} />, (c) => {
    assert.ok(c.querySelector(`.sheet-head[data-sheet="${head.id}"]`) !== null, "the sheet whole has no head");
    assert.deepEqual(keysOf(c, '[data-kind="web"]'), expectedKeys, "the sheet whole draws other regions than Regions does");
    assert.equal(c.querySelectorAll(".pin[data-pin]").length, pinsAt(round9, head.id, headDone).length, "the pins are not all drawn");
    assert.ok(c.querySelector(".titleblock") !== null, "the sheet whole has no title block");
  });
});

test("MagnumSheetSizes: the sheet whole starts at its moment's revision, and its head says which of the sheet's revisions it shows", async () => {
  const head = sheetOf(round9, "head");
  const first = regionsAt(round9, head.id, { revision: 1, column: { kind: "goal" }, reached: 10 }).map((region) => region.key);
  await inDom(
    <Sheet
      record={round9}
      sheet={head}
      moment={{ revision: 1, column: { kind: "goal" }, reached: 10 }}
      view={viewOf(640, true)}
      blueprints={blueprints}
    />,
    (c) => {
      assert.equal(c.querySelector(".sheet-revisions > span")?.textContent, "1 of 2", "the head does not say it shows revision 1");
      assert.deepEqual(keysOf(c), first, "the sheet whole does not draw revision 1's regions");
    },
  );
});

test("MagnumSheetSizes: the sheet small draws the regions the whole sheet draws, in its room, with no head and no title block", async () => {
  const head = sheetOf(round9, "head");
  const expectedKeys = regionsAt(round9, head.id, headDone).map((region) => region.key);
  await inDom(<SheetSmall record={round9} sheet={head} moment={headDone} roomWidth={300} view={viewOf(300)} />, (c) => {
    assert.deepEqual(keysOf(c), expectedKeys, "the small sheet draws other regions than the whole sheet does");
    const room = c.querySelector<HTMLElement>(".bp-room");
    assert.ok(room !== null, "the small sheet has no room");
    assert.ok(parseFloat(room.style.width) <= 300, `the small sheet is ${room.style.width} wide, not a track's width`);
    assert.ok(c.querySelector(".sheet-head") === null, "the small sheet draws a head");
    assert.ok(c.querySelector(".titleblock") === null, "the small sheet draws a title block");
  });
});

test("MagnumSheetSizes: a close-up draws the regions the named epic changed at half size or more, with the rest faint around them", async () => {
  const head = sheetOf(round9, "head");
  const epic = "accounts-round9-web-head";
  const drawn = regionsAt(round9, head.id, headDone).map((region) => region.key);
  const changed = drawn.filter((key) => head.regions.some((r) => r.key === key && r.epics.includes(epic)));
  const rest = drawn.filter((key) => !changed.includes(key));
  assert.ok(changed.length > 0 && rest.length > 0, "the close-up has no changed regions or no rest to draw faint");
  await inDom(
    <SheetCloseUp record={round9} sheet={head} moment={headDone} roomWidth={100} epics={[epic]} />,
    (c) => {
      assert.deepEqual(keysOf(c, ".bp-changed"), changed, "the changed layer does not draw the regions the epic changed");
      assert.deepEqual(keysOf(c, ".bp-faint"), rest, "the faint layer does not draw the rest of the sheet");
      const close = c.querySelector<HTMLElement>(".sheet-close-up");
      assert.ok(close !== null, "the close-up has no room");
      assert.ok(parseFloat(close.style.width) >= head.width * 0.5, `the close-up is ${close.style.width} wide, under half size`);
    },
  );
});

test("MagnumSheetSizes: the goal is a bright dashed line with no fill, what is built is a fill, and what stays a thin dim line", async () => {
  const head = sheetOf(round9, "head");
  await inDom(<Sheet record={round9} sheet={head} moment={headMid} view={viewOf(640)} blueprints={blueprints} />, (c) => {
    assert.ok(c.querySelector('[data-state="goal"].bp-goal') !== null, "the goal is not drawn with the goal's look");
    assert.ok(c.querySelector('[data-state="stays"].bp-stays') !== null, "what stays is not drawn with its look");
  });
  await inDom(<Sheet record={round9} sheet={head} moment={headDone} view={viewOf(640)} blueprints={blueprints} />, (c) => {
    assert.ok(c.querySelector('[data-state="landed"].bp-landed') !== null, "what is built is not drawn with its fill");
  });
  const goal = ruleOf(".bp-region.bp-goal");
  assert.match(goal, /border: 1\.5px dashed/, "the goal is not a dashed line");
  assert.match(goal, /background: none/, "the goal is filled");
  const landed = ruleOf(".bp-region.bp-landed");
  assert.match(landed, /background: var\(--t\)/, "what is built is not a fill in its part's colour");
  const stays = ruleOf(".bp-region.bp-stays");
  assert.match(stays, /border-width: 1px/, "what stays is not a thin line");
  assert.match(stays, /color: #756e61/, "what stays is not dim");
});

test("MagnumSheetSizes: from the seventh part the pigments come round again, stippled", async () => {
  const part7 = moons.parts.find((part) => part.number === 7);
  const part1 = moons.parts.find((part) => part.number === 1);
  assert.ok(part7 && part1, "the moons record holds no seventh or first part");
  assert.equal(inkOf(part7).pigment, inkOf(part1).pigment, "the seventh part does not take the first part's pigment");
  assert.ok(inkOf(part7).stippled && !inkOf(part1).stippled, "the seventh part is not stippled, or the first is");

  const head = sheetOf(round9, "head");
  const host = regionsAt(round9, head.id, headDone).find((region) => region.key === "machine.host");
  assert.ok(host, "the head holds no machine.host region");
  const landed = { ...host, state: { kind: "landed" as const, part: part7 }, parts: [part7.number] };
  await inDom(boxes(head, [landed]), (c) => {
    const region = c.querySelector<HTMLElement>('[data-key="machine.host"]');
    assert.ok(region !== null, "the region is not drawn");
    assert.ok(region.classList.contains("bp-stippled") && region.classList.contains("bp-landed"), "the seventh part is not drawn stippled");
    assert.ok(
      region.getAttribute("style")?.includes(`--t: var(--o-blueprint-pigment-${inkOf(part7).pigment + 1})`),
      "the seventh part is not in its pigment",
    );
  });
});

test("MagnumSheetSizes: a pin on a region drawn from text is listed under the drawing, numbered in reading order", async () => {
  const store = sheetOf(round9, "store");
  const pins = pinsAt(round9, store.id, storeDone);
  assert.equal(pins.length, 2, "the store does not have two pins at the goal");
  await inDom(<Sheet record={round9} sheet={store} moment={storeDone} view={viewOf(640)} blueprints={blueprints} />, (c) => {
    assert.equal(c.querySelectorAll(".pins .pin").length, 0, "a pin on text is placed on the drawing");
    const listed = [...c.querySelectorAll(".pins-unplaced .pin[data-pin]")].map((el) => el.getAttribute("data-pin"));
    assert.deepEqual(listed, ["1", "2"], "the pins on text are not listed in reading order under the drawing");
  });
});

test("MagnumSheetSizes: a design's sheets draw a tab for each, and say new on the sheet that gained a revision since he last looked", async () => {
  await inDom(
    <DesignSheets
      record={round9}
      looked={{ head: { revision: 1, pins: 4 }, store: { revision: 1, pins: 2 } }}
      roomWidth={640}
      blueprints={blueprints}
    />,
    (c) => {
      assert.ok(c.querySelector('[data-design-sheets][data-design="accounts-round9"]') !== null, "the design's sheets are not drawn");
      assert.deepEqual(
        [...c.querySelectorAll("[data-tab]")].map((tab) => tab.getAttribute("data-tab")),
        round9.sheets.map((sheet) => sheet.id),
        "the sheets do not have a tab each",
      );
      assert.equal(c.querySelector('[data-tab="head"]')?.getAttribute("data-new"), "true", "the head gained a revision and is not new");
      assert.equal(c.querySelector('[data-tab="store"]')?.getAttribute("data-new"), "false", "the store is new, and it gained nothing");
      assert.equal(c.querySelectorAll(".sheets-new").length, 1, "more than the head says new");
    },
  );
});

test("MagnumSheetSizes: a design's sheets say new on a sheet that gained a pin since he last looked, and say nothing of one he has not looked at", async () => {
  await inDom(
    <DesignSheets record={round9} looked={{ head: { revision: 2, pins: 3 } }} roomWidth={640} blueprints={blueprints} />,
    (c) => {
      assert.equal(c.querySelector('[data-tab="head"]')?.getAttribute("data-new"), "true", "the head gained a pin and is not new");
      assert.equal(c.querySelector('[data-tab="phone"]')?.getAttribute("data-new"), "false", "a sheet not yet looked at is new");
    },
  );
});
