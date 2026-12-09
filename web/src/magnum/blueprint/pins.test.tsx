import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { test } from "node:test";
import { fileURLToPath } from "node:url";

import type { JSX } from "preact";
import { render } from "preact";

import { blueprintRecordOf } from "../../fixtures/magnum";
import type { BlueprintRecord, Sheet } from "../../gen/orrery/v1/blueprint_pb";
import { installTestDom, removeTestDom } from "../../testdom";
import type { DrawnRegion, Moment, RegionState } from "./model";
import { Pins } from "./pins";
import { pinsAt, pinTip, regionTip, titleBlock } from "./pinstate";
import { TitleBlock } from "./titleblock";

// The blueprint's stylesheet, read as text: the sizes of the balloons and of the title block's words are its rules. The repository
// root is four directories above this file, as it is when bundled to web/build/magnum/blueprint/.
const repo = fileURLToPath(new URL("../../../../", import.meta.url));
const stylesheet = readFileSync(join(repo, "web/src/magnum/blueprint/blueprint.css"), "utf8");

// declarationsOf gives the declarations of one class's rule in the stylesheet.
function declarationsOf(className: string): string {
  const rule = stylesheet.match(new RegExp(`\\.${className}\\s*\\{([^}]*)\\}`));
  assert.ok(rule, `the stylesheet has no rule for .${className}`);
  return rule[1];
}

// The moments the frames of the blueprints draw, read from the design records the fixtures hold. A column is where the moment
// stands on the road, and reached is the last capture the work has reached.
const BP_DONE: Moment = { revision: 2, column: { kind: "goal" }, reached: 10 }; // round 9, all of it landed
const OV_OPEN: Moment = { revision: 2, column: { kind: "capture", ordinal: 7 }, reached: 10 }; // the head opened at its first batch
const BP_POUR_DONE: Moment = { revision: 2, column: { kind: "capture", ordinal: 7 }, reached: 7 }; // a batch of the head passes
const BP_PHONE: Moment = { revision: 1, column: { kind: "goal" }, reached: 10 }; // the phone screen, which nothing captures
const PLANET_MID: Moment = { revision: 2, column: { kind: "part", epic: "cf-planet-surface" }, reached: 5 }; // the planet, part built

// The design records the frames read: round 9, whose head has four pins and whose phone screen nothing captures, the planet, and
// hosts push, whose take sheet is drawn from text.
const round9 = blueprintRecordOf("accounts-round9");
const planet = blueprintRecordOf("cf-planet");
const hostsPush = blueprintRecordOf("hosts-push");

// sheet gives a sheet of a design's record by its id, failing the test when the record holds no such sheet.
function sheet(record: BlueprintRecord, id: string): Sheet {
  const found = record.sheets.find((s) => s.id === id);
  assert.ok(found, `the record holds no sheet ${id}`);
  return found;
}

// drawnRegion gives a region of a sheet in the state the test draws it in: the region's own record, with the state and the parts
// the state names.
function drawnRegion(sheetOf: Sheet, key: string, state: RegionState): DrawnRegion {
  const region = sheetOf.regions.find((r) => r.key === key);
  assert.ok(region, `the sheet holds no region ${key}`);
  return { key, state, region, parts: state.kind === "twoParts" ? state.parts.map((p) => p.number) : [] };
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

// lineOf gives the title block's line that one pin, by its number on the sheet, has of its own.
function lineOf(lines: { pins: number[]; text: string }[], number: number): string | undefined {
  return lines.find((l) => l.pins.length === 1 && l.pins[0] === number)?.text;
}

test("MagnumSheetPins: pins are numbered from 1 in reading order, from the top left, as the sheet draws them", async () => {
  const head = sheet(round9, "head");
  // The head's pin on the machine's host is first in reading order; the pin on its net is to the right of it, in the same row.
  assert.deepEqual(
    pinsAt(round9, head.id, BP_DONE).map((d) => d.pin.words),
    [
      "A host that can’t be read shows its name and no meters, never 0%",
      "Its own machine’s cpu, memory, disk and net",
      "The account it spends from, and why",
      "The context meter moves down into the account band",
    ],
  );
  // At revision 1 the net pin is not yet drawn, so the pins that are drawn are numbered from 1 again.
  assert.deepEqual(
    pinsAt(round9, head.id, { ...BP_DONE, revision: 1 }).map((d) => d.pin.words),
    [
      "A host that can’t be read shows its name and no meters, never 0%",
      "The account it spends from, and why",
      "The context meter moves down into the account band",
    ],
  );
  // The balloons carry those numbers.
  let numbers: string[] = [];
  await inDom(
    <Pins record={round9} sheet={head} moment={BP_DONE} pins={pinsAt(round9, head.id, BP_DONE)} scale={1} openedPart={null} picked={null} />,
    (c) => {
      numbers = [...c.querySelectorAll<HTMLElement>("[data-pin]")].map((el) => el.dataset.pin ?? "");
    },
  );
  assert.deepEqual(numbers, ["1", "2", "3", "4"]);
});

test("MagnumSheetPins: no pin is drawn at the start, and the title block is empty there", async () => {
  const head = sheet(round9, "head");
  const start: Moment = { revision: 2, column: { kind: "start" }, reached: 0 };
  assert.deepEqual(pinsAt(round9, head.id, start), []);
  assert.deepEqual(titleBlock(round9, head.id, start), []);
  let balloons = -1;
  await inDom(
    <Pins record={round9} sheet={head} moment={start} pins={pinsAt(round9, head.id, start)} scale={1} openedPart={null} picked={null} />,
    (c) => {
      balloons = c.querySelectorAll("[data-pin]").length;
    },
  );
  assert.equal(balloons, 0);
});

test("MagnumSheetPins: a large pin is 34 px, and 22 px under 0.8 of the sheet; a small pin is 22 px", async () => {
  const head = sheet(round9, "head");
  const pins = pinsAt(round9, head.id, BP_DONE);
  // sizeOf gives the size class of a balloon, by its number, when the sheet is drawn at a scale. Pin 2 is large, and pin 1 small.
  const sizeOf = async (number: number, scale: number): Promise<string> => {
    let classes = "";
    await inDom(
      <Pins record={round9} sheet={head} moment={BP_DONE} pins={pins} scale={scale} openedPart={null} picked={null} />,
      (c) => {
        classes = c.querySelector(`[data-pin="${number}"]`)?.getAttribute("class") ?? "";
      },
    );
    return classes;
  };
  assert.match(await sizeOf(2, 1), /\bpin-large\b/);
  assert.match(await sizeOf(2, 0.8), /\bpin-large\b/);
  assert.match(await sizeOf(2, 0.79), /\bpin-small\b/);
  assert.match(await sizeOf(2, 0.5), /\bpin-small\b/);
  assert.match(await sizeOf(1, 1), /\bpin-small\b/);
  // The classes are the sizes: a large balloon is 34 px square and a small one 22 px, as the stylesheet draws them.
  assert.match(declarationsOf("pin-large"), /width:\s*34px;\s*height:\s*34px/);
  assert.match(declarationsOf("pin-small"), /width:\s*22px;\s*height:\s*22px/);
});

test("MagnumSheetPins: each balloon wears its look: no ruling, holds, fails, the judge could not tell, picked, and a quarter bright off the opened part", async () => {
  const head = sheet(round9, "head");
  // looksAt draws the head at a moment and gives each balloon's standing and classes, by its number.
  const looksAt = async (moment: Moment, picked: number | null) => {
    const looks = new Map<string, { standing: string | undefined; classes: string }>();
    await inDom(
      <Pins record={round9} sheet={head} moment={moment} pins={pinsAt(round9, head.id, moment)} scale={1} openedPart={null} picked={picked} />,
      (c) => {
        for (const el of c.querySelectorAll<HTMLElement>("[data-pin]")) {
          looks.set(el.dataset.pin ?? "", { standing: el.dataset.standing, classes: el.getAttribute("class") ?? "" });
        }
      },
    );
    return looks;
  };
  // Holds: pins 1 and 2 hold at the landing, and the balloon is gold with a tick.
  const done = await looksAt(BP_DONE, null);
  assert.equal(done.get("2")?.standing, "holds");
  assert.match(done.get("2")?.classes ?? "", /\bpin-holds\b/);
  // Fails: at the head's first batch pin 4's balloon is pewter and crossed.
  const pour = await looksAt(BP_POUR_DONE, null);
  assert.equal(pour.get("1")?.standing, "fails");
  assert.match(pour.get("1")?.classes ?? "", /\bpin-fails\b/);
  // No ruling yet: a brass outline.
  assert.equal(pour.get("2")?.standing, "none");
  assert.match(pour.get("2")?.classes ?? "", /\bpin-none\b/);
  // The judge could not tell: at the head's third batch, pin 1 was undetermined.
  const third = await looksAt({ revision: 2, column: { kind: "capture", ordinal: 9 }, reached: 10 }, null);
  assert.equal(third.get("2")?.standing, "undetermined");
  assert.match(third.get("2")?.classes ?? "", /\bpin-undetermined\b/);
  // Picked: the ring is on the picked pin alone.
  const picked = await looksAt(BP_DONE, 3);
  assert.match(picked.get("3")?.classes ?? "", /\bpin-picked\b/);
  assert.doesNotMatch(picked.get("2")?.classes ?? "", /\bpin-picked\b/);
  // Off the opened part: while the planet's orbit is opened, its surface's pins are a quarter as bright.
  const world = sheet(planet, "world");
  let dimmed: { orbit: string; surface: string } = { orbit: "", surface: "" };
  await inDom(
    <Pins record={planet} sheet={world} moment={PLANET_MID} pins={pinsAt(planet, world.id, PLANET_MID)} scale={1} openedPart="cf-planet-orbit" picked={null} />,
    (c) => {
      dimmed = {
        orbit: c.querySelector('[data-pin="1"]')?.getAttribute("class") ?? "",
        surface: c.querySelector('[data-pin="3"]')?.getAttribute("class") ?? "",
      };
    },
  );
  assert.doesNotMatch(dimmed.orbit, /\bpin-dim\b/);
  assert.match(dimmed.surface, /\bpin-dim\b/);
});

test("MagnumSheetPins: a pin shows no verdict later than where the work has reached, and none on a sheet nothing captures", () => {
  const head = sheet(round9, "head");
  const standingOf = (moment: Moment, number: number) => pinsAt(round9, head.id, moment)[number - 1].standing.kind;
  // Pin 4 failed at the head's first batch and holds by the landing. Where the work has reached only its first batch, the
  // balloon shows the failure, and not the holding that came after it.
  assert.equal(standingOf({ revision: 2, column: { kind: "goal" }, reached: 7 }, 1), "fails");
  // Pin 1 was judged at the head's third batch, after the work reached 7: a moment at the goal shows no verdict from it.
  assert.equal(standingOf({ revision: 2, column: { kind: "goal" }, reached: 7 }, 2), "none");
  // A column before the third batch shows no verdict from it either, even though the work has reached the landing.
  assert.equal(standingOf({ revision: 2, column: { kind: "capture", ordinal: 8 }, reached: 10 }, 2), "none");
  // A pin on a sheet nothing captures never shows a verdict, though the record holds one for it.
  const phone = sheet(round9, "phone");
  assert.deepEqual(
    pinsAt(round9, phone.id, BP_PHONE).map((d) => d.standing.kind),
    ["cannotJudge"],
  );
});

test("MagnumSheetPins: the title block says each pin's line, and a large pin's seen words and moved where a revision moved it", () => {
  const head = sheet(round9, "head");
  const lines = titleBlock(round9, head.id, BP_DONE);
  // Pin 1 is large, has been seen on its own host and on another, and moved at revision 2.
  assert.equal(lineOf(lines, 2), "on its own host and on another · moved");
  // Pin 4 failed at the head's first batch, and its line says so.
  assert.equal(lineOf(lines, 1), "failed at its first batch, Dec 5");
  // Before revision 2 pin 1 is not yet drawn, so no line says moved.
  assert.equal(
    titleBlock(round9, head.id, { ...BP_DONE, revision: 1 }).some((l) => l.text.includes("moved")),
    false,
  );
  // The planet's large pins say their seen words, and its belt, moved at revision 2, says moved.
  const world = sheet(planet, "world");
  const worldLines = titleBlock(planet, world.id, PLANET_MID);
  assert.equal(lineOf(worldLines, 1), "about 9 years of each 25");
  assert.equal(lineOf(worldLines, 2), "by the sim’s stability check");
  assert.equal(lineOf(worldLines, 3), "moved");
  // A pin nothing captures says what stops it being judged.
  assert.deepEqual(titleBlock(round9, sheet(round9, "phone").id, BP_PHONE), [
    { pins: [1], text: "can't be judged: nothing captures this phone screen yet" },
  ]);
});

test("MagnumSheetPins: a line two or more pins share is said once over them, as All, Both, or the pins' numbers", () => {
  const head = sheet(round9, "head");
  // Every pin of the head holds since the landing: All of them, said once.
  assert.deepEqual(titleBlock(round9, head.id, BP_DONE)[0], { pins: [1, 2, 3, 4], text: "All since ④ landed, Dec 5" });
  // Every pin of the head is to be judged at the next batch: All, said once, and the failed pin keeps its own line.
  assert.deepEqual(titleBlock(round9, head.id, BP_POUR_DONE)[0], {
    pins: [1, 2, 3, 4],
    text: "All judged at the next batch of ④ The head",
  });
  // At an earlier column pins 3 and 4 are first judged at the landing, and pin 1 at the third batch: those two share a line.
  assert.deepEqual(titleBlock(round9, head.id, OV_OPEN)[0], {
    pins: [3, 4],
    text: "Pins 3, 4 first judged at ④ landed, Dec 5",
  });
  // The planet's orbit pins hold since its landing, and its surface pins are judged at the surface's next batch.
  const world = sheet(planet, "world");
  assert.deepEqual(titleBlock(planet, world.id, PLANET_MID).slice(0, 2), [
    { pins: [1, 2], text: "Pins 1, 2 since ② landed, Dec 4" },
    { pins: [3, 4], text: "Pins 3, 4 judged at the next batch of ③ Surface" },
  ]);
});

test("MagnumSheetPins: a pin's tip gives its words, its line in the title block, and its requirement of its part", () => {
  const head = sheet(round9, "head");
  const drawn = pinsAt(round9, head.id, BP_DONE);
  assert.equal(
    pinTip(round9, head.id, BP_DONE, drawn[1]),
    "Its own machine’s cpu, memory, disk and net · since ④ landed, Dec 5 · R1 of The head shows machine and account",
  );
});

test("MagnumSheetPins: a region's tip gives each epic that changes it, with the day it landed, built so far, or to come", () => {
  const head = sheet(round9, "head");
  const context = drawnRegion(head, "title.context", { kind: "goes", tag: "moves into the account band" });
  assert.equal(regionTip(round9, context, BP_DONE), "④ The head shows machine and account: landed Dec 5");
  // Before the landing, its change is built so far, in a batch: the third batch, which passed on Dec 5.
  const built: Moment = { revision: 2, column: { kind: "capture", ordinal: 9 }, reached: 9 };
  assert.equal(regionTip(round9, context, built), "④ The head shows machine and account: built so far, in a batch");
  // Before its batch, the change is to come.
  const toCome: Moment = { revision: 2, column: { kind: "capture", ordinal: 8 }, reached: 8 };
  assert.equal(regionTip(round9, context, toCome), "④ The head shows machine and account: to come");
  // A region two epics change gives both, in the order the region names them.
  const take = sheet(hostsPush, "take");
  const protocol = drawnRegion(take, "protocol", { kind: "twoParts", parts: [hostsPush.parts[2], hostsPush.parts[3]] });
  assert.equal(
    regionTip(hostsPush, protocol, BP_DONE),
    "③ Pane calls go through the host’s inbox: landed Dec 1 · ④ Engine work runs through the host’s inbox: landed Dec 1",
  );
});

test("MagnumSheetPins: a pin on a region drawn from text stands on the anchor its drawing gives it", async () => {
  const take = sheet(hostsPush, "take");
  const pins = pinsAt(hostsPush, take.id, BP_DONE);
  assert.equal(pins.length, 1);
  const anchors = new Map([["work.step", { x: 40, y: 120 }]]);
  let placed: { left: string; top: string } = { left: "", top: "" };
  await inDom(
    <Pins record={hostsPush} sheet={take} moment={BP_DONE} pins={pins} scale={2} openedPart={null} picked={null} anchors={anchors} />,
    (c) => {
      const pin = c.querySelector<HTMLElement>('[data-pin="1"]');
      placed = { left: pin?.style.left ?? "", top: pin?.style.top ?? "" };
    },
  );
  assert.equal(placed.left, "80px");
  assert.equal(placed.top, "240px");
});

test("MagnumSheetPins: the title block says what won't be built, and what two parts changed, with The release merged them where it did", async () => {
  const phone = sheet(round9, "phone");
  const machine = drawnRegion(phone, "machine", {
    kind: "unchecked",
    why: "the machine’s meters. The phone keeps them hidden, as today.",
    check: "unchecked: nothing captures a phone screen yet",
  });
  let unchecked = "";
  await inDom(<TitleBlock record={round9} sheet={phone} regions={[machine]} moment={BP_PHONE} />, (c) => {
    unchecked = c.querySelector<HTMLElement>('[data-region="machine"]')?.textContent ?? "";
  });
  assert.match(unchecked, /^Won't be built.*unchecked: nothing captures a phone screen yet$/);

  const head = sheet(round9, "head");
  const price = drawnRegion(head, "account.price", {
    kind: "wontBuild",
    why: "list price, anywhere",
    check: "checked: the words are in no captured state",
  });
  let checked = "";
  await inDom(<TitleBlock record={round9} sheet={head} regions={[price]} moment={BP_DONE} />, (c) => {
    checked = c.querySelector<HTMLElement>('[data-region="account.price"]')?.textContent ?? "";
  });
  assert.equal(checked, "Won't be builtlist price, anywherechecked: the words are in no captured state");

  // The accounts page's band and pin were changed in turn by two epics, which the release did not merge.
  const accounts = sheet(round9, "accounts");
  const band = drawnRegion(accounts, "page.account.1.pin", {
    kind: "twoParts",
    parts: [round9.parts[1], round9.parts[3]],
  });
  let notMerged = "";
  await inDom(<TitleBlock record={round9} sheet={accounts} regions={[band]} moment={BP_DONE} />, (c) => {
    notMerged = c.querySelector<HTMLElement>('[data-region="page.account.1.pin"]')?.textContent ?? "";
  });
  assert.equal(notMerged, "Changed in turnThe inbox band and accounts page, then The head shows machine and account.");

  // The hosts' protocol was changed in turn by two epics, and the release merged them.
  const take = sheet(hostsPush, "take");
  const protocol = drawnRegion(take, "protocol", { kind: "twoParts", parts: [hostsPush.parts[2], hostsPush.parts[3]] });
  let merged = "";
  await inDom(<TitleBlock record={hostsPush} sheet={take} regions={[protocol]} moment={BP_DONE} />, (c) => {
    merged = c.querySelector<HTMLElement>('[data-region="protocol"]')?.textContent ?? "";
  });
  assert.equal(
    merged,
    "Changed in turnPane calls go through the host’s inbox, then Engine work runs through the host’s inbox. The release merged them.",
  );
});

test("MagnumSheetPins: the title block sets each pin's words large at 16 px bold and small at 13 px, with its line under them", async () => {
  const head = sheet(round9, "head");
  let words = { large: "", largeClass: "", small: "", smallClass: "", shared: "", line: "" };
  await inDom(<TitleBlock record={round9} sheet={head} regions={[]} moment={BP_DONE} />, (c) => {
    const large = c.querySelector<HTMLElement>('[data-pin="2"] strong');
    const small = c.querySelector<HTMLElement>('[data-pin="1"] strong');
    words = {
      large: large?.textContent ?? "",
      largeClass: large?.getAttribute("class") ?? "",
      small: small?.textContent ?? "",
      smallClass: small?.getAttribute("class") ?? "",
      shared: c.querySelector(".tb-shared")?.textContent ?? "",
      line: c.querySelector('[data-pin="2"] em')?.textContent ?? "",
    };
  });
  assert.equal(words.large, "Its own machine’s cpu, memory, disk and net");
  assert.equal(words.largeClass, "tb-large");
  assert.equal(words.small, "A host that can’t be read shows its name and no meters, never 0%");
  assert.equal(words.smallClass, "tb-small");
  assert.equal(words.shared, "All since ④ landed, Dec 5");
  assert.equal(words.line, "on its own host and on another · moved");
  // The classes are the sizes: 16 px bold for a large pin's words, and 13 px for a small pin's.
  assert.match(declarationsOf("tb-large"), /font-size:\s*16px;\s*font-weight:\s*700/);
  assert.match(declarationsOf("tb-small"), /font-size:\s*13px/);
});
