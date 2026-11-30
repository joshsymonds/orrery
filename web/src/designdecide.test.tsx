import assert from "node:assert/strict";
import { test } from "node:test";

import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { render } from "preact";
import { act } from "preact/test-utils";

import { DesignSteelman, type DisposeFinding } from "./designsteelman";
import { at } from "./fixtures/clock";
import { DesignLedgerItemSchema, DesignStageSchema, RecordMakerSchema } from "./gen/orrery/v1/designs_pb";
import { assertNone, installTestDom, removeTestDom } from "./testdom";

// now is 14:41, the fixtures' instant. The designs are invented: a berth schedule, its findings S1 and S2, and their words.
const now = Number(at("@14:41"));

type StageInit = MessageInitShape<typeof DesignStageSchema>;

// Call is one call the fake onDispose was given, in its order: the item, the disposition, the reason and the boundary.
type Call = [string, string, string, string];

// director is the Director's maker, as the conversation gives it; a finding he adopted is settled by him.
const director = create(RecordMakerSchema, { kind: "conversation", reason: "It needs only the text changed." });

// open is an invented finding the steelman has not settled.
function open(id: string) {
  return create(DesignLedgerItemSchema, {
    id,
    origin: "discovery",
    contract: "R2",
    impact: "Two ships due at once are given the same berth.",
    disposition: "open",
  });
}

// adopted is an invented finding the Director adopted before the freeze, so it is settled and folds.
function adopted(id: string) {
  return create(DesignLedgerItemSchema, {
    id,
    origin: "discovery",
    contract: "R2",
    impact: "The berth list is copied by hand from the gate schedule.",
    disposition: "adopted",
    maker: director,
    disposed: at("@14:30"),
  });
}

// fakeDispose is an onDispose that records each call it is given. It resolves, or, given a refusal, rejects with it.
function fakeDispose(refusal?: string): { calls: Call[]; onDispose: DisposeFinding } {
  const calls: Call[] = [];
  const onDispose: DisposeFinding = (item, disposition, reason, boundary) => {
    calls.push([item, disposition, reason, boundary]);
    return refusal === undefined ? Promise.resolve() : Promise.reject(new Error(refusal));
  };
  return { calls, onDispose };
}

// withDecide renders a DesignSteelman of the stage given, with the onDispose given, into a fresh container, runs check on
// it, and removes it.
async function withDecide(
  init: StageInit,
  onDispose: DisposeFinding,
  check: (container: HTMLElement) => Promise<void>,
): Promise<void> {
  const window = installTestDom();
  const container = document.createElement("div");
  document.body.append(container);
  try {
    await act(() => {
      render(<DesignSteelman stage={create(DesignStageSchema, init)} log={[]} now={now} onDispose={onDispose} />, container);
    });
    await check(container);
  } finally {
    await act(() => {
      render(null, container);
    });
    container.remove();
    await removeTestDom(window);
  }
}

// textOf is an element's text with its runs of space made one, or null for no element.
function textOf(element: Element | null | undefined): string | null {
  return element === null || element === undefined ? null : (element.textContent ?? "").replace(/\s+/g, " ").trim();
}

// findingOf returns the finding with the given id, and fails when none is drawn for it.
function findingOf(root: ParentNode, id: string): HTMLElement {
  const found = root.querySelector<HTMLElement>(`.finding[data-item="${id}"]`);
  assert.ok(found, `the finding ${id} is drawn`);
  return found;
}

// headOf returns a settled finding's head, the button that opens it, and fails when none is drawn.
function headOf(finding: HTMLElement): HTMLButtonElement {
  const head = finding.querySelector<HTMLButtonElement>("button.fh");
  assert.ok(head, "a settled finding's head is drawn");
  return head;
}

// buttonNamed returns the button under root whose text is name, and fails when none is drawn with it.
function buttonNamed(root: ParentNode, name: string): HTMLButtonElement {
  const found = [...root.querySelectorAll<HTMLButtonElement>("button")].find((button) => textOf(button) === name);
  assert.ok(found, `a button "${name}" is drawn`);
  return found;
}

// controlsOf is the text of each decision and talk control a finding draws beside its head, in order.
function controlsOf(finding: HTMLElement): string[] {
  return [...finding.querySelectorAll<HTMLButtonElement>(".ff.quiet button")].map((button) => textOf(button) ?? "");
}

// menuItemsOf is the text of each item of the finding's menu, in order; none when the menu is shut.
function menuItemsOf(finding: HTMLElement): string[] {
  return [...finding.querySelectorAll<HTMLButtonElement>('[role="menuitem"]')].map((button) => textOf(button) ?? "");
}

// formLabelOf is the label over the form's box, or null when no form is drawn.
function formLabelOf(finding: HTMLElement): string | null {
  return textOf(finding.querySelector(".form-row .t-label"));
}

// boxOf returns the words box of the finding's form, and fails when no form is drawn.
function boxOf(finding: HTMLElement): HTMLTextAreaElement {
  const box = finding.querySelector<HTMLTextAreaElement>("textarea");
  assert.ok(box, "a form's words box is drawn");
  return box;
}

// typeInto sets the words box of the finding's form to words, as the owner types them.
async function typeInto(finding: HTMLElement, words: string): Promise<void> {
  const box = boxOf(finding);
  await act(() => {
    box.value = words;
    box.dispatchEvent(new Event("input", { bubbles: true }));
  });
}

// flushed lets the queued promise callbacks run. A decision's call settles within a few of them, so no timer is waited on.
async function flushed(): Promise<void> {
  for (let turn = 0; turn < 10; turn++) {
    await Promise.resolve();
  }
}

// press presses an element and lets the call it makes settle and draw: a decision's call is a promise the page waits on.
async function press(element: HTMLElement): Promise<void> {
  await act(async () => {
    element.click();
    await flushed();
  });
}

test("DecideFindingWeb: before the freeze, each choice calls onDispose with its disposition and its words, and a reject or defer with no words cannot be sent", () => {
  const fake = fakeDispose();
  return withDecide({ ledger: [open("S1"), adopted("S2")] }, fake.onDispose, async (container) => {
    const s1 = findingOf(container, "S1");
    await press(buttonNamed(s1, "Decide it here"));
    assert.deepEqual(menuItemsOf(s1), ["Adopt", "Reject, with a reason…", "Defer, with a boundary…"]);
    await press(buttonNamed(s1, "Adopt"));
    assert.deepEqual(fake.calls, [["S1", "adopted", "", ""]]);

    await press(buttonNamed(s1, "Decide it here"));
    await press(buttonNamed(s1, "Reject, with a reason…"));
    assert.equal(formLabelOf(s1), "Why it is rejected");
    assert.equal(buttonNamed(s1, "Reject S1").disabled, true, "a rejection with no words can be sent");
    await press(buttonNamed(s1, "Reject S1"));
    assert.equal(fake.calls.length, 1, "a rejection with no words was sent");
    await typeInto(s1, "  ");
    assert.equal(buttonNamed(s1, "Reject S1").disabled, true, "a rejection of only spaces can be sent");
    await typeInto(s1, "They share one berth.");
    await press(buttonNamed(s1, "Reject S1"));
    assert.deepEqual(fake.calls[1], ["S1", "rejected", "They share one berth.", ""]);

    await press(buttonNamed(s1, "Decide it here"));
    await press(buttonNamed(s1, "Defer, with a boundary…"));
    assert.equal(formLabelOf(s1), "Deferred until: the boundary that reopens it");
    assert.equal(buttonNamed(s1, "Defer S1").disabled, true, "a deferral with no boundary can be sent");
    await press(buttonNamed(s1, "Defer S1"));
    assert.equal(fake.calls.length, 2, "a deferral with no boundary was sent");
    await typeInto(s1, "When the berth list is kept by hand again.");
    await press(buttonNamed(s1, "Defer S1"));
    assert.deepEqual(fake.calls[2], ["S1", "deferred", "", "When the berth list is kept by hand again."]);

    const s2 = findingOf(container, "S2");
    assert.deepEqual(controlsOf(s2), [], "a settled finding draws its controls before it is opened");
    await press(headOf(s2));
    assert.deepEqual(controlsOf(s2), ["Decide it differently"]);
    await press(buttonNamed(s2, "Decide it differently"));
    assert.deepEqual(menuItemsOf(s2), ["Adopt", "Reject, with a reason…", "Defer, with a boundary…"]);
    await press(buttonNamed(s2, "Adopt"));
    assert.deepEqual(fake.calls[3], ["S2", "adopted", "", ""]);
  });
});

test("DecideFindingWeb: after the freeze, an open finding offers only accept as a risk and revise after closure, each with its reason, and a settled one offers none", () => {
  const fake = fakeDispose();
  return withDecide({ ledger: [open("S1"), adopted("S2")], frozen: true }, fake.onDispose, async (container) => {
    const s1 = findingOf(container, "S1");
    assert.deepEqual(controlsOf(s1), ["Accept as a risk, with a reason…", "Revised after closure, with a reason…"]);
    assertNone(s1.querySelector('[role="menu"]'), "a frozen finding offers the menu of before the freeze");

    const s2 = findingOf(container, "S2");
    await press(headOf(s2));
    assert.deepEqual(controlsOf(s2), [], "a settled finding offers a decision after the freeze");

    await press(buttonNamed(s1, "Accept as a risk, with a reason…"));
    assert.equal(formLabelOf(s1), "Why it is accepted as a risk");
    assert.equal(buttonNamed(s1, "Accept S1 as a risk").disabled, true, "an acceptance with no reason can be sent");
    await typeInto(s1, "A late send once a month is acceptable.");
    await press(buttonNamed(s1, "Accept S1 as a risk"));
    assert.deepEqual(fake.calls, [["S1", "accepted_as_risk", "A late send once a month is acceptable.", ""]]);

    await press(buttonNamed(s1, "Revised after closure, with a reason…"));
    assert.equal(formLabelOf(s1), "What was revised, and why");
    await typeInto(s1, "The contract now marks the late send.");
    await press(buttonNamed(s1, "Mark S1 revised"));
    assert.deepEqual(fake.calls[1], ["S1", "revised_after_closure", "The contract now marks the late send.", ""]);
  });
});

test("DecideFindingWeb: a refused call keeps its form open with its words, and shows the refusal in place under the finding", () => {
  const refusal = "S1 is not decided: the ledger froze before the call landed.";
  const fake = fakeDispose(refusal);
  return withDecide({ ledger: [open("S1")] }, fake.onDispose, async (container) => {
    const s1 = findingOf(container, "S1");
    await press(buttonNamed(s1, "Decide it here"));
    await press(buttonNamed(s1, "Reject, with a reason…"));
    await typeInto(s1, "They share one berth.");
    await press(buttonNamed(s1, "Reject S1"));
    assert.deepEqual(fake.calls, [["S1", "rejected", "They share one berth.", ""]]);

    const note = s1.querySelector<HTMLElement>(".inote.error");
    assert.ok(note, "the refusal is not drawn");
    assert.equal(textOf(note), refusal);
    assert.ok(s1.lastElementChild === note, "the refusal is not drawn under the finding");
    assert.equal(formLabelOf(s1), "Why it is rejected", "the refused form closed");
    assert.equal(boxOf(s1).value, "They share one berth.", "the refused form lost its words");
    assert.equal(buttonNamed(s1, "Reject S1").disabled, false, "the refused form cannot be sent again");
  });
});

test("DecideFindingWeb: each form has Cancel, which shuts it and sends nothing, and a form opened again is empty", async () => {
  const fake = fakeDispose();
  await withDecide({ ledger: [open("S1")] }, fake.onDispose, async (container) => {
    const s1 = findingOf(container, "S1");
    await press(buttonNamed(s1, "Decide it here"));
    await press(buttonNamed(s1, "Defer, with a boundary…"));
    await typeInto(s1, "When the history holds a year.");
    await press(buttonNamed(s1, "Cancel"));
    assertNone(s1.querySelector("textarea"), "Cancel leaves the form open");
    assert.deepEqual(controlsOf(s1), ["Decide it here"]);
    await press(buttonNamed(s1, "Decide it here"));
    await press(buttonNamed(s1, "Defer, with a boundary…"));
    assert.equal(boxOf(s1).value, "", "a form opened again keeps the words of the one cancelled");
  });
  await withDecide({ ledger: [open("S1")], frozen: true }, fake.onDispose, async (container) => {
    const s1 = findingOf(container, "S1");
    await press(buttonNamed(s1, "Revised after closure, with a reason…"));
    await typeInto(s1, "The contract now marks the late send.");
    await press(buttonNamed(s1, "Cancel"));
    assertNone(s1.querySelector("textarea"), "Cancel leaves the form open after the freeze");
    assert.deepEqual(controlsOf(s1), ["Accept as a risk, with a reason…", "Revised after closure, with a reason…"]);
  });
  assert.deepEqual(fake.calls, [], "a cancelled form sent a call");
});
