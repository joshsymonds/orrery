import assert from "node:assert/strict";
import { test } from "node:test";

import { render } from "preact";
import { act } from "preact/test-utils";

import { couldNotTell } from "./accountswrite";
import { App } from "./app";
import { createClients, createTransport } from "./client";
import type { Row } from "./rows";
import { installTestDom, removeTestDom, teardownOnce } from "./testdom";
import { turn, until as waitUntil } from "./testwait";

const now = 1000;
const panesRenamePath = "/orrery.v1.Panes/Rename";
const controlRenamePath = "/orrery.v1.Control/Rename";
const refusedText = "title: too long";

// Call is one unary request the fake server received, with its JSON body.
interface Call {
  path: string;
  body: Record<string, unknown>;
}

// FakeServer answers the App's calls on the Connect wire. Each unary call is recorded and answers an empty message. refuse
// maps a path to the reason its next call is refused with, as invalid_argument, and dropNext names a path whose next call
// gets no answer. Each WatchConversation holds its stream open until its call aborts, and closeStreams ends the ones still open.
class FakeServer {
  readonly calls: Call[] = [];
  readonly refuse = new Map<string, string>();
  readonly dropNext = new Set<string>();
  private readonly open = new Map<AbortSignal, ReadableStreamDefaultController<Uint8Array>>();

  readonly fetch = async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
    const request = new Request(input, init);
    const signal = init?.signal ?? request.signal;
    const path = new URL(request.url).pathname;
    if (path.endsWith("/WatchConversation")) {
      const body = new ReadableStream<Uint8Array>({
        start: (controller) => {
          this.open.set(signal, controller);
        },
      });
      signal.addEventListener("abort", () => this.open.delete(signal), { once: true });
      return new Response(body, { status: 200, headers: { "content-type": "application/connect+json" } });
    }
    const call: Call = { path, body: {} };
    this.calls.push(call);
    const text = await request.text();
    call.body = text === "" ? {} : JSON.parse(text);
    const refusal = this.refuse.get(path);
    if (refusal !== undefined) {
      this.refuse.delete(path);
      return new Response(JSON.stringify({ code: "invalid_argument", message: refusal }), {
        status: 400,
        headers: { "content-type": "application/json" },
      });
    }
    if (this.dropNext.delete(path)) {
      return new Response(JSON.stringify({ code: "unavailable", message: "queue unreachable" }), {
        status: 503,
        headers: { "content-type": "application/json" },
      });
    }
    return new Response("{}", { status: 200, headers: { "content-type": "application/json" } });
  };

  readonly clients = createClients(createTransport({ baseUrl: "https://vada.test", fetch: this.fetch }));

  callsTo(path: string): Call[] {
    return this.calls.filter((call) => call.path === path);
  }

  closeStreams(): void {
    for (const controller of this.open.values()) {
      controller.close();
    }
    this.open.clear();
  }
}

// Lists counts the re-lists the App asked for through onRetry.
interface Lists {
  relists: number;
}

// withInbox mounts the app over a fake server in a fresh DOM with rows, and runs check. The app is unmounted, its streams
// closed and the DOM removed when the test ends, or as soon as signal aborts if it times out first.
async function withInbox(
  signal: AbortSignal,
  rows: Row[],
  check: (container: HTMLElement, fake: FakeServer, lists: Lists) => void | Promise<void>,
): Promise<void> {
  const window = installTestDom();
  const container = document.createElement("div");
  document.body.append(container);
  const fake = new FakeServer();
  const lists: Lists = { relists: 0 };
  const teardown = teardownOnce(signal, async () => {
    await act(() => {
      render(null, container);
    });
    fake.closeStreams();
    container.remove();
    await removeTestDom(window);
  });
  try {
    await act(() => {
      render(
        <App
          rows={rows}
          now={now}
          clients={fake.clients}
          onRetry={() => {
            lists.relists += 1;
          }}
        />,
        container,
      );
    });
    await check(container, fake, lists);
  } finally {
    await teardown();
  }
}

function row(init: Partial<Row> & Pick<Row, "key">): Row {
  return {
    putOff: false,
    tool: "",
    id: init.key,
    archiveId: "",
    kind: "pane",
    label: init.key,
    project: "/work/app",
    host: "box",
    state: "done",
    summary: "",
    question: "",
    questionHash: "",
    changed: 30,
    seen: 30,
    unseen: false,
    archived: false,
    archiveKind: "none",
    ...init,
  };
}

// withSessionId is a pane row whose pane has a session ID, so it archives as its session and renames as its pane.
function withSessionId(init: Partial<Row> & Pick<Row, "key">): Row {
  return row({ archiveKind: "session", archiveId: `sess-${init.key}`, ...init });
}

// headless is a headless session row, which archives as a headless session and renames as its session.
function headless(init: Partial<Row> & Pick<Row, "key">): Row {
  return row({ kind: "session", archiveKind: "headless", archiveId: init.id ?? init.key, ...init });
}

// until waits for check, one turn of the event loop at a time, so the renders it lets through are applied and the wait
// reads no clock.
function until(signal: AbortSignal, check: () => boolean, what: string): Promise<void> {
  return waitUntil(signal, check, what, { step: () => act(turn) });
}

async function click(element: Element): Promise<void> {
  await act(() => {
    element.dispatchEvent(new Event("click", { bubbles: true, cancelable: true }));
  });
}

async function pointerDown(element: Element): Promise<void> {
  await act(() => {
    element.dispatchEvent(new Event("pointerdown", { bubbles: true, cancelable: true }));
  });
}

// tap is a press as a browser sends it: a pointerdown, then the click that ends it.
async function tap(element: Element): Promise<void> {
  await pointerDown(element);
  await click(element);
}

// lineOf finds the line of a row by its key.
function lineOf(container: HTMLElement, key: string): Element | null {
  return container.querySelector(`[data-key="${key}"]`);
}

// openMenu presses a line's ⋯, which opens the line's menu.
async function openMenu(container: HTMLElement, key: string): Promise<void> {
  const line = lineOf(container, key);
  const button = line?.querySelector<HTMLButtonElement>('button[aria-label="more"]');
  assert.ok(button, `line ${key} has a ⋯ button`);
  await tap(button);
  assert.ok(lineOf(container, key)?.querySelector(".row-menu-list"), `line ${key}'s menu is open`);
}

// itemLabel is the label of a menu item: its span, as a row's More menu draws it.
function itemLabel(item: Element): string | null {
  return item.querySelector("span")?.textContent ?? item.textContent;
}

// menuLabels lists the labels of a line's open menu, in order.
function menuLabels(container: HTMLElement, key: string): (string | null)[] {
  return [...(lineOf(container, key)?.querySelectorAll(".row-menu-list button") ?? [])].map(itemLabel);
}

// menuItem finds the item of a line's open menu whose label is label.
function menuItem(container: HTMLElement, key: string, label: string): HTMLButtonElement {
  const item = [...(lineOf(container, key)?.querySelectorAll<HTMLButtonElement>(".row-menu-list button") ?? [])].find(
    (candidate) => itemLabel(candidate) === label,
  );
  assert.ok(item, `line ${key}'s menu holds ${label}`);
  return item;
}

// titleOf is the title a line draws.
function titleOf(container: HTMLElement, key: string): string | null | undefined {
  return lineOf(container, key)?.querySelector(".title")?.textContent;
}

// field finds the Rename field, or null while it is shut.
function field(container: HTMLElement): HTMLElement | null {
  return container.querySelector<HTMLElement>(".rename-field");
}

function fieldInput(container: HTMLElement): HTMLInputElement {
  const input = field(container)?.querySelector<HTMLInputElement>("input");
  assert.ok(input, "the Rename field holds a title input");
  return input;
}

// fieldButton finds the Save or Cancel button of the Rename field.
function fieldButton(container: HTMLElement, label: string): HTMLButtonElement {
  const button = [...(field(container)?.querySelectorAll<HTMLButtonElement>("button") ?? [])].find(
    (candidate) => candidate.textContent === label,
  );
  assert.ok(button, `the Rename field draws ${label}`);
  return button;
}

// typeTitle sets the field's title to text, as typing does.
async function typeTitle(container: HTMLElement, text: string): Promise<void> {
  const input = fieldInput(container);
  await act(() => {
    input.value = text;
    input.dispatchEvent(new Event("input", { bubbles: true }));
  });
}

// pressKey presses key in the field's title input.
async function pressKey(container: HTMLElement, key: string): Promise<void> {
  const input = fieldInput(container);
  await act(() => {
    input.dispatchEvent(new KeyboardEvent("keydown", { key, bubbles: true, cancelable: true }));
  });
}

function renameCalls(fake: FakeServer): Call[] {
  return fake.calls.filter((call) => call.path === panesRenamePath || call.path === controlRenamePath);
}

const paneKey = "pane:box:%3";
const headKey = "session:h1";
const plainKey = "pane:box:%4";
const listedKey = "session:s1";

test("RenameConversation: the More menu of a pane row with a session ID and of a headless row holds Rename", (t) =>
  withInbox(
    t.signal,
    [
      withSessionId({ key: paneKey, id: "%3", label: "notes" }),
      headless({ key: headKey, id: "h1", label: "docs" }),
    ],
    async (container) => {
      await openMenu(container, paneKey);
      assert.ok(menuLabels(container, paneKey).includes("Rename"), "the pane's menu holds Rename");
      await openMenu(container, headKey);
      assert.ok(menuLabels(container, headKey).includes("Rename"), "the headless row's menu holds Rename");
    },
  ));

test("RenameConversation: a pane row with no session ID, and a Sessions.List row, have no Rename", (t) =>
  withInbox(
    t.signal,
    [
      row({ key: plainKey, id: "%4", label: "plain" }),
      row({ key: listedKey, id: "s1", kind: "session", archiveKind: "session", archiveId: "s1", label: "listed" }),
    ],
    async (container) => {
      for (const key of [plainKey, listedKey]) {
        await openMenu(container, key);
        const labels = menuLabels(container, key);
        assert.ok(labels.includes("Open in a new window"), `${key}'s menu opened`);
        assert.ok(!labels.includes("Rename"), `${key}'s menu holds no Rename`);
      }
    },
  ));

test("RenameConversation: Rename opens the field holding the current title", (t) =>
  withInbox(t.signal, [withSessionId({ key: paneKey, id: "%3", label: "notes" })], async (container) => {
    await openMenu(container, paneKey);
    await click(menuItem(container, paneKey, "Rename"));
    assert.equal(fieldInput(container).value, "notes");
    assert.equal(fieldButton(container, "Save").disabled, false);
  }));

test("RenameConversation: saving a pane's Rename calls Panes.Rename with its pane, host and title, and the row draws the new title", (t) =>
  withInbox(t.signal, [withSessionId({ key: paneKey, id: "%3", label: "notes" })], async (container, fake, lists) => {
    await openMenu(container, paneKey);
    await click(menuItem(container, paneKey, "Rename"));
    await typeTitle(container, "renamed notes");
    await click(fieldButton(container, "Save"));
    await until(t.signal, () => fake.callsTo(panesRenamePath).length === 1, "the Panes.Rename call");
    assert.deepEqual(fake.callsTo(panesRenamePath)[0].body, { pane: "%3", host: "box", title: "renamed notes" });
    await until(t.signal, () => titleOf(container, paneKey) === "renamed notes", "the row drawing the new title");
    assert.equal(field(container), null, "the field shuts once the rename lands");
    assert.equal(lists.relists, 1, "the rows are listed again");
  }));

test("RenameConversation: saving a headless session's Rename calls Control.Rename with its id and title, and the row draws the new title", (t) =>
  withInbox(t.signal, [headless({ key: headKey, id: "h1", label: "docs" })], async (container, fake) => {
    await openMenu(container, headKey);
    await click(menuItem(container, headKey, "Rename"));
    await typeTitle(container, "renamed docs");
    await click(fieldButton(container, "Save"));
    await until(t.signal, () => fake.callsTo(controlRenamePath).length === 1, "the Control.Rename call");
    assert.deepEqual(fake.callsTo(controlRenamePath)[0].body, { id: "h1", title: "renamed docs" });
    await until(t.signal, () => titleOf(container, headKey) === "renamed docs", "the row drawing the new title");
  }));

test("RenameConversation: a refused call shows its reason in the field, which stays open, and the row keeps its title", (t) =>
  withInbox(t.signal, [withSessionId({ key: paneKey, id: "%3", label: "notes" })], async (container, fake, lists) => {
    fake.refuse.set(panesRenamePath, refusedText);
    await openMenu(container, paneKey);
    await click(menuItem(container, paneKey, "Rename"));
    await typeTitle(container, "far too long");
    await click(fieldButton(container, "Save"));
    await until(t.signal, () => field(container)?.querySelector(".rename-note") != null, "the refusal's line");
    assert.equal(field(container)?.querySelector(".rename-note")?.textContent, `Not renamed: ${refusedText} Nothing changed.`);
    assert.equal(fieldInput(container).value, "far too long", "the field keeps the title it was saving");
    assert.equal(titleOf(container, paneKey), "notes");
    assert.equal(lists.relists, 0);
  }));

test("RenameConversation: a call with no answer says it could not tell, keeps the field open, and lists the rows again", (t) =>
  withInbox(t.signal, [withSessionId({ key: paneKey, id: "%3", label: "notes" })], async (container, fake, lists) => {
    fake.dropNext.add(panesRenamePath);
    await openMenu(container, paneKey);
    await click(menuItem(container, paneKey, "Rename"));
    await typeTitle(container, "maybe");
    await click(fieldButton(container, "Save"));
    await until(t.signal, () => field(container)?.querySelector(".rename-note") != null, "the could-not-tell line");
    assert.equal(field(container)?.querySelector(".rename-note")?.textContent, couldNotTell);
    assert.equal(lists.relists, 1, "the rows are listed again so the row shows what stands");
  }));

test("RenameConversation: a blank title cannot be saved, and Enter in it sends nothing", (t) =>
  withInbox(t.signal, [withSessionId({ key: paneKey, id: "%3", label: "notes" })], async (container, fake) => {
    await openMenu(container, paneKey);
    await click(menuItem(container, paneKey, "Rename"));
    await typeTitle(container, "   ");
    assert.equal(fieldButton(container, "Save").disabled, true, "Save is off for a blank title");
    const before = fake.calls.length;
    await pressKey(container, "Enter");
    assert.equal(fake.calls.length, before, "Enter in a blank field makes no call");
    assert.ok(field(container) !== null, "the field stays open");
  }));

test("RenameConversation: Enter in the field saves its title", (t) =>
  withInbox(t.signal, [withSessionId({ key: paneKey, id: "%3", label: "notes" })], async (container, fake) => {
    await openMenu(container, paneKey);
    await click(menuItem(container, paneKey, "Rename"));
    await typeTitle(container, "  entered  ");
    await pressKey(container, "Enter");
    await until(t.signal, () => fake.callsTo(panesRenamePath).length === 1, "the Panes.Rename call");
    assert.deepEqual(fake.callsTo(panesRenamePath)[0].body, { pane: "%3", host: "box", title: "entered" });
  }));

test("RenameConversation: Escape cancels the field with no call, and the row keeps its title", (t) =>
  withInbox(t.signal, [withSessionId({ key: paneKey, id: "%3", label: "notes" })], async (container, fake) => {
    await openMenu(container, paneKey);
    await click(menuItem(container, paneKey, "Rename"));
    await typeTitle(container, "dropped");
    await pressKey(container, "Escape");
    assert.equal(field(container), null, "Escape shuts the field");
    assert.deepEqual(renameCalls(fake), []);
    assert.equal(titleOf(container, paneKey), "notes");
  }));
