import assert from "node:assert/strict";
import { test } from "node:test";

import { render } from "preact";

import type { BlueprintRecord, Sheet } from "../../gen/orrery/v1/blueprint_pb";
import { RegionDisposition } from "../../gen/orrery/v1/blueprint_pb";
import { blueprintRecordOf } from "../../fixtures/magnum";
import { mockTimers } from "../../testclock";
import { assertNone, installTestDom, removeTestDom } from "../../testdom";
import { type DrawnPin, type DrawnRegion, type Moment, partInk, type RegionState, scaleFor } from "./model";
import { Regions, type RegionsProps } from "./regions";
import { regionsAt } from "./regionstate";

// The moments the tests draw at. Round 9's head is drawn from revision 2, which draws every region of it but machine.load, and
// its phone from revision 1, the only revision the phone has. at is a capture's moment with the work reached as far as reached;
// goal is the goal with the work reached as far as reached.
const start: Moment = { revision: 2, column: { kind: "start" }, reached: 0 };
const at = (ordinal: number, reached: number, revision = 2): Moment => ({
  revision,
  column: { kind: "capture", ordinal },
  reached,
});
const goal = (reached: number, revision = 2): Moment => ({ revision, column: { kind: "goal" }, reached });
const mid = at(7, 7);
const toCome = at(9, 7);
const done = goal(10);
const phoneDone = goal(10, 1);

// sheetOf is the sheet of a record with id, which the record must hold.
function sheetOf(record: BlueprintRecord, id: string): Sheet {
  const sheet = record.sheets.find((s) => s.id === id);
  if (sheet === undefined) {
    throw new Error(`${record.design} has no sheet ${id}`);
  }
  return sheet;
}

// propsOf is what a sheet of a design's record is drawn from at a moment: every pin the record puts on the sheet, with no
// ruling yet, and a title line for each that says its words.
function propsOf(design: string, sheetId: string, moment: Moment, roomWidth = 864): RegionsProps {
  const record = blueprintRecordOf(design);
  const sheet = sheetOf(record, sheetId);
  const pins = record.pins
    .filter((pin) => pin.sheet === sheetId)
    .map((pin): DrawnPin => ({ pin, standing: { kind: "none" } }));
  const title = pins.map(({ pin }) => ({ pins: [pin.number], text: pin.words }));
  return { record, sheet, moment, roomWidth, pins, title };
}

// stateOf is the state a region is drawn in at the moment of props, or undefined where it is not drawn.
function stateOf(props: RegionsProps, key: string): RegionState | undefined {
  return regionsAt(props.record, props.sheet.id, props.moment).find((region) => region.key === key)?.state;
}

// partNumberOf is the number of the part a state names, where it names one.
function partNumberOf(state: RegionState | undefined): number | undefined {
  return state !== undefined && "part" in state ? state.part.number : undefined;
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

test("MagnumSheetRegions: at the start a region that goes is drawn as it stood, and one that comes or won't be built is not", async (t) => {
  mockTimers(t, ["setTimeout"]);
  const props = propsOf("accounts-round9", "head", start);
  assert.equal(stateOf(props, "title.context")?.kind, "atStart");
  assert.equal(stateOf(props, "title")?.kind, "stays");
  assert.equal(stateOf(props, "machine.host"), undefined, "a region an epic adds is drawn before the start");
  assert.equal(stateOf(props, "account.price"), undefined, "a region that won't be built is drawn before the start");
  await drawnInto(props, (container) => {
    const atStart = regionIn(container, "title.context");
    assert.equal(atStart.dataset.state, "atStart");
    assert.ok(atStart.classList.contains("bp-at-start"), "a region there at the start is not drawn as a thin solid line");
    const stays = regionIn(container, "title");
    assert.equal(stays.dataset.state, "stays");
    assert.ok(stays.classList.contains("bp-stays"), "a region that stays is not drawn dim");
    assertNone(container.querySelector('[data-key="machine.host"]'));
  });
});

test("MagnumSheetRegions: a region a part removes is dotted and struck with its tag, and is gone once the part has removed it", async (t) => {
  mockTimers(t, ["setTimeout"]);
  const props = propsOf("accounts-round9", "head", mid);
  assert.deepEqual(stateOf(props, "title.context"), { kind: "goes", tag: "moves into the account band" });
  assert.equal(stateOf(propsOf("accounts-round9", "head", toCome), "title.context"), undefined);
  await drawnInto(props, (container) => {
    const el = regionIn(container, "title.context");
    assert.equal(el.dataset.state, "goes");
    assert.ok(el.classList.contains("bp-goes"), "a region that goes is not drawn dotted and struck");
    assert.equal(el.querySelector(".bp-tag")?.textContent, "moves into the account band");
    assertNone(container.querySelector('[data-key="machine.load"]'), "a region a batch removed is drawn");
  });
});

test("MagnumSheetRegions: a region a part adds is chalk with no fill until the column reaches its batch", async (t) => {
  mockTimers(t, ["setTimeout"]);
  const props = propsOf("accounts-round9", "head", mid);
  assert.equal(stateOf(props, "machine.disk")?.kind, "goal");
  await drawnInto(props, (container) => {
    const el = regionIn(container, "machine.disk");
    assert.equal(el.dataset.state, "goal");
    assert.ok(el.classList.contains("bp-goal"), "a region still to be added is not drawn as chalk");
    assertNone(el.querySelector("[data-part]"), "a chalk region wears a part's tab");
  });
});

test("MagnumSheetRegions: a part still to come is drawn in its colour over a hatch, with its number in an outlined tab", async (t) => {
  mockTimers(t, ["setTimeout"]);
  const props = propsOf("accounts-round9", "head", toCome);
  assert.equal(partNumberOf(stateOf(props, "machine.disk")), 4);
  await drawnInto(props, (container) => {
    const el = regionIn(container, "machine.disk");
    assert.equal(el.dataset.state, "toCome");
    assert.ok(el.classList.contains("bp-to-come"));
    const tab = el.querySelector('[data-part="4"]');
    assert.ok(tab !== null, "a region to come has no tab");
    assert.ok(tab.classList.contains("bp-tab-plan"), "a part still to come has a filled tab");
    assert.equal(tab.textContent, "4");
    assert.match(tab.getAttribute("style") ?? "", /--o-blueprint-pigment-4/);
  });
});

test("MagnumSheetRegions: a part being built is a wash with a filled tab, and a part that has landed is solid with dark words", async (t) => {
  mockTimers(t, ["setTimeout"]);
  const building = propsOf("accounts-round9", "head", mid);
  assert.equal(stateOf(building, "machine.host")?.kind, "building");
  await drawnInto(building, (container) => {
    const el = regionIn(container, "machine.host");
    assert.equal(el.dataset.state, "building");
    assert.ok(el.classList.contains("bp-building"));
    const tab = el.querySelector('[data-part="4"]');
    assert.ok(tab !== null && !tab.classList.contains("bp-tab-plan"), "a part being built has no filled tab");
  });

  const landed = propsOf("accounts-round9", "head", done);
  assert.equal(stateOf(landed, "machine.host")?.kind, "landed");
  await drawnInto(landed, (container) => {
    const el = regionIn(container, "machine.host");
    assert.equal(el.dataset.state, "landed");
    assert.ok(el.classList.contains("bp-landed"), "a landed part is not drawn solid");
    assert.equal(el.querySelector('[data-part="4"]')?.textContent, "4");
  });
});

test("MagnumSheetRegions: an interface part's change is a skeleton from its landing, and before its landing it is still to come", async (t) => {
  mockTimers(t, ["setTimeout"]);
  const landed = propsOf("cf-planet", "row", at(2, 2, 1));
  assert.equal(stateOf(landed, "f")?.kind, "skeleton");
  assert.equal(partNumberOf(stateOf(landed, "f")), 1);
  await drawnInto(landed, (container) => {
    const el = regionIn(container, "f");
    assert.equal(el.dataset.state, "skeleton");
    assert.ok(el.classList.contains("bp-skeleton"), "an interface part's change is not drawn as a skeleton");
    assert.equal(el.querySelector('[data-part="1"]')?.textContent, "1");
  });

  const unlanded = propsOf("cf-planet", "row", at(2, 1, 1));
  assert.equal(stateOf(unlanded, "f")?.kind, "toCome", "an interface part's change is built before its landing");
});

test("MagnumSheetRegions: a region two parts change is striped in both colours, with both numbers", async (t) => {
  mockTimers(t, ["setTimeout"]);
  const props = propsOf("cf-planet", "reads", goal(9, 1));
  assert.equal(stateOf(props, "belt")?.kind, "twoParts");
  await drawnInto(props, (container) => {
    const el = regionIn(container, "belt");
    assert.equal(el.dataset.state, "twoParts");
    assert.equal(el.dataset.parts, "3 4", "a region two parts change does not name both numbers");
    assert.ok(el.classList.contains("bp-two-parts"));
    assert.match(el.getAttribute("style") ?? "", /--t2:/, "a region two parts change is not striped");
    assert.match(el.querySelector('[data-part="3"]')?.getAttribute("style") ?? "", /--o-blueprint-pigment-3/);
    assert.match(el.querySelector('[data-part="4"]')?.getAttribute("style") ?? "", /--o-blueprint-pigment-4/);
  });
});

test("MagnumSheetRegions: a region two parts change is striped only once both are built", async (t) => {
  mockTimers(t, ["setTimeout"]);
  // page.account.1.pin is changed by the inbox (part 2, built at capture 6, its landing) and by the head (part 4, built at
  // capture 9). Until both are built it is not striped: at the start of the goal's column with the work at 0 it is to come in
  // part 2's colour, as the inbox builds next.
  const toComeProps = propsOf("accounts-round9", "accounts", goal(0, 1));
  assert.equal(stateOf(toComeProps, "page.account.1.pin")?.kind, "toCome");
  assert.equal(partNumberOf(stateOf(toComeProps, "page.account.1.pin")), 2);
  await drawnInto(toComeProps, (container) => {
    const el = regionIn(container, "page.account.1.pin");
    assert.equal(el.dataset.state, "toCome");
    assert.ok(el.classList.contains("bp-to-come"));
    assert.ok(!el.classList.contains("bp-two-parts"), "a region not yet built in both is striped");
    assert.doesNotMatch(el.getAttribute("style") ?? "", /--t2:/, "a region not yet built in both has a second colour");
    assert.ok(el.querySelector('[data-part="2"]')?.classList.contains("bp-tab-plan"), "a part still to come has a filled tab");
  });

  // Only the inbox is built, and it has landed: the region is the inbox's landed state, not striped, until the head is built.
  const onlyFirst = propsOf("accounts-round9", "accounts", goal(8, 1));
  assert.equal(stateOf(onlyFirst, "page.account.1.pin")?.kind, "landed");
  assert.equal(partNumberOf(stateOf(onlyFirst, "page.account.1.pin")), 2);
  await drawnInto(onlyFirst, (container) => {
    const el = regionIn(container, "page.account.1.pin");
    assert.equal(el.dataset.state, "landed");
    assert.ok(el.classList.contains("bp-landed"));
    assert.ok(!el.classList.contains("bp-two-parts"), "a region only one part has built is striped");
    assert.doesNotMatch(el.getAttribute("style") ?? "", /--t2:/, "a region only one part has built has a second colour");
  });

  // Both are built: the region is striped in both colours, with both numbers.
  const bothProps = propsOf("accounts-round9", "accounts", goal(9, 1));
  const both = stateOf(bothProps, "page.account.1.pin");
  assert.ok(both?.kind === "twoParts", "a region both parts have built is not changed by two parts");
  assert.deepEqual(
    both.parts.map((part) => part.number),
    [2, 4],
    "the changed-by-two region does not name both parts",
  );
  await drawnInto(bothProps, (container) => {
    const el = regionIn(container, "page.account.1.pin");
    assert.equal(el.dataset.state, "twoParts");
    assert.equal(el.dataset.parts, "2 4");
    assert.ok(el.classList.contains("bp-two-parts"));
    assert.match(el.getAttribute("style") ?? "", /--t2:/, "a region both parts have built is not striped");
  });

  // The same record with its sheet captured false: nothing on it is built, so the region is not changed by two parts, built
  // or landed, and is still to come.
  const uncapturedSheet = { ...sheetOf(bothProps.record, "accounts"), captured: false };
  const uncapturedRecord = {
    ...bothProps.record,
    sheets: bothProps.record.sheets.map((s) => (s.id === "accounts" ? uncapturedSheet : s)),
  };
  const uncaptured = { ...bothProps, record: uncapturedRecord, sheet: uncapturedSheet };
  assert.equal(stateOf(uncaptured, "page.account.1.pin")?.kind, "toCome", "a sheet nothing captures draws a region as built");
  await drawnInto(uncaptured, (container) => {
    const el = regionIn(container, "page.account.1.pin");
    assert.equal(el.dataset.state, "toCome");
    for (const mark of ["bp-two-parts", "bp-building", "bp-landed"]) {
      assert.ok(!el.classList.contains(mark), `a sheet nothing captures draws its region as ${mark}`);
    }
    assert.doesNotMatch(el.getAttribute("style") ?? "", /--t2:/, "a sheet nothing captures draws its region striped");
  });
});

test("MagnumSheetRegions: a region that varies between captures is grey dots, and says so", async (t) => {
  mockTimers(t, ["setTimeout"]);
  const props = propsOf("host-capacity", "pools", at(6, 5, 1));
  assert.equal(stateOf(props, "gate.1")?.kind, "varies");
  await drawnInto(props, (container) => {
    const el = regionIn(container, "gate.1");
    assert.equal(el.dataset.state, "varies");
    assert.ok(el.classList.contains("bp-varies"));
    assert.match(el.textContent ?? "", /varies between captures/);
  });
});

test("MagnumSheetRegions: a region that won't be built is red-hatched, with WON'T BE BUILT, why and how it is checked", async (t) => {
  mockTimers(t, ["setTimeout"]);
  const props = propsOf("accounts-round9", "head", done);
  assert.equal(stateOf(props, "account.price")?.kind, "wontBuild");
  await drawnInto(props, (container) => {
    const el = regionIn(container, "account.price");
    assert.equal(el.dataset.state, "wontBuild");
    assert.ok(el.classList.contains("bp-wont"), "a region that won't be built is not red-hatched");
    assert.match(el.textContent ?? "", /WON'T BE BUILT/);
    assert.match(el.querySelector(".bp-why")?.textContent ?? "", /^list price, anywhere$/, "why it won't be built is missing");
    assert.match(el.querySelector(".bp-check")?.textContent ?? "", /^checked: the words are in no captured state$/);
  });
});

test("MagnumSheetRegions: a region nothing can check is dashed and says unchecked, with what checks it", async (t) => {
  mockTimers(t, ["setTimeout"]);
  const props = propsOf("accounts-round9", "phone", phoneDone, 640);
  assert.equal(stateOf(props, "machine")?.kind, "unchecked");
  await drawnInto(props, (container) => {
    const el = regionIn(container, "machine");
    assert.equal(el.dataset.state, "unchecked");
    assert.ok(el.classList.contains("bp-unchecked"), "a region nothing can check is not dashed");
    assert.match(el.querySelector(".bp-check")?.textContent ?? "", /^unchecked: nothing captures a phone screen yet$/);
  });
});

test("MagnumSheetRegions: the twelve states of 14.4 are each drawn at some moment of the fixtures", () => {
  const moments: RegionsProps[] = [
    propsOf("accounts-round9", "head", start),
    propsOf("accounts-round9", "head", mid),
    propsOf("accounts-round9", "head", toCome),
    propsOf("accounts-round9", "head", done),
    propsOf("accounts-round9", "phone", phoneDone, 640),
    propsOf("cf-planet", "row", at(2, 2, 1)),
    propsOf("cf-planet", "row", at(2, 1, 1)),
    propsOf("cf-planet", "reads", goal(9, 1)),
    propsOf("host-capacity", "pools", at(6, 5, 1)),
  ];
  const seen = new Set<string>();
  for (const props of moments) {
    for (const region of regionsAt(props.record, props.sheet.id, props.moment)) {
      seen.add(region.state.kind);
    }
  }
  const states = [
    "stays",
    "atStart",
    "goes",
    "goal",
    "toCome",
    "skeleton",
    "building",
    "landed",
    "twoParts",
    "varies",
    "wontBuild",
    "unchecked",
  ];
  assert.deepEqual(
    states.filter((state) => !seen.has(state)),
    [],
    "the fixtures' moments never draw these states",
  );
});

test("MagnumSheetRegions: a part's number stands on its colour, and from the seventh part its colour is stippled", async (t) => {
  mockTimers(t, ["setTimeout"]);
  const record = blueprintRecordOf("cf-moons");
  assert.deepEqual(partInk(record, "cf-moons-gap"), { number: 7, pigment: 0, stippled: true });
  assert.deepEqual(partInk(record, "cf-moons-shapes"), { number: 1, pigment: 0, stippled: false });

  const props = propsOf("cf-moons", "rings", at(5, 5, 1));
  assert.equal(stateOf(props, "gap")?.kind, "landed");
  await drawnInto(props, (container) => {
    const el = regionIn(container, "gap");
    assert.ok(el.classList.contains("bp-stippled"), "a part from the seventh is not stippled");
    const tab = el.querySelector('[data-part="7"]');
    assert.equal(tab?.textContent, "7");
    assert.match(
      tab?.getAttribute("style") ?? "",
      /--o-blueprint-pigment-1/,
      "the seventh part does not come round to the first pigment",
    );
  });
});

test("MagnumSheetRegions: no region is built before the capture of its batch, at any column", () => {
  const record = blueprintRecordOf("accounts-round9");
  const sheet = sheetOf(record, "head");
  const captures = [...record.captures].sort((a, b) => a.ordinal - b.ordinal);
  // batchOf is the ordinal of an epic's own nth capture, counting every capture of the epic in order.
  const batchOf = (epic: string, nth: number): number =>
    captures.filter((c) => c.epic === epic)[nth - 1]?.ordinal ?? Number.POSITIVE_INFINITY;
  const firstEpic = Math.min(...captures.filter((c) => c.epic !== "").map((c) => c.ordinal));
  // With the work reached to the last capture, only the column decides what is built: a change whose batch the column has
  // not reached is chalk, and nothing before the start is drawn.
  for (let ordinal = 1; ordinal <= captures.length; ordinal++) {
    const drawn: DrawnRegion[] = regionsAt(record, "head", at(ordinal, captures.length));
    for (const region of sheet.regions) {
      if (region.disposition !== RegionDisposition.COMES) {
        continue;
      }
      const batch = Math.min(...region.epics.map((epic, i) => batchOf(epic, region.at[i])));
      const state: RegionState | undefined = drawn.find((d) => d.key === region.key)?.state;
      if (ordinal < firstEpic) {
        assert.equal(state, undefined, `${region.key} is drawn at ordinal ${ordinal}, before the start`);
      } else if (ordinal < batch) {
        assert.equal(state?.kind, "goal", `${region.key} is drawn as built at ordinal ${ordinal}, before its batch ${batch}`);
      } else {
        assert.ok(
          state?.kind === "building" || state?.kind === "landed",
          `${region.key} is not built at ordinal ${ordinal}, past its batch ${batch}`,
        );
      }
    }
  }
});

test("MagnumSheetRegions: nothing is built on a sheet nothing captures, so its changes stay to come", async (t) => {
  mockTimers(t, ["setTimeout"]);
  const props = propsOf("accounts-round9", "phone", phoneDone, 640);
  assert.equal(stateOf(props, "account.who")?.kind, "toCome");
  assert.equal(stateOf(props, "account.windows")?.kind, "toCome");
  await drawnInto(props, (container) => {
    assert.equal(regionIn(container, "account.who").dataset.state, "toCome");
    for (const state of ["landed", "building", "skeleton", "twoParts"]) {
      assertNone(container.querySelector(`[data-state="${state}"]`), `a phone nothing captures is drawn as ${state}`);
    }
  });
});

test("MagnumSheetRegions: the drawing is scaled to its room, and its pins and the words under it are not", async (t) => {
  mockTimers(t, ["setTimeout"]);
  const head = sheetOf(blueprintRecordOf("accounts-round9"), "head");
  assert.equal(scaleFor(head, 960), 1);
  assert.equal(scaleFor(head, 864), 0.9);

  const props = propsOf("accounts-round9", "head", mid);
  await drawnInto(props, (container) => {
    const drawing = container.querySelector<HTMLElement>(".bp-drawing");
    assert.ok(drawing !== null, "the drawing is not drawn");
    assert.match(drawing.getAttribute("style") ?? "", /scale\(0\.9\)/, "the drawing is not scaled to its room");

    const pin = container.querySelector<HTMLElement>('[data-pin="4"]');
    assert.ok(pin !== null, "pin 4 is not drawn");
    assert.equal(drawing.contains(pin), false, "a pin is drawn inside the scaled drawing");
    assert.equal(pin.style.left, `${20 * 0.9}px`, "a pin does not stand on its region's place at the scale");

    const line = container.querySelector<HTMLElement>('.bp-title-line[data-pins="4"]');
    assert.ok(line !== null, "the title block says nothing of pin 4");
    assert.equal(drawing.contains(line), false, "a line of the title block is drawn inside the scaled drawing");
    assert.match(line.textContent ?? "", /A host that can’t be read shows its name and no meters/);
  });
});

test("MagnumSheetRegions: a pin whose region has no place is listed under the drawing, not on it", async (t) => {
  mockTimers(t, ["setTimeout"]);
  const props = propsOf("host-capacity", "cost", at(6, 5, 1));
  const pin = props.pins.find((p) => p.pin.region === "cap.cost");
  assert.ok(pin !== undefined, "the cost sheet has no pin on cap.cost");
  await drawnInto(props, (container) => {
    const el = container.querySelector<HTMLElement>(`[data-pin="${pin.pin.number}"]`);
    assert.ok(el !== null, "the pin is not drawn");
    assert.equal(el.getAttribute("style"), null, "a pin with no place is given a position");
    assert.ok(container.querySelector(".bp-unplaced")?.contains(el), "a pin with no place is not listed under the drawing");
  });
});

test("MagnumSheetRegions: a line of text marks what comes with +, what goes with − and struck, and what won't be built with ×", async (t) => {
  mockTimers(t, ["setTimeout"]);
  const pools = propsOf("hosts-push", "pools", at(2, 2, 1));
  assert.equal(stateOf(pools, "gnomon.ping")?.kind, "goes");
  assert.equal(stateOf(pools, "gate.heard")?.kind, "goal");
  await drawnInto(pools, (container) => {
    const goes = regionIn(container, "gnomon.ping");
    assert.equal(goes.querySelector(".bp-sign")?.textContent, "−");
    assert.ok(goes.classList.contains("bp-goes"), "a line that goes is not struck");
    assert.equal(goes.querySelector(".bp-text")?.textContent, "unreachable: ping timed out");
    assert.equal(regionIn(container, "gate.heard").querySelector(".bp-sign")?.textContent, "+");
  });

  const refused = propsOf("host-capacity", "pools", goal(5, 1));
  await drawnInto(refused, (container) => {
    const el = regionIn(container, "refused");
    assert.equal(el.dataset.state, "wontBuild");
    assert.equal(el.querySelector(".bp-sign")?.textContent, "×");
    assert.match(el.textContent ?? "", /WON'T BE BUILT/);
  });
});

test("MagnumSheetRegions: a phone's screen is drawn inside a phone's frame, and a web page is not", async (t) => {
  mockTimers(t, ["setTimeout"]);
  await drawnInto(propsOf("accounts-round9", "phone", phoneDone, 640), (container) => {
    assert.ok(container.querySelector('[data-frame="phone"] [data-key="account.who"]') !== null, "the phone has no frame");
  });
  await drawnInto(propsOf("accounts-round9", "head", done), (container) => {
    assertNone(container.querySelector("[data-frame]"), "a web page is drawn inside a phone's frame");
  });
});

test("MagnumSheetRegions: a revision draws only the regions it draws", () => {
  const record = blueprintRecordOf("accounts-round9");
  const first = regionsAt(record, "head", goal(10, 1)).map((region) => region.key);
  const second = regionsAt(record, "head", goal(10, 2)).map((region) => region.key);
  assert.ok(!first.includes("machine.cpu"), "revision 1 draws a region it does not draw");
  assert.ok(second.includes("machine.cpu"), "revision 2 leaves out a region it draws");
});
