import assert from "node:assert/strict";
import { test, type TestContext } from "node:test";
import { create } from "@bufbuild/protobuf";
import { render } from "preact";
import { act } from "preact/test-utils";
import { App } from "../app";
import { createTransport } from "../client";
import { FakeInbox } from "../fakeinbox";
import { InterruptResponseSchema, SessionSchema } from "../gen/vada/v1/vada_pb";
import { rowsFrom } from "../rows";
import { installTestDom, removeTestDom } from "../testdom";
import { DesktopContext, type ViewContext } from "./context";
import type { Pane, Tab } from "./contracts";

function fixture(t: TestContext) {
  const dom = installTestDom();
  let foreground = true;
  document.hasFocus = () => foreground;
  const interrupts: string[] = [];
  const roots: HTMLElement[] = [];
  t.after(async () => {
    await act(() => { for (const root of roots) render(null, root); });
    await removeTestDom(dom);
  });

  function copy(id: string) {
    const root = document.createElement("div");
    roots.push(root);
    document.body.append(root);
    const clients = new FakeInbox().clients(createTransport({
      fetch: async () => new Response("{}", { headers: { "Content-Type": "application/json" } }),
    }));
    clients.control.interrupt = async request => {
      interrupts.push(id + "/" + request.id);
      return create(InterruptResponseSchema);
    };
    const rows = rowsFrom([], [create(SessionSchema, { id: "shared", state: "working" })], []);
    const app = { clients, rows, now: 10, seenClock: {
      now: () => 0, setTimeout: () => 0, clearTimeout: () => {},
    } };
    const pane: Pane = { id: "pane-" + id, target: { kind: "session", session: "shared" },
      availability: "ready", source: "solid", opacity: 1, draft: "", anchor: null };
    const tab: Tab = { id: "tab-" + id, selectedPane: pane.id, panes: [pane], copy: id,
      divider: 0.5, label: null, accent: null };
    const view: ViewContext = {
      app, pane, tab, window: { id, tabs: [tab], selected: tab.id, recent: [], pins: [] },
      bridge: { scope: { window: id, service: "test", profile: "test" },
        invoke: async () => { throw new Error("unexpected command"); }, subscribe: () => () => {} },
      history: { address: { view: "inbox", entry: null }, onAddress() {}, back() {}, forward() {} },
      onRename() {}, onDelivery() {}, onReading() {}, onDraft() {}, owner: null,
    };
    const draw = (selection: number | null, loaded = true) => act(() => {
      view.owner = selection === null ? null : { window: id, tab: tab.id, pane: pane.id, selection };
      render(<DesktopContext.Provider value={{ ...view }}>
        <App {...app} rows={loaded ? rows : []} answered={loaded} />
      </DesktopContext.Provider>, root);
    });
    const box = () => {
      const input = root.querySelector<HTMLTextAreaElement>(".reply:not([hidden]) textarea");
      assert.ok(input);
      return input;
    };
    return { draw, box, root, view };
  }
  return { copy, interrupts, background() { foreground = false; } };
}

async function press(target: EventTarget, key = "Escape", init: KeyboardEventInit = {}) {
  const event = new KeyboardEvent("keydown", { key, bubbles: true, cancelable: true, ...init });
  await act(() => { target.dispatchEvent(event); });
  return event.defaultPrevented;
}

test("DesktopFocus delayed handoff", async t => {
  const { copy } = fixture(t);
  const a = copy("one");
  await a.draw(1, false);
  const b = copy("two");
  await b.draw(2, false);
  const control = document.createElement("button");
  document.body.append(control);
  control.focus();
  await b.draw(2);
  assert.ok(document.activeElement === control);
  await b.draw(3, false);
  await a.draw(null);
  assert.ok(document.activeElement !== a.box());
  await b.draw(3);
  assert.ok(document.activeElement === b.box());
  await b.draw(null);
  await a.draw(3);
  assert.ok(document.activeElement === a.box());
});

test("DesktopFocus retained window copy", async t => {
  const { copy, interrupts, background } = fixture(t);
  const a = copy("one");
  const b = copy("two");
  await a.draw(1);
  await b.draw(null);
  assert.ok(document.activeElement === a.box());
  await a.draw(null);
  await b.draw(2);
  assert.ok(document.activeElement === b.box());
  a.box().focus();
  await press(a.box());
  b.box().focus();
  background();
  await press(b.box());
  assert.deepEqual(interrupts, []);
});

test("DesktopFocus single active interrupt", async t => {
  const { copy, interrupts } = fixture(t);
  const a = copy("one");
  const b = copy("two");
  await a.draw(1);
  a.view.tab.selectedPane = "other";
  await a.draw(1);
  await press(a.box());
  await b.draw(2);
  await press(a.box());
  b.root.hidden = true;
  await press(b.box());
  b.root.hidden = false;
  b.box().focus();
  assert.deepEqual(interrupts, []);
  assert.ok(await press(b.box()));
  assert.deepEqual(interrupts, ["two/shared"]);
});

test("DesktopFocus overlay and IME", async t => {
  const { copy, interrupts } = fixture(t);
  const a = copy("one");
  await a.draw(1);
  const dialog = document.createElement("div");
  dialog.setAttribute("role", "dialog");
  document.body.append(dialog);
  await press(a.box());
  dialog.hidden = true;
  for (const init of [{ isComposing: true }, { repeat: true }, { metaKey: true }, { ctrlKey: true },
    { altKey: true }, { shiftKey: true }]) assert.equal(await press(a.box(), "Escape", init), false);
  assert.deepEqual(interrupts, []);
  assert.ok(await press(a.box()));
  assert.deepEqual(interrupts, ["one/shared"]);
});

test("DesktopFocus refresh and former shortcuts", async t => {
  const { copy, interrupts } = fixture(t);
  const a = copy("one");
  await a.draw(1);
  const box = a.box();
  box.value = "draft";
  await act(() => { box.dispatchEvent(new Event("input", { bubbles: true })); });
  box.setSelectionRange(1, 3);
  await a.draw(1);
  assert.deepEqual([box.selectionStart, box.selectionEnd], [1, 3]);
  for (const target of [box, document]) {
    if (target === document) box.blur();
    for (const key of ["j", "k", "g", "G", "1", "?", "/"]) assert.equal(await press(target, key), false);
    assert.equal(await press(target, "1", { ctrlKey: true }), false);
  }
  await a.draw(1);
  assert.ok(document.activeElement !== box);
  await a.draw(2);
  assert.ok(document.activeElement === box);
  assert.deepEqual(interrupts, []);
});

test("DesktopFocus returns to a retained draft selection after another tab owns the keyboard", async t => {
  const { copy } = fixture(t);
  const a = copy("one");
  const b = copy("two");
  await a.draw(1);
  const box = a.box();
  await act(() => {
    box.value = "keep editing";
    box.dispatchEvent(new Event("input", { bubbles: true }));
  });
  box.setSelectionRange(1, 4, "backward");
  await a.draw(null);
  await b.draw(2);
  await b.draw(null);
  await a.draw(3);
  assert.ok(document.activeElement === box);
  assert.deepEqual([box.selectionStart, box.selectionEnd, box.selectionDirection], [1, 4, "backward"]);
});
