import assert from "node:assert/strict";
import { test } from "node:test";

import { render } from "preact";

import type { BlueprintRecord, Sheet } from "../../gen/orrery/v1/blueprint_pb";
import { blueprintRecordOf } from "../../fixtures/magnum";
import { assertNone, installTestDom, removeTestDom } from "../../testdom";
import type { DrawnPin, Moment, RegionState } from "./model";
import { Regions, type RegionsProps } from "./regions";
import { regionsAt } from "./regionstate";

// at is a capture's moment with the work reached as far as reached; goal is the goal with the work reached as far as reached.
const at = (ordinal: number, reached: number, revision = 1): Moment => ({
  revision,
  column: { kind: "capture", ordinal },
  reached,
});
const goal = (reached: number, revision = 1): Moment => ({ revision, column: { kind: "goal" }, reached });

// sheetOf is the sheet of a record with id, which the record must hold.
function sheetOf(record: BlueprintRecord, id: string): Sheet {
  const sheet = record.sheets.find((s) => s.id === id);
  if (sheet === undefined) {
    throw new Error(`${record.design} has no sheet ${id}`);
  }
  return sheet;
}

// propsOf is what a sheet of a design's record is drawn from at a moment: every pin the record puts on the sheet, with no ruling
// yet, and a title line for each that says its words.
function propsOf(design: string, sheetId: string, moment: Moment, roomWidth = 864): RegionsProps {
  return propsOfRecord(blueprintRecordOf(design), sheetId, moment, roomWidth);
}

// propsOfRecord is propsOf for a record the test has built.
function propsOfRecord(record: BlueprintRecord, sheetId: string, moment: Moment, roomWidth = 864): RegionsProps {
  const sheet = sheetOf(record, sheetId);
  const pins: DrawnPin[] = record.pins
    .filter((pin) => pin.sheet === sheetId)
    .map((pin): DrawnPin => ({ pin, standing: { kind: "none" } }));
  const title = pins.map(({ pin }) => ({ pins: [pin.number], text: pin.words }));
  return { record, sheet, moment, roomWidth, pins, title };
}

// stateOf is the state a region is drawn in at the moment of props, or undefined where it is not drawn.
function stateOf(props: RegionsProps, key: string): RegionState | undefined {
  return regionsAt(props.record, props.sheet.id, props.moment).find((region) => region.key === key)?.state;
}

// textOf is the text a region of a sheet draws, as the revision the moment shows gives it.
function textOf(props: RegionsProps, key: string): string {
  const region = regionsAt(props.record, props.sheet.id, props.moment).find((drawn) => drawn.key === key);
  assert.ok(region !== undefined, `the region ${key} is not drawn`);
  return region.region.text;
}

// drawnInto draws props into a fresh DOM, runs check with the container it draws into, then removes the DOM. The DOM is drawn
// synchronously, and the drawings start no timer, so no clock is mocked.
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

// must is the first element under root that matches selector, which must be drawn.
function must(root: ParentNode, selector: string): HTMLElement {
  const found = root.querySelector<HTMLElement>(selector);
  assert.ok(found !== null, `nothing is drawn for ${selector}`);
  return found;
}

// laneX is the x of a lane's line in the sheet's units, as the call sheet draws it.
function laneX(container: HTMLElement, lane: number): number {
  return Number.parseFloat(must(container, `.bp-lane-line[data-lane="${lane}"]`).style.left);
}

// pathNumber reads the first number of path data that starts with the command, from its M or its L, as the call sheet writes it.
function pathNumber(d: string | null, command: "M" | "L"): number {
  const match = new RegExp(`${command}(-?[\\d.]+) `).exec(d ?? "");
  assert.ok(match !== null, `the path ${d} has no ${command} point`);
  return Number(match[1]);
}

test("MagnumSheetKinds: a conversation draws one turn for each region, with who speaks above what is said", async () => {
  const props = propsOf("cf-planet", "ask", goal(10));
  await drawnInto(props, (container) => {
    assert.equal(container.querySelectorAll(".bp-turn").length, regionsAt(props.record, "ask", props.moment).length);
    const captain = must(container, '[data-key="q1"]');
    assert.equal(captain.querySelector(".bp-who")?.textContent, "Captain");
    assert.equal(captain.querySelector(".bp-said")?.textContent, textOf(props, "q1"), "a turn does not say what is said");
    const bosun = must(container, '[data-key="a1"]');
    assert.equal(bosun.querySelector(".bp-who")?.textContent, "Bosun");
    assert.ok(bosun.querySelector("p.bp-said") !== null, "a person's turn is not drawn as a paragraph");
  });
});

test("MagnumSheetKinds: an answer that goes is struck with its tag, and one that comes is chalk until its part lands", async () => {
  const goes = propsOf("cf-planet", "ask", at(7, 7));
  await drawnInto(goes, (container) => {
    const old = must(container, '[data-key="old"]');
    assert.ok(old.classList.contains("bp-goes"), "an answer that goes is not dotted and struck");
    assert.equal(old.querySelector(".bp-tag")?.textContent, "goes", "an answer that goes does not say where it goes");
    const chalk = must(container, '[data-key="a1"]');
    assert.ok(chalk.classList.contains("bp-goal"), "an answer the goal adds is not chalk");
    assertNone(chalk.querySelector("[data-part]"), "a chalk answer wears a part's tab");
  });

  const toCome = propsOf("cf-planet", "ask", at(8, 7));
  assert.equal(stateOf(toCome, "old"), undefined, "an answer that goes is drawn once its part has removed it");
  await drawnInto(toCome, (container) => {
    const el = must(container, '[data-key="a1"]');
    assert.ok(el.classList.contains("bp-to-come"), "an answer whose part is still to come is not drawn as to come");
    const tab = must(el, '[data-part="4"]');
    assert.ok(tab.classList.contains("bp-tab-plan"), "an answer to come has a filled tab, not an outlined one");
  });

  const landed = propsOf("cf-planet", "ask", goal(10));
  await drawnInto(landed, (container) => {
    const el = must(container, '[data-key="a1"]');
    assert.ok(el.classList.contains("bp-landed"), "an answer whose part has landed is not in its colour");
    assert.equal(must(el, '[data-part="4"]').textContent, "4");
  });
});

test("MagnumSheetKinds: a tool a conversation reads is a mono line, and a person's words are not", async () => {
  const props = propsOf("cf-planet", "ask", goal(10));
  await drawnInto(props, (container) => {
    const tool = must(container, '[data-key="t1"]');
    assert.ok(tool.classList.contains("bp-tool"), "a tool the conversation reads is not a mono line");
    assert.equal(tool.querySelector("code.bp-said")?.textContent, "bodies");
    assert.equal(tool.querySelector(".bp-who")?.textContent, "reads");
    const person = must(container, '[data-key="a2"]');
    assertNone(person.querySelector("code"), "a person's words are drawn as a mono line");
    assert.ok(!person.classList.contains("bp-tool"), "a person's turn is drawn as a tool's");
  });
});

test("MagnumSheetKinds: a turn that won't be built says so, with why and how it is checked", async () => {
  const props = propsOf("cf-planet", "ask", goal(10));
  const state = stateOf(props, "w1");
  assert.ok(state?.kind === "wontBuild", "the turn is not a region that won't be built");
  await drawnInto(props, (container) => {
    const el = must(container, '[data-key="w1"]');
    assert.ok(el.classList.contains("bp-wont"), "a turn that won't be built is not red-hatched");
    assert.match(el.textContent ?? "", /WON'T BE BUILT/);
    assert.equal(el.querySelector(".bp-why")?.textContent, state.why, "why the turn won't be built is missing");
    assert.equal(el.querySelector(".bp-check")?.textContent, state.check, "how the turn is checked is missing");
  });
});

test("MagnumSheetKinds: a call is an arrow from the lane it starts in to the lane it ends in, with its part's number at its tail", async () => {
  const props = propsOf("host-capacity", "grant", goal(10));
  await drawnInto(props, (container) => {
    const call = must(container, '[data-key="cost"]');
    assert.equal(call.dataset.from, "1");
    assert.equal(call.dataset.to, "2");
    const left = Number.parseFloat(call.style.left);
    const shaft = must(call, ".bp-shaft").getAttribute("d");
    const head = must(call, ".bp-head").getAttribute("d");
    const localTail = pathNumber(shaft, "M");
    const tail = left + localTail;
    const tip = left + pathNumber(head, "L");
    assert.ok(Math.abs(tail - laneX(container, 1)) < 1e-6, "the arrow does not start on the lane it starts in");
    assert.ok(Math.abs(tip - laneX(container, 2)) < 1e-6, "the arrow does not end on the lane it ends in");

    const tab = must(call, '.bp-call-tail [data-part="2"]');
    assert.equal(tab.textContent, "2", "the call's part is not numbered at its tail");
    const tabWrap = must(call, ".bp-call-tail");
    assert.ok(Number.parseFloat(tabWrap.style.left) < localTail, "the part's number is not beyond the tail of the arrow");
  });
});

test("MagnumSheetKinds: a call that goes is dotted with its tag, and a call that comes is chalk until its part is built", async () => {
  const props = propsOf("host-capacity", "grant", at(4, 3));
  await drawnInto(props, (container) => {
    const goes = must(container, '[data-key="old.cap"]');
    assert.ok(goes.classList.contains("bp-goes"), "a call that goes is not dotted");
    assert.equal(goes.querySelector(".bp-tag")?.textContent, "goes");
    assert.ok(must(container, '[data-key="read"]').classList.contains("bp-goal"), "a call the goal adds is not chalk");
    const comes = must(container, '[data-key="ask"]');
    assert.ok(comes.classList.contains("bp-to-come"), "a call whose part is still to come is not drawn as to come");
    assert.ok(must(comes, '[data-part="2"]').classList.contains("bp-tab-plan"), "the part to come has no outlined tab");
  });

  const built = propsOf("host-capacity", "grant", at(5, 5));
  await drawnInto(built, (container) => {
    assert.ok(must(container, '[data-key="read"]').classList.contains("bp-building"), "a call being built is not a wash");
  });
});

test("MagnumSheetKinds: a call whose two parts have built is striped in both colours, with both numbers at its tail", async () => {
  const props = propsOf("hosts-push", "calls", goal(10));
  assert.ok(stateOf(props, "result")?.kind === "twoParts", "the result is not changed by two parts");
  await drawnInto(props, (container) => {
    const result = must(container, '[data-key="result"]');
    assert.ok(result.classList.contains("bp-two-parts"), "a call two parts changed is not striped");
    assert.equal(result.dataset.parts, "2 4", "a call two parts changed does not name both numbers");
    assert.ok(result.querySelector(".bp-stripe") !== null, "a call two parts changed has no second colour");
    assert.match(result.getAttribute("style") ?? "", /--t2:/);
    assert.equal(result.querySelectorAll(".bp-tabs [data-part]").length, 2, "both parts' numbers are not at the tail");
  });
});

test("MagnumSheetKinds: a call that won't be built is red, and says why and how it is checked", async () => {
  const props = propsOf("sc-link", "link", goal(6));
  const state = stateOf(props, "mail");
  assert.ok(state?.kind === "wontBuild", "the mail call is not a region that won't be built");
  await drawnInto(props, (container) => {
    const el = must(container, '[data-key="mail"]');
    assert.ok(el.classList.contains("bp-wont"), "a call that won't be built is not red");
    assert.match(el.textContent ?? "", /WON'T BE BUILT/);
    assert.equal(el.querySelector(".bp-why")?.textContent, state.why);
    assert.equal(el.querySelector(".bp-check")?.textContent, state.check);
  });
});

test("MagnumSheetKinds: a link's confirmation is built as its part is built, and the call it replaces goes", async () => {
  const props = propsOf("sc-link", "link", at(4, 4));
  await drawnInto(props, (container) => {
    assert.ok(must(container, '[data-key="ask"]').classList.contains("bp-building"), "the confirmation is not being built");
    const goes = must(container, '[data-key="set"]');
    assert.ok(goes.classList.contains("bp-goes"), "the call that goes is not dotted");
    assert.equal(goes.querySelector(".bp-tag")?.textContent, "goes");
    assert.ok(must(container, '[data-key="set2"]').classList.contains("bp-goal"), "the call the goal adds is not chalk");
  });
});

test("MagnumSheetKinds: a fault draws each region as a beat in its lane, at its step and across its span", async () => {
  const props = propsOf("host-capacity", "burst", goal(6));
  await drawnInto(props, (container) => {
    const one = must(container, '[data-key="adm.1"]');
    const two = must(container, '[data-key="adm.2"]');
    assert.equal(two.dataset.lane, "3");
    assert.equal(two.dataset.step, "1");
    assert.equal(two.dataset.span, "2");
    assert.equal(
      Number.parseFloat(two.style.top),
      Number.parseFloat(must(container, '.bp-beat-lane[data-lane="3"]').style.top),
      "a beat is not drawn in its lane",
    );
    const stepWidth = Number.parseFloat(one.style.width) + 6;
    assert.ok(Math.abs(Number.parseFloat(two.style.left) - Number.parseFloat(one.style.left) - stepWidth) < 1e-6, "a beat is not at its step");
    assert.ok(Math.abs(Number.parseFloat(two.style.width) + 6 - 2 * stepWidth) < 1e-6, "a beat does not span its steps");
  });
});

test("MagnumSheetKinds: a fault's own lane is white, its name and its beats, and the other lanes are not", async () => {
  const props = propsOf("host-capacity", "burst", at(4, 3));
  await drawnInto(props, (container) => {
    const head = must(container, '.bp-beat-lane[data-lane="0"]');
    assert.ok(head.classList.contains("bp-fault-lane"), "the fault's lane is not white");
    assert.equal(head.textContent, "The fault");
    assert.ok(must(container, '[data-key="f.burst"]').classList.contains("bp-fault-beat"), "the fault's beat is not white");
    assertNone(
      container.querySelector('.bp-beat-lane[data-lane="2"].bp-fault-lane'),
      "a lane that is not the fault's is drawn white",
    );
    const waiting = must(container, '[data-key="ask.wait"]');
    assert.equal(waiting.dataset.lane, "2", "the beat that is not the fault's is not in its lane");
    assert.ok(!waiting.classList.contains("bp-fault-beat"), "a beat that is not the fault's is drawn white");
  });
});

test("MagnumSheetKinds: a quiet host's beats end where its parts land, and the frozen step goes", async () => {
  const props = propsOf("hosts-push", "quiet", goal(10));
  await drawnInto(props, (container) => {
    assertNone(container.querySelector('[data-key="rest.frozen"]'), "a beat that goes is drawn after its part has removed it");
    const resume = must(container, '[data-key="step.resume"]');
    assert.equal(resume.dataset.lane, "3");
    assert.ok(resume.classList.contains("bp-landed"), "a beat whose part has landed is not in its colour");
  });
});

test("MagnumSheetKinds: a world draws each region's outlines from the record, and its name and line on a leader beside it", async () => {
  const props = propsOf("cf-planet", "world", goal(10, 2));
  const shape = regionsAt(props.record, "world", props.moment).find((drawn) => drawn.key === "orbit")?.region.shape;
  assert.ok(shape !== undefined, "the orbit has no shape in the record");
  await drawnInto(props, (container) => {
    const ellipse = must(container, '[data-key="orbit"] ellipse');
    assert.equal(ellipse.getAttribute("cx"), "171.1", "the orbit is not drawn from the record's outline");
    assert.equal(ellipse.getAttribute("ry"), "103.2");
    assert.ok(must(container, '[data-key="crossing"] path.bp-outline-thick') !== null, "a thick outline is not drawn thick");

    const label = must(container, '[data-label="orbit"]');
    assert.equal(label.querySelector(".bp-world-name")?.textContent, shape.name, "the name is not beside the shape");
    assert.equal(label.querySelector(".bp-world-line")?.textContent, shape.line, "the line is not beside the shape");
    assert.equal(label.style.left, `${shape.label?.x}px`, "the label does not stand at its point");
    assert.ok(must(container, '[data-key="belt"] path.bp-outline-wlead') !== null, "the belt's name has no leader");
  });
});

test("MagnumSheetKinds: a world's outline stands until a part makes it, then is filled in the part's colour", async () => {
  const chalk = propsOf("cf-planet", "world", at(2, 2, 2));
  await drawnInto(chalk, (container) => {
    assert.ok(must(container, '[data-key="orbit"]').classList.contains("bp-goal"), "an outline the goal adds is not chalk");
  });

  const toCome = propsOf("cf-planet", "world", at(3, 2, 2));
  await drawnInto(toCome, (container) => {
    const shape = must(container, '[data-key="orbit"]');
    assert.ok(shape.classList.contains("bp-to-come"), "an outline whose part is still to come is not drawn as to come");
    assert.ok(must(container, '[data-label="orbit"] [data-part="2"]').classList.contains("bp-tab-plan"));
  });

  const building = propsOf("cf-planet", "world", at(3, 3, 2));
  await drawnInto(building, (container) => {
    assert.ok(must(container, '[data-key="orbit"]').classList.contains("bp-building"), "a part being built is not a wash");
  });

  const landed = propsOf("cf-planet", "world", goal(10, 2));
  await drawnInto(landed, (container) => {
    const shape = must(container, '[data-key="orbit"]');
    assert.ok(shape.classList.contains("bp-landed"), "a part that has landed is not filled in its colour");
    assert.match(shape.getAttribute("style") ?? "", /--o-blueprint-pigment-2/, "the outline is not in the part's colour");
  });
});

test("MagnumSheetKinds: a world draws only the attributes its outline element allows, and refuses an element it does not draw", async () => {
  const record = blueprintRecordOf("cf-planet");
  const revised = (outline: (element: string, attributes: Record<string, string>) => [string, Record<string, string>]) => ({
    ...record,
    sheets: record.sheets.map((sheet) =>
      sheet.id !== "world"
        ? sheet
        : {
            ...sheet,
            revisions: sheet.revisions.map((revision) => ({
              ...revision,
              regions: revision.regions.map((region) => {
                if (region.key !== "disc" || region.shape === undefined) {
                  return region;
                }
                const [element, attributes] = outline(
                  region.shape.outlines[0].element,
                  region.shape.outlines[0].attributes,
                );
                return {
                  ...region,
                  shape: {
                    ...region.shape,
                    outlines: [{ ...region.shape.outlines[0], element, attributes }],
                  },
                };
              }),
            })),
          },
    ),
  });

  const smuggled = revised((element, attributes) => [
    element,
    { ...attributes, onload: "alert(1)", style: "fill:red", tabindex: "0" },
  ]);
  await drawnInto(propsOfRecord(smuggled, "world", goal(10, 2)), (container) => {
    const circle = must(container, '[data-key="disc"] circle');
    assert.equal(circle.getAttribute("cx"), "630", "an allowed attribute is not drawn");
    for (const name of ["onload", "style", "tabindex"]) {
      assert.equal(circle.hasAttribute(name), false, `the outline draws its ${name} attribute`);
    }
  });

  const unknown = revised((_element, attributes) => ["script", attributes]);
  const window = installTestDom();
  const container = document.createElement("div");
  document.body.append(container);
  try {
    assert.throws(
      () => render(<Regions {...propsOfRecord(unknown, "world", goal(10, 2))} />, container),
      /which a world does not draw/,
      "an outline of an element a world does not draw is drawn",
    );
  } finally {
    render(null, container);
    container.remove();
    await removeTestDom(window);
  }
});
