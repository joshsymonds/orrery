import assert from "node:assert/strict";
import { type TestContext, test } from "node:test";

import { createClient } from "@connectrpc/connect";
import type { JSX } from "preact";
import { render } from "preact";
import { useState } from "preact/hooks";
import { act } from "preact/test-utils";

import { blueprintRecordOf } from "../../fixtures/magnum";
import { createFixtureTransport } from "../../fixtures/transport";
import type { BlueprintRecord } from "../../gen/orrery/v1/blueprint_pb";
import { Blueprints } from "../../gen/orrery/v1/blueprints_pb";
import { mockTimers } from "../../testclock";
import { assertNone, installTestDom, removeTestDom } from "../../testdom";
import { turn, until } from "../../testwait";
import { type Layout, type ShellState, startShell } from "../state";
import type { Clock } from "./arriving";
import type { OfferClient } from "./blocked";
import type { FormingClient } from "./forming";
import type { SheetHeadClient } from "./head";
import { DesignSheets } from "./sheets";

// Forming (INTERACTIONS 14.8) is drawn over round 9's blueprint record, from the fixture transport. The head sheet stands at its goal,
// with pin 1 on its machine's net, which moved at revision 2. The tests press pins, type into the note, send through Blueprints.Comment
// and read the shell's state the page writes. Every wipe runs on a fake clock the test moves itself: no real timer is set.

// The conversation the design's words go to: its id, and the code the note's Send names. The head's balloons are numbered from 1 in
// reading order, so balloon 1 wears the words of record pin 4, machine.host; the record's own number is what Blueprints.Comment takes.
const conversation = { id: "conv-round9", code: "Sulphur" };
const round9 = blueprintRecordOf("accounts-round9");

// CommentRequest is one request Blueprints.Comment was asked with, as the note sends it.
type CommentRequest = Parameters<FormingClient["comment"]>[0];

// FakeClock is a clock the test moves: its time changes only by advance, and each step runs when its time comes, in order. pending
// counts the steps not yet run and not cancelled, so a test can see that no timer is left running.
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

  pending(): number {
    return this.steps.filter((step) => step.live).length;
  }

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

// Harness is the shell's part the sheets form with: it keeps the shell's state, and logs each state it is given, so a test reads the
// state the page left.
interface HarnessProps {
  record: BlueprintRecord;
  layout: Layout;
  reduced: boolean;
  clock: Clock;
  blueprints: SheetHeadClient & FormingClient & OfferClient;
  log: ShellState[];
}

function Harness({ record, layout, reduced, clock, blueprints, log }: HarnessProps): JSX.Element {
  const [shell, setShell] = useState<ShellState>(startShell);
  return (
    <DesignSheets
      record={record}
      looked={{}}
      roomWidth={640}
      blueprints={blueprints}
      forming={{
        layout,
        conversation,
        shell,
        onShell: (next) => {
          log.push(next);
          setShell(next);
        },
        blueprints,
        clock,
        reduced,
      }}
    />
  );
}

// RigOptions are how a rig draws the design: the layout the sheets are shown in, whether motion is reduced, and the record it starts with.
interface RigOptions {
  layout: Layout;
  reduced?: boolean;
  record: BlueprintRecord;
}

// Rig is the page a test drives: its container, its clock, the shell's state as the page last left it, the comments sent, and what the
// test does to the page: give it a record, or move its clock on.
interface Rig {
  readonly clock: FakeClock;
  readonly container: HTMLElement;
  readonly comments: CommentRequest[];
  shell(): ShellState;
  show(record: BlueprintRecord): Promise<void>;
  advance(ms: number): Promise<void>;
}

// withRig draws the design into a fresh DOM, runs check with the rig, then removes the DOM.
async function withRig(t: TestContext, options: RigOptions, check: (rig: Rig) => Promise<void>): Promise<void> {
  const window = installTestDom();
  const container = document.createElement("div");
  document.body.append(container);
  const client = createClient(Blueprints, createFixtureTransport().transport);
  const comments: CommentRequest[] = [];
  const blueprints: SheetHeadClient & FormingClient & OfferClient = {
    picture: (request, callOptions) => client.picture(request, callOptions),
    comment: (request, callOptions) => {
      comments.push(request);
      return client.comment(request, callOptions);
    },
    offer: (request, callOptions) => client.offer(request, callOptions),
  };
  const clock = new FakeClock();
  const log: ShellState[] = [];
  let record = options.record;
  // paint draws the design with the record it is given now, and the clock's time as it stands.
  const paint = (): void => {
    render(
      <Harness
        record={record}
        layout={options.layout}
        reduced={options.reduced ?? false}
        clock={clock}
        blueprints={blueprints}
        log={log}
      />,
      container,
    );
  };
  const rig: Rig = {
    clock,
    container,
    comments,
    shell: () => log.at(-1) ?? startShell,
    async show(next) {
      record = next;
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
    await act(paint);
    await check(rig);
  } finally {
    await act(() => {
      render(null, container);
    });
    container.remove();
    await removeTestDom(window);
  }
}

// settle lets the promise jobs and the I/O a call waits on run, under act, so the renders they cause are applied.
function settle(): Promise<void> {
  return act(() => turn());
}

// pinOf is the balloon a pin wears on the sheet, by the number on it.
function pinOf(container: HTMLElement, number: number): HTMLElement {
  const balloon = container.querySelector<HTMLElement>(`.pin[data-pin="${number}"]`);
  assert.ok(balloon, `the sheet draws no pin ${number}`);
  return balloon;
}

// press presses the pin wearing number.
async function press(rig: Rig, number: number): Promise<void> {
  await act(() => {
    pinOf(rig.container, number).dispatchEvent(new Event("click", { bubbles: true }));
  });
}

// noteOf is the note under the pin, or null where none is open.
function noteOf(container: HTMLElement): HTMLElement | null {
  return container.querySelector<HTMLElement>(".pin-note");
}

// boxOf is the note's box, which must be open.
function boxOf(container: HTMLElement): HTMLTextAreaElement {
  const box = container.querySelector<HTMLTextAreaElement>(".pin-note textarea");
  assert.ok(box, "no note is open with its box");
  return box;
}

// sendOf is the note's Send button, which must be open.
function sendOf(container: HTMLElement): HTMLButtonElement {
  const send = container.querySelector<HTMLButtonElement>(".pin-note-send");
  assert.ok(send, "no note is open with its Send");
  return send;
}

// typeWords sets the note's box to words, as typing does.
async function typeWords(container: HTMLElement, words: string): Promise<void> {
  await act(() => {
    const box = boxOf(container);
    box.value = words;
    box.dispatchEvent(new Event("input", { bubbles: true }));
  });
}

// pressKey presses a key in the note's box.
async function pressKey(container: HTMLElement, key: string): Promise<void> {
  await act(() => {
    boxOf(container).dispatchEvent(new KeyboardEvent("keydown", { key, bubbles: true }));
  });
}

// pressEscape presses Escape on the page, as a key anywhere reaches the page's own handlers.
async function pressEscape(): Promise<void> {
  await act(() => {
    document.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape" }));
  });
}

// customProperty reads a custom property from an element's inline style, or undefined where the style does not set it.
function customProperty(el: Element, name: string): string | undefined {
  const match = new RegExp(`${name}:\\s*([^;]+)`).exec(el.getAttribute("style") ?? "");
  return match?.[1].trim();
}

// firstRevisionOnly is the design as it stood before the head's second revision: the head holds revision 1 alone.
function firstRevisionOnly(record: BlueprintRecord): BlueprintRecord {
  return {
    ...record,
    sheets: record.sheets.map((sheet) => (sheet.id === "head" ? { ...sheet, revisions: sheet.revisions.slice(0, 1) } : sheet)),
  };
}

test("MagnumSheetForming: a press on a pin beside the field opens its note under it: ON PIN 1 with the pin's words, a box, Cancel, and Send to the conversation's code (bp-pin)", async (t) => {
  mockTimers(t, ["setTimeout"]);
  await withRig(t, { layout: "pane", record: round9 }, async (rig) => {
    assertNone(noteOf(rig.container), "a note is open before any press");
    await press(rig, 1);
    const note = noteOf(rig.container);
    assert.ok(note, "pressing pin 1 opens no note");
    const label = note.querySelector(".pin-note-label")?.textContent ?? "";
    assert.ok(label.includes("ON PIN 1"), `the note does not say ON PIN 1: ${label}`);
    assert.ok(label.includes("A host that can’t be read shows its name and no meters, never 0%"), `the note does not say the pin's words: ${label}`);
    assert.equal(boxOf(rig.container).tagName, "TEXTAREA", "the note has no box for his words");
    assert.equal(
      [...note.querySelectorAll("button")].map((b) => b.textContent).join("|"),
      "Cancel|Send to Sulphur",
      "the note's buttons are not Cancel and Send to the conversation's code",
    );
    assert.deepEqual(rig.shell().openings, ["note"], "the note is not on the shell's Esc stack");
  });
});

test("MagnumSheetForming: the note's Send is dim and cannot be pressed while the box is empty, and is lit once the box holds words", async (t) => {
  mockTimers(t, ["setTimeout"]);
  await withRig(t, { layout: "pane", record: round9 }, async (rig) => {
    await press(rig, 1);
    assert.equal(sendOf(rig.container).disabled, true, "Send can be pressed with an empty box");
    assert.ok(sendOf(rig.container).classList.contains("dim"), "Send is not dim while the box is empty");
    await typeWords(rig.container, "Say it");
    assert.equal(sendOf(rig.container).disabled, false, "Send is still disabled once the box holds words");
    assert.ok(!sendOf(rig.container).classList.contains("dim"), "Send is still dim once the box holds words");
  });
});

test("MagnumSheetForming: Enter sends the words through Blueprints.Comment, naming the design and the pin, and the note goes", async (t) => {
  mockTimers(t, ["setTimeout"]);
  await withRig(t, { layout: "pane", record: round9 }, async (rig) => {
    await press(rig, 1);
    await typeWords(rig.container, "Say it");
    await pressKey(rig.container, "Enter");
    assert.deepEqual(
      rig.comments,
      [{ design: "accounts-round9", pin: 4, words: "Say it" }],
      "Enter did not send the words through Blueprints.Comment",
    );
    await until(t.signal, () => noteOf(rig.container) === null, "the note goes once its words are stored", { step: settle });
  });
});

test("MagnumSheetForming: Escape cancels the note through the shell's Esc stack, and sends nothing", async (t) => {
  mockTimers(t, ["setTimeout"]);
  await withRig(t, { layout: "pane", record: round9 }, async (rig) => {
    await press(rig, 1);
    await typeWords(rig.container, "Not sent");
    await pressEscape();
    assertNone(noteOf(rig.container), "Escape did not cancel the note");
    assert.deepEqual(rig.shell().openings, [], "the note is still on the shell's Esc stack");
    assertNone(rig.container.querySelector(".pin-picked"), "the cancelled note's pin is still picked");
    assert.deepEqual(rig.comments, [], "a cancelled note sent its words");
  });
});

test("MagnumSheetForming: after acceptance, sending the note leaves the toast 'Sent to the planner, about pin 1.' with no Undo, and nothing is pushed on the undo stack", async (t) => {
  mockTimers(t, ["setTimeout"]);
  await withRig(t, { layout: "pane", record: round9 }, async (rig) => {
    await press(rig, 1);
    await typeWords(rig.container, "Say it");
    await pressKey(rig.container, "Enter");
    await until(t.signal, () => rig.comments.length === 1 && noteOf(rig.container) === null, "the note is sent", { step: settle });
    assert.deepEqual(rig.shell().toast, { text: "Sent to the planner, about pin 1.", undo: false }, "the toast is not the engine's");
    assert.deepEqual(rig.shell().undo, [], "the send was pushed on the undo stack");
  });
});

test("MagnumSheetForming: in work a press on a pin sets the About tag to that pin, and opens no note (work-pin)", async (t) => {
  mockTimers(t, ["setTimeout"]);
  await withRig(t, { layout: "work", record: round9 }, async (rig) => {
    await press(rig, 1);
    assertNone(noteOf(rig.container), "in work a press opened a note");
    assert.deepEqual(
      rig.shell().about,
      { conversation: "conv-round9", piece: { kind: "design", id: "accounts-round9" }, pin: 1 },
      "the About tag is not the pin in work",
    );
    assert.deepEqual(rig.shell().openings, [], "a note is on the shell's Esc stack in work");
    assert.ok(pinOf(rig.container, 1).classList.contains("pin-picked"), "the pin is not picked in work");
  });
});

test("MagnumSheetForming: beside the field a second press lets the pin go: its note closes and it is not picked", async (t) => {
  mockTimers(t, ["setTimeout"]);
  await withRig(t, { layout: "pane", record: round9 }, async (rig) => {
    await press(rig, 1);
    await press(rig, 1);
    assertNone(noteOf(rig.container), "the second press left the note open");
    assertNone(rig.container.querySelector(".pin-picked"), "the second press left the pin picked");
    assert.deepEqual(rig.shell().openings, [], "the note is still on the shell's Esc stack");
  });
});

test("MagnumSheetForming: in work a second press lets the pin go, and the About tag asks about the design itself", async (t) => {
  mockTimers(t, ["setTimeout"]);
  await withRig(t, { layout: "work", record: round9 }, async (rig) => {
    await press(rig, 1);
    await press(rig, 1);
    assert.equal(rig.shell().about?.pin, null, "the second press left the About tag on the pin");
    assertNone(rig.container.querySelector(".pin-picked"), "the second press left the pin picked");
  });
});

test("MagnumSheetForming: a revision arriving is drawn again from the left behind a bright rule over 900 ms, then REVISED and revision 2 of 2 appear, the tab says new, and the pin whose region moved says moved (bp-revise-mid, bp-revised)", async (t) => {
  mockTimers(t, ["setTimeout"]);
  await withRig(t, { layout: "pane", record: firstRevisionOnly(round9) }, async (rig) => {
    assertNone(rig.container.querySelector(".sheet-wipe"), "a wipe runs before any revision arrives");
    const movedBefore = rig.container.querySelector(".titleblock")?.textContent ?? "";
    assert.ok(!movedBefore.includes("moved"), "a pin says moved before its region moved");

    await rig.show(round9);
    const starting = rig.container.querySelector(".sheet-wipe");
    assert.ok(starting, "the revision is not drawn again from the left");
    assert.equal(customProperty(starting, "--wipe-at"), "0%", "the wipe does not begin at the left");

    await rig.advance(450);
    const wipe = rig.container.querySelector(".sheet-wipe");
    assert.ok(wipe, "the wipe ended at 450 ms");
    assert.equal(customProperty(wipe, "--wipe-at"), "50%", "halfway through at 450 ms, the wipe is not halfway across");
    assert.ok(rig.container.querySelector(".sheet-wipe-rule"), "the wipe has no bright rule");
    assert.equal(rig.container.textContent?.includes("REVISED"), false, "REVISED appears before the wipe ends");
    assert.equal(rig.container.querySelector('[data-tab="head"]')?.getAttribute("data-new"), "false", "the tab says new before the wipe ends");

    await rig.advance(449);
    assert.ok(rig.container.querySelector(".sheet-wipe"), "the wipe ended before 900 ms");
    assert.equal(rig.container.textContent?.includes("REVISED"), false, "REVISED appears before 900 ms");

    await rig.advance(1);
    assertNone(rig.container.querySelector(".sheet-wipe"), "the wipe is still drawn at 900 ms");
    assertNone(rig.container.querySelector(".sheet-wipe-rule"), "the bright rule is still drawn at 900 ms");
    assert.equal(rig.clock.pending(), 0, "a timer is still running once the wipe has ended");
    assert.equal(rig.container.querySelector(".sheet-arrived .sheet-revised-tag")?.textContent, "REVISED", "REVISED does not appear");
    assert.equal(
      rig.container.querySelector(".sheet-arrived-count")?.textContent,
      "revision 2 of 2",
      "the arrived revision is not counted",
    );
    assert.equal(rig.container.querySelector('[data-tab="head"]')?.getAttribute("data-new"), "true", "the tab does not say new");
    assert.ok((rig.container.querySelector(".titleblock")?.textContent ?? "").includes("moved"), "the moved pin does not say moved");
  });
});

test("MagnumSheetForming: under reduced motion a revision arriving is a cut: it is drawn at once with REVISED, and no rule or wipe is drawn (bp-revised)", async (t) => {
  mockTimers(t, ["setTimeout"]);
  await withRig(t, { layout: "pane", reduced: true, record: firstRevisionOnly(round9) }, async (rig) => {
    await rig.show(round9);
    assertNone(rig.container.querySelector(".sheet-wipe"), "reduced motion drew a wipe");
    assertNone(rig.container.querySelector(".sheet-wipe-rule"), "reduced motion drew a rule");
    assert.equal(rig.clock.pending(), 0, "reduced motion set a timer");
    assert.equal(rig.container.querySelector(".sheet-arrived .sheet-revised-tag")?.textContent, "REVISED", "REVISED is not drawn at once");
    assert.equal(rig.container.querySelector('[data-tab="head"]')?.getAttribute("data-new"), "true", "the tab is not new at once");
  });
});
