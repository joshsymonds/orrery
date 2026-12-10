import assert from "node:assert/strict";
import { test } from "node:test";

import { render } from "preact";

import type { BlueprintRecord, Sheet } from "../../gen/orrery/v1/blueprint_pb";
import { blueprintRecordOf } from "../../fixtures/magnum";
import { mockTimers } from "../../testclock";
import { assertNone, installTestDom, removeTestDom } from "../../testdom";
import type { DrawnPin, Moment } from "./model";
import { Regions, type RegionsProps } from "./regions";

// The moments the tests draw sc-link's paths sheet at, of its second revision. The scene #ato is as proposed: every part is
// still to come, so the goal column with nothing reached. The scene #ato-mid has the first part built and landed, the second to
// come, and the third not yet reached. The start is before any part, and the goal is every part landed.
const start: Moment = { revision: 2, column: { kind: "start" }, reached: 0 };
const ato: Moment = { revision: 2, column: { kind: "goal" }, reached: 0 };
const atoMid: Moment = { revision: 2, column: { kind: "capture", ordinal: 4 }, reached: 3 };
const goal: Moment = { revision: 2, column: { kind: "goal" }, reached: 6 };

// sheetOf is the paths sheet of a record, which the record must hold.
function sheetOf(record: BlueprintRecord): Sheet {
  const sheet = record.sheets.find((s) => s.id === "paths");
  if (sheet === undefined) {
    throw new Error(`${record.design} has no sheet paths`);
  }
  return sheet;
}

// propsOf is the paths sheet of sc-link at a moment, with every pin the record puts on it, with no ruling yet.
function propsOf(moment: Moment): RegionsProps {
  const record = blueprintRecordOf("sc-link");
  const pins = record.pins
    .filter((pin) => pin.sheet === "paths")
    .map((pin): DrawnPin => ({ pin, standing: { kind: "none" } }));
  const title = pins.map(({ pin }) => ({ pins: [pin.number], text: pin.words }));
  return { record, sheet: sheetOf(record), moment, roomWidth: 864, pins, title };
}

// titleOf is the title of the part with number in sc-link.
function titleOf(number: number): string {
  const part = blueprintRecordOf("sc-link").parts.find((p) => p.number === number);
  if (part === undefined) {
    throw new Error(`sc-link has no part ${number}`);
  }
  return part.title;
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

// wayIn is the path drawn with key, which must be drawn.
function wayIn(container: HTMLElement, key: string): HTMLElement {
  const el = container.querySelector<HTMLElement>(`[data-key="${key}"]`);
  assert.ok(el !== null, `the path ${key} is not drawn`);
  return el;
}

// barrierIn is the barrier of the path drawn with key, or null where the path has none.
function barrierIn(container: HTMLElement, key: string): HTMLElement | null {
  return wayIn(container, key).querySelector<HTMLElement>(".bp-barrier");
}

// saidIn is the words of the path with key, which its node says and which must be drawn.
function saidIn(container: HTMLElement, key: string): HTMLElement {
  const el = container.querySelector<HTMLElement>(`[data-said="${key}"]`);
  assert.ok(el !== null, `the words of path ${key} are not drawn`);
  return el;
}

// nodeIn is the node drawn with key, which must be drawn.
function nodeIn(container: HTMLElement, key: string): HTMLElement {
  const el = container.querySelector<HTMLElement>(`[data-node="${key}"]`);
  assert.ok(el !== null, `the node ${key} is not drawn`);
  return el;
}

test("MagnumSheetKinds: at the start every probe is drawn open with no barrier, and the path with no probe is grey and unchecked", async (t) => {
  mockTimers(t, ["setTimeout"]);
  await drawnInto(propsOf(start), (container) => {
    for (const key of ["p.guess", "p.old", "p.silent", "p.orph", "p.stream"]) {
      assert.equal(wayIn(container, key).dataset.state, "open", `${key} is not drawn open at the start`);
      assertNone(barrierIn(container, key), `${key} has a barrier at the start`);
    }
    assert.equal(saidIn(container, "p.guess").textContent, "no limit on tries today");
    assert.equal(wayIn(container, "p.token").dataset.state, "unchecked");
    assert.equal(saidIn(container, "p.token").textContent, "unchecked: nothing probes it");
  });
});

test("MagnumSheetKinds: as proposed, each path whose part is still to come has its barrier hatched in that part's colour, and says still open: to be sealed", async (t) => {
  mockTimers(t, ["setTimeout"]);
  const expected: [string, number][] = [
    ["p.guess", 1],
    ["p.old", 1],
    ["p.silent", 2],
    ["p.stream", 2],
    ["p.orph", 3],
  ];
  await drawnInto(propsOf(ato), (container) => {
    for (const [key, number] of expected) {
      const way = wayIn(container, key);
      assert.equal(way.dataset.state, "plan", `${key} is not drawn as a part still to come`);
      assert.equal(way.dataset.parts, String(number));
      const bar = barrierIn(container, key);
      assert.ok(bar !== null && bar.classList.contains("bp-barrier-plan"), `${key} has no barrier hatched in its part's colour`);
      assert.ok(bar.getAttribute("style")?.includes(`var(--o-blueprint-pigment-${number})`), `${key} is not in part ${number}'s colour`);
      const said = saidIn(container, key);
      assert.ok(said.textContent?.includes("still open: to be sealed"), `${key} does not say still open: to be sealed`);
      assert.ok(said.textContent?.includes(titleOf(number)), `${key} does not name part ${number}`);
      const tab = said.querySelector(`[data-part="${number}"]`);
      assert.ok(tab?.classList.contains("bp-tab-plan"), `${key}'s part ${number} has no outlined tab`);
    }
  });
});

test("MagnumSheetKinds: a sealed path has its barrier solid in its part's colour, and says sealed: the probe fails with the part's number and title", async (t) => {
  mockTimers(t, ["setTimeout"]);
  await drawnInto(propsOf(atoMid), (container) => {
    for (const key of ["p.guess", "p.old"]) {
      const way = wayIn(container, key);
      assert.equal(way.dataset.state, "sealed", `${key} is not drawn sealed once part 1 has landed`);
      const bar = barrierIn(container, key);
      assert.ok(bar !== null, `${key} has no barrier`);
      assert.ok(bar.classList.contains("bp-barrier-sealed"), `${key} has no solid barrier`);
      assert.ok(!bar.classList.contains("bp-barrier-plan"), `${key} is still hatched`);
      assert.ok(bar.getAttribute("style")?.includes("var(--o-blueprint-pigment-1)"), `${key}'s barrier is not in part 1's colour`);
      const said = saidIn(container, key);
      assert.ok(said.textContent?.includes("sealed: the probe fails"), `${key} does not say sealed: the probe fails`);
      assert.ok(said.textContent?.includes(titleOf(1)), `${key} does not name part 1 by its title`);
      const tab = said.querySelector('[data-part="1"]');
      assert.ok(tab !== null && !tab.classList.contains("bp-tab-plan"), `${key}'s part 1 has no filled tab`);
    }
  });
});

test("MagnumSheetKinds: a path no part has reached yet draws the goal's chalk dashed barrier, with what stays open today", async (t) => {
  mockTimers(t, ["setTimeout"]);
  await drawnInto(propsOf(atoMid), (container) => {
    assert.equal(wayIn(container, "p.stream").dataset.state, "chalk");
    assert.equal(wayIn(container, "p.orph").dataset.state, "chalk");
    for (const key of ["p.stream", "p.orph"]) {
      assert.ok(barrierIn(container, key)?.classList.contains("bp-barrier-chalk"), `${key} has no chalk dashed barrier`);
    }
    assert.equal(saidIn(container, "p.stream").textContent, "links with no one at the machine");
    assert.equal(saidIn(container, "p.orph").textContent, "handed over with the link today");
  });
});

test("MagnumSheetKinds: at the goal each path is sealed by the part that seals it, with that part's title, and none is still hatched or chalk", async (t) => {
  mockTimers(t, ["setTimeout"]);
  const sealers: [string, number][] = [
    ["p.silent", 2],
    ["p.stream", 2],
    ["p.orph", 3],
  ];
  await drawnInto(propsOf(goal), (container) => {
    for (const [key, number] of sealers) {
      assert.equal(wayIn(container, key).dataset.state, "sealed", `${key} is not sealed at the goal`);
      assert.equal(wayIn(container, key).dataset.parts, String(number));
      assert.ok(saidIn(container, key).textContent?.includes(titleOf(number)), `${key} does not name part ${number} by its title`);
    }
    assert.equal(container.querySelectorAll(".bp-barrier-plan, .bp-barrier-chalk").length, 0, "a barrier at the goal is still hatched or chalk");
  });
});

test("MagnumSheetKinds: a path with no probe is grey, says unchecked: nothing probes it, and is never sealed at any column", async (t) => {
  mockTimers(t, ["setTimeout"]);
  const columns: Moment[] = [
    start,
    ato,
    atoMid,
    goal,
    { ...goal, revision: 1 },
    ...[1, 2, 3, 4, 5, 6].map((ordinal): Moment => ({ revision: 2, column: { kind: "capture", ordinal }, reached: ordinal })),
  ];
  for (const moment of columns) {
    await drawnInto(propsOf(moment), (container) => {
      const way = wayIn(container, "p.token");
      assert.equal(way.dataset.state, "unchecked", `p.token is not unchecked at ${JSON.stringify(moment)}`);
      assert.ok(way.classList.contains("bp-way-unchecked"), `p.token is not grey at ${JSON.stringify(moment)}`);
      assertNone(barrierIn(container, "p.token"), `p.token has a barrier at ${JSON.stringify(moment)}`);
      assert.equal(saidIn(container, "p.token").textContent, "unchecked: nothing probes it");
    });
  }
});

test("MagnumSheetKinds: the zones are drawn with their names, and each path's words sit in the node it starts from", async (t) => {
  mockTimers(t, ["setTimeout"]);
  const sheet = sheetOf(blueprintRecordOf("sc-link"));
  const scenario = sheet.scenario;
  if (scenario === undefined) {
    throw new Error("sc-link's paths sheet has no scenario");
  }
  await drawnInto(propsOf(goal), (container) => {
    const names = [...container.querySelectorAll(".bp-zone-name")].map((el) => el.textContent);
    assert.deepEqual(names, scenario.zones.map((zone) => zone.name));
    for (const node of scenario.nodes) {
      assert.equal(nodeIn(container, node.key).querySelector(".bp-node-label")?.textContent, node.label);
    }
    const revision = sheet.revisions.find((r) => r.number === goal.revision);
    for (const region of revision?.regions ?? []) {
      const from = region.path?.from ?? "";
      const node = saidIn(container, region.key).closest<HTMLElement>("[data-node]");
      assert.equal(node?.dataset.node, from, `${region.key}'s words are not in the node it starts from`);
    }
  });
});

test("MagnumSheetKinds: a node and a path with a first revision appear from that revision", async (t) => {
  mockTimers(t, ["setTimeout"]);
  await drawnInto(propsOf({ ...goal, revision: 1 }), (container) => {
    wayIn(container, "p.guess");
    assertNone(container.querySelector('[data-node="a4"]'), "a node is drawn before its first revision");
    assertNone(container.querySelector('[data-key="p.stream"]'), "a path is drawn before its first revision");
  });
  await drawnInto(propsOf(goal), (container) => {
    nodeIn(container, "a4");
    wayIn(container, "p.stream");
  });
});
