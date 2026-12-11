import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";

import { render } from "preact";
import { act } from "preact/test-utils";

import type { BlueprintRecord, Sheet } from "../../gen/orrery/v1/blueprint_pb";
import { FieldWatchResponseSchema } from "../../gen/orrery/v1/field_pb";
import type { FieldEvent } from "../../gen/orrery/v1/fieldevent_pb";
import { blueprintRecordOf, decodeFixture } from "../../fixtures/magnum";
import accountsWatch from "../../../../testdata/magnum/json/field_watch_accounts_round9.json";
import hostsPushWatch from "../../../../testdata/magnum/json/field_watch_hosts_push.json";
import { mockTimers } from "../../testclock";
import { assertNone, installTestDom, removeTestDom } from "../../testdom";
import { Arriving, type Clock } from "./arriving";
import type { Moment } from "./model";

// The tests draw two sheets of the fixtures' records, each moved on by the Field.Watch events of its fixture. Accounts round 9's
// web head stands at its capture 6, so its first batch fills twelve boxes from the left of the page. Hosts push's take sheet stands
// at its capture 2, with three lines, so its batch's fill is followed by a landing's sheen across the same lines. Every step runs on
// a fake clock the test moves itself: no real timer is set.

// fakeClock is a clock the test moves: its time changes only by advance, and each step runs when its time comes, in order.
class FakeClock implements Clock {
  private time = 0;
  private steps: { due: number; run: () => void; live: boolean }[] = [];

  now(): number {
    return this.time;
  }

  after(ms: number, run: () => void): () => void {
    const step = { due: this.time + ms, run, live: true };
    this.steps.push(step);
    return () => {
      step.live = false;
    };
  }

  // pending counts the steps that have neither run nor been cancelled.
  pending(): number {
    return this.steps.filter((step) => step.live).length;
  }

  // advance moves the clock on by ms, running each step that falls due by then, in the order they fall due.
  advance(ms: number): void {
    const target = this.time + ms;
    let next = this.nextDue(target);
    while (next !== undefined) {
      next.live = false;
      this.time = next.due;
      next.run();
      next = this.nextDue(target);
    }
    this.time = target;
  }

  private nextDue(target: number): { due: number; run: () => void; live: boolean } | undefined {
    return this.steps.filter((step) => step.live && step.due <= target).sort((a, b) => a.due - b.due)[0];
  }
}

// Screen draws one sheet of a design into a container, its arrivals running on a fake clock.
interface Screen {
  readonly clock: FakeClock;
  readonly container: HTMLElement;
  // show draws the sheet with the events it has been given. Events an earlier show applied change nothing again.
  show(events: readonly FieldEvent[], reduced?: boolean): Promise<void>;
  // advance moves the clock on by ms, and draws the sheet as the moved clock now shows it, as a frame of the page would.
  advance(ms: number): Promise<void>;
}

// withSheet draws a sheet of a design's record at a moment into a fresh DOM, runs check with the screen, then removes the DOM.
async function withSheet(design: string, sheetId: string, moment: Moment, check: (screen: Screen) => Promise<void>): Promise<void> {
  const window = installTestDom();
  const container = document.createElement("div");
  document.body.append(container);
  const record: BlueprintRecord = blueprintRecordOf(design);
  const sheet = sheetOf(record, sheetId);
  const clock = new FakeClock();
  let given: { events: readonly FieldEvent[]; reduced: boolean } = { events: [], reduced: false };
  // paint draws the sheet with what it was given, at the clock's time as it stands now.
  const paint = (): void => {
    render(
      <Arriving
        record={record}
        sheet={sheet}
        moment={moment}
        roomWidth={864}
        events={given.events}
        clock={clock}
        reduced={given.reduced}
      />,
      container,
    );
  };
  const screen: Screen = {
    clock,
    container,
    async show(events, reduced = false) {
      given = { events, reduced };
      await act(paint);
    },
    async advance(ms) {
      await act(() => {
        clock.advance(ms);
        paint();
      });
    },
  };
  try {
    await check(screen);
  } finally {
    await act(() => {
      render(null, container);
    });
    container.remove();
    await removeTestDom(window);
  }
}

// sheetOf is the sheet of a record with id, which the record must hold.
function sheetOf(record: BlueprintRecord, id: string): Sheet {
  const sheet = record.sheets.find((s) => s.id === id);
  if (sheet === undefined) {
    throw new Error(`${record.design} has no sheet ${id}`);
  }
  return sheet;
}

// watchEvents gives a fixture's Field.Watch events, in order, each frame's event.
function watchEvents(frames: unknown[]): FieldEvent[] {
  return frames.map((frame) => {
    const event = decodeFixture(FieldWatchResponseSchema, frame).event;
    assert.ok(event !== undefined, "a Field.Watch frame holds an event");
    return event;
  });
}

// through gives the events up to and including sequence number seq.
function through(events: readonly FieldEvent[], seq: number): FieldEvent[] {
  return events.filter((event) => event.seq <= BigInt(seq));
}

const accountsEvents = watchEvents(accountsWatch);
const hostsEvents = watchEvents(hostsPushWatch);

// headAtSix is the head's moment before its first batch: revision 2, at capture 6, with the work reached as far as capture 6.
const headAtSix: Moment = { revision: 2, column: { kind: "capture", ordinal: 6 }, reached: 6 };
// takeAtTwo is the take sheet's moment before host protocol's batch: revision 1, at capture 2.
const takeAtTwo: Moment = { revision: 1, column: { kind: "capture", ordinal: 2 }, reached: 2 };

// pourOrder is the order the head's first batch fills its regions in: from the left of each region's place, and from the top where
// two stand in one column. Revision 2 of the head draws no machine.load, so that region is not among them.
const pourOrder = [
  "machine.host",
  "account.who",
  "machine.cpu",
  "account.windows",
  "machine.memory",
  "machine.disk",
  "account.why",
  "title.context",
  "account.context",
  "machine.net",
  "account.usage",
];

// Timed is one step of an arrival on a sheet's timeline: the region it moves, its stage, and when on the clock it begins and how long
// it runs.
interface Timed {
  key: string;
  stage: "filling" | "sheen";
  start: number;
  span: number;
}

// pourTimeline is the first batch on the head: each region fills 620 ms, begun 110 ms after the one before it.
const pourTimeline: Timed[] = pourOrder.map((key, j): Timed => ({ key, stage: "filling", start: 110 * j, span: 620 }));

// takeTimeline is host protocol's batch on the take sheet, which fills its three regions, and then the landing after it, whose sheen
// crosses the same three, 640 ms each and begun 70 ms apart.
const takeTimeline: Timed[] = [
  { key: "req", stage: "filling", start: 0, span: 620 },
  { key: "req.body", stage: "filling", start: 110, span: 620 },
  { key: "work", stage: "filling", start: 220, span: 620 },
  { key: "req", stage: "sheen", start: 840, span: 640 },
  { key: "req.body", stage: "sheen", start: 910, span: 640 },
  { key: "work", stage: "sheen", start: 980, span: 640 },
];

// expectedAt gives the arrivals a timeline has running at ms, each as its key, stage and progress, in the form drawnArrivals gives.
function expectedAt(timeline: readonly Timed[], ms: number): string[] {
  return timeline
    .filter((step) => ms >= step.start && ms < step.start + step.span)
    .map((step) => `${step.key} ${step.stage} ${(((ms - step.start) / step.span) * 100).toFixed(6)}`)
    .sort();
}

// regionOf is the element that draws the region with key, which must be drawn.
function regionOf(container: HTMLElement, key: string): HTMLElement {
  const el = container.querySelector<HTMLElement>(`[data-key="${key}"]`);
  assert.ok(el !== null, `the region ${key} is not drawn`);
  return el;
}

// customProperty reads a custom property from an element's inline style, or undefined where the style does not set it.
function customProperty(el: HTMLElement, name: string): string | undefined {
  const match = new RegExp(`${name}:\\s*([^;]+)`).exec(el.getAttribute("style") ?? "");
  return match?.[1].trim();
}

// drawnArrivals gives the arrivals drawn now, each as its key, stage and progress, in the form expectedAt gives.
function drawnArrivals(container: HTMLElement): string[] {
  return Array.from(container.querySelectorAll<HTMLElement>("[data-arrive]"), (el) => {
    const progress = Number.parseFloat(customProperty(el, "--arrive-at") ?? "NaN");
    return `${el.getAttribute("data-key")} ${el.getAttribute("data-arrive")} ${progress.toFixed(6)}`;
  }).sort();
}

// titleLines gives the title block's lines as drawn: the pins each says of, by the number the line wears, and its words.
function titleLines(container: HTMLElement): { pins: string; text: string }[] {
  return Array.from(container.querySelectorAll<HTMLElement>(".bp-title-line"), (el) => ({
    pins: el.getAttribute("data-pins") ?? "",
    text: el.textContent ?? "",
  }));
}

// balloons gives each drawn pin's balloon by its number, as its markup stands.
function balloons(container: HTMLElement): Map<string, string> {
  return new Map(
    Array.from(container.querySelectorAll<HTMLElement>("[data-pin]"), (el) => [el.getAttribute("data-pin") ?? "", el.outerHTML]),
  );
}

// regionsMarkup gives each drawn region's markup, by key, as it stands.
function regionsMarkup(container: HTMLElement): Map<string, string> {
  return new Map(
    Array.from(container.querySelectorAll<HTMLElement>("[data-key]"), (el) => [el.getAttribute("data-key") ?? "", el.outerHTML]),
  );
}

test("MagnumSheetArriving: a region filling wears a white edge, which blueprint.css draws for its data-arrive", () => {
  const css = readFileSync(new URL("../../../src/magnum/blueprint/blueprint.css", import.meta.url), "utf8");
  assert.match(css, /\.bp-region\[data-arrive="filling"\] \{[^}]*border-color: #fff/, "a box filling has a white border");
  assert.match(css, /\.bp-line\[data-arrive="filling"\] \{[^}]*border-left-color: #fff/, "a line filling has a white edge");
});

test("MagnumSheetArriving: bp-pour-mid: a batch fills each region it changed from the left, 620 ms each and 110 ms apart", async (t) => {
  mockTimers(t, ["setTimeout"]);
  await withSheet("accounts-round9", "head", headAtSix, async ({ clock, container, show, advance }) => {
    await show(through(accountsEvents, 20));
    for (const ms of [0, 109, 110, 310, 620, 1210, 1829]) {
      await advance(ms - clock.now());
      assert.equal(clock.now(), ms);
      assert.deepEqual(drawnArrivals(container), expectedAt(pourTimeline, ms), `the arrivals drawn at ${ms} ms`);
      if (ms === 310) {
        assert.equal(customProperty(regionOf(container, pourOrder[0]), "--arrive-at"), "50%", "halfway through at 310 ms");
      }
    }
  });
});

test("MagnumSheetArriving: bp-pour-done: a filled region is the wash its batch left, and a region the batch removed is gone", async (t) => {
  mockTimers(t, ["setTimeout"]);
  await withSheet("accounts-round9", "head", headAtSix, async ({ clock, container, show, advance }) => {
    await show(through(accountsEvents, 20));
    await advance(620);
    assert.equal(regionOf(container, pourOrder[0]).getAttribute("data-arrive"), null, "machine.host is done at 620 ms");
    assert.equal(regionOf(container, pourOrder[0]).getAttribute("data-state"), "building", "its wash, as the batch built it");
    await advance(1210);
    assert.equal(clock.now(), 1830);
    assert.deepEqual(drawnArrivals(container), [], "no region is still filling once the last one has filled");
    assert.equal(regionOf(container, pourOrder[0]).getAttribute("data-state"), "building");
    assertNone(container.querySelector('[data-key="machine.load"]'), "machine.load goes with its batch");
    assertNone(container.querySelector('[data-arrive]'), "no region wears an arrival");
  });
});

test("MagnumSheetArriving: a landing's sheen crosses each region its part changed, 640 ms each and 70 ms apart, then the wash is solid", async (t) => {
  mockTimers(t, ["setTimeout"]);
  await withSheet("hosts-push", "take", takeAtTwo, async ({ clock, container, show, advance }) => {
    await show(through(hostsEvents, 6));
    for (const ms of [0, 110, 500, 840, 910, 1000, 1479, 1480, 1550, 1620]) {
      await advance(ms - clock.now());
      assert.deepEqual(drawnArrivals(container), expectedAt(takeTimeline, ms), `the arrivals drawn at ${ms} ms`);
      if (ms === 840) {
        assert.equal(regionOf(container, "req").getAttribute("data-state"), "building", "the wash before the sheen");
      }
      if (ms === 1480) {
        assert.equal(regionOf(container, "req").getAttribute("data-state"), "landed", "solid once the sheen has crossed");
      }
    }
    for (const key of ["req", "req.body", "work"]) {
      assert.equal(regionOf(container, key).getAttribute("data-state"), "landed");
      assert.equal(regionOf(container, key).classList.contains("bp-landed"), true, `${key} is solid after its sheen`);
    }
  });
});

test("MagnumSheetArriving: an event already applied changes nothing: no region fills again and no timer is set", async (t) => {
  mockTimers(t, ["setTimeout"]);
  await withSheet("accounts-round9", "head", headAtSix, async ({ clock, container, show, advance }) => {
    await show(through(accountsEvents, 20));
    await advance(500);
    const drawn = regionsMarkup(container);
    const pending = clock.pending();
    await show([...through(accountsEvents, 20), ...through(accountsEvents, 20)]);
    assert.deepEqual(regionsMarkup(container), drawn, "the events given again draw the sheet as it was");
    assert.equal(clock.pending(), pending, "no step is added for an event already applied");
    await advance(1330);
    assert.deepEqual(drawnArrivals(container), []);
    await show(through(accountsEvents, 20));
    assert.deepEqual(drawnArrivals(container), [], "a batch that has passed does not fill again when its event is given again");
  });
});

test("MagnumSheetArriving: under reduced motion each arrival is a cut: the state it reaches is drawn at once, and nothing moves", async (t) => {
  mockTimers(t, ["setTimeout"]);
  await withSheet("hosts-push", "take", takeAtTwo, async ({ clock, container, show, advance }) => {
    await show(through(hostsEvents, 6), true);
    assert.deepEqual(drawnArrivals(container), [], "no region is arriving");
    for (const key of ["req", "req.body", "work"]) {
      assert.equal(regionOf(container, key).getAttribute("data-state"), "landed", `${key} is landed at once`);
    }
    assert.equal(clock.pending(), 0, "a cut sets no timer");
    const drawn = regionsMarkup(container);
    await advance(5000);
    assert.deepEqual(regionsMarkup(container), drawn, "nothing moves as the clock goes on");
  });
});

test("MagnumSheetArriving: a pin_ruled event changes that pin's balloon and title-block line and nothing else", async (t) => {
  mockTimers(t, ["setTimeout"]);
  await withSheet("accounts-round9", "head", headAtSix, async ({ container, show }) => {
    await show(through(accountsEvents, 22));
    const balloonsBefore = balloons(container);
    const regionsBefore = regionsMarkup(container);
    const linesBefore = titleLines(container);
    assert.ok(balloonsBefore.get("4")?.includes("bp-pin-none"), "pin 4 has no ruling yet");
    assert.equal(linesBefore.filter((line) => line.text.includes("failed")).length, 0);

    await show(through(accountsEvents, 23));
    const balloonsAfter = balloons(container);
    assert.ok(balloonsAfter.get("4")?.includes("bp-pin-fails"), "pin 4 fails once its ruling arrives");
    for (const [number, markup] of balloonsBefore) {
      if (number !== "4") {
        assert.equal(balloonsAfter.get(number), markup, `pin ${number} is drawn as it was`);
      }
    }
    assert.deepEqual(regionsMarkup(container), regionsBefore, "no region changes");
    const linesAfter = titleLines(container);
    assert.deepEqual(
      linesAfter.filter((line) => !line.text.includes("failed")),
      linesBefore,
      "every other line of the title block is as it was",
    );
    assert.equal(linesAfter.filter((line) => line.text.includes("failed")).length, 1, "pin 4 gains one line of its own");
  });
});
