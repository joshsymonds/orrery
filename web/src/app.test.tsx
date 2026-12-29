import * as nav from "./testnavigation";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";

import { create } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { render } from "preact";
import { act } from "preact/test-utils";

import { App } from "./app";
import { createClients, createTransport } from "./client";
import { accepting, carried, FakeInbox } from "./fakeinbox";
import type { ClientMessage } from "./gen/orrery/v1/inbox_pb";
import { type HostStatusResponse, HostStatusResponseSchema } from "./gen/orrery/v1/orrery_pb";
import type { Viewing } from "./presence";
import type { Row } from "./rows";
import type { SeenClock, SeenWindow } from "./seen";
import { assertNone, installTestDom, removeTestDom, teardownOnce } from "./testdom";
import { pause, turn, until as waitUntil } from "./testwait";

const now = 1000;

const paneWatchPath = "/orrery.v1.Panes/WatchConversation";
const sessionWatchPath = "/orrery.v1.Sessions/WatchConversation";
const sessionOlderPath = "/orrery.v1.Sessions/Older";
const sendTextPath = "/orrery.v1.Panes/SendText";
const sayPath = "/orrery.v1.Control/Say";
const pullPath = "/orrery.v1.Panes/PullQueued";
const queuedText = "queued words";
const markPanePath = "/orrery.v1.Panes/MarkSeen";
const markSessionPath = "/orrery.v1.Control/Seen";
const archivePath = "/orrery.v1.Control/Archive";
const unarchivePath = "/orrery.v1.Control/Unarchive";
const seenFailedText = "could not mark seen";
// askRefusedText is the Ask's note for an answer the server refused or failed.
const askRefusedText = "Not answered: the question changed before your answer arrived. This is what it asks now.";

// answersSent are the answers the page sent through Inbox.Send, in order, as the requests they carried.
function answersSent(fake: FakeServer) {
  return carried(fake.inbox.messages, "answer");
}

// keysSent are the keys the page sent through Inbox.Send, in order, as the requests they carried.
function keysSent(fake: FakeServer) {
  return carried(fake.inbox.messages, "sendKeys");
}

const startSessionPath = "/orrery.v1.Control/Start";
const pickerAskPath = "/orrery.v1.Picker/Ask";
const pickerRunPath = "/orrery.v1.Picker/Run";
const proposePath = "/orrery.v1.Picker/Propose";
const withdrawPath = "/orrery.v1.Control/Withdraw";
const interruptPath = "/orrery.v1.Control/Interrupt";

type Clients = ReturnType<typeof createClients>;

type Seen = ReturnType<typeof fakeSeen>;

interface Props {
  rows: Row[];
  now: number;
  clients: Clients;
  seen: Seen;
  host?: HostStatusResponse | null;
  onViewing?: (viewing: Viewing) => void;
}

// One request the fake server received. A unary call has no controller; a stream call has one until it ends.
interface Call {
  path: string;
  body: Record<string, unknown>;
  signal: AbortSignal;
  controller: ReadableStreamDefaultController<Uint8Array> | null;
}

// FakeServer answers the App's calls on the Connect wire: unary calls with JSON, and WatchConversation with a stream
// the test feeds through emit. Every call is recorded, and closeStreams ends the ones still open.
class FakeServer {
  readonly calls: Call[] = [];
  // inbox takes the page's Inbox.Send messages. A say is carried to Control.Say and a send-text to Panes.SendText, and
  // each answers at once, unless the test holds its path. A session's answer and keys are taken and answered at once.
  readonly inbox = new FakeInbox({
    control: { ...accepting.control, say: () => this.carry(sayPath) },
    panes: { ...accepting.panes, sendText: () => this.carry(sendTextPath) },
  });
  // failNext holds the unary paths whose next call the server refuses with a Connect error, once each.
  readonly failNext = new Set<string>();
  // refuseNext maps a unary path to the message its next call is refused with as failed_precondition, once each.
  readonly refuseNext = new Map<string, string>();
  // replies queues the bodies a unary path answers with, one per call in order. A path with none queued answers as
  // it did.
  readonly replies = new Map<string, object[]>();
  // holds maps a path to the gate its next call waits on, once: the call answers only after the gate opens. A say or a
  // send-text the inbox carries waits on the gate of its path the same way.
  readonly holds = new Map<string, Promise<void>>();
  // seen is the page the seen watch reads: the test emits its input, sets its focus, and advances its clock.
  readonly seen = fakeSeen();

  readonly fetch = async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
    const request = new Request(input, init);
    // A call's signal is the one the transport passed: a Request's own signal stops following it once the garbage
    // collector takes the Request, and would then never abort.
    const signal = init?.signal ?? request.signal;
    const path = new URL(request.url).pathname;
    const bytes = new Uint8Array(await request.arrayBuffer());
    if (!path.endsWith("/WatchConversation")) {
      this.calls.push({ path, body: decodeUnary(bytes), signal, controller: null });
      const gate = this.holds.get(path);
      if (gate !== undefined) {
        this.holds.delete(path);
        await gate;
      }
      if (this.failNext.delete(path)) {
        return new Response(JSON.stringify({ code: "unavailable", message: "queue unreachable" }), {
          status: 503,
          headers: { "content-type": "application/json" },
        });
      }
      const refusal = this.refuseNext.get(path);
      if (refusal !== undefined) {
        this.refuseNext.delete(path);
        return new Response(JSON.stringify({ code: "failed_precondition", message: refusal }), {
          status: 400,
          headers: { "content-type": "application/json" },
        });
      }
      return json(this.replies.get(path)?.shift() ?? (path === pullPath ? { text: queuedText } : {}));
    }
    const call: Call = { path, body: decodeEnvelope(bytes), signal, controller: null };
    this.calls.push(call);
    signal.addEventListener("abort", () => {
      call.controller = null;
    });
    const body = new ReadableStream<Uint8Array>({
      start: (controller) => {
        call.controller = controller;
      },
    });
    return new Response(body, { status: 200, headers: { "content-type": "application/connect+json" } });
  };

  readonly clients: Clients = this.inbox.clients(createTransport({ baseUrl: "https://vada.test", fetch: this.fetch }));

  // carry answers a message the inbox carries to the old call at path, once the gate the test holds for path opens.
  private async carry(path: string): Promise<object> {
    const gate = this.holds.get(path);
    if (gate !== undefined) {
      this.holds.delete(path);
      await gate;
    }
    return {};
  }

  callsTo(path: string): Call[] {
    return this.calls.filter((call) => call.path === path);
  }

  // holdNext makes the next call to path wait until the returned release runs, so a test draws the page while the call
  // is still pending.
  holdNext(path: string): () => void {
    let release: () => void = () => {};
    this.holds.set(
      path,
      new Promise<void>((resolve) => {
        release = resolve;
      }),
    );
    return release;
  }

  emit(call: Call, message: object): void {
    if (call.controller === null) {
      throw new Error(`the stream to ${call.path} has ended`);
    }
    call.controller.enqueue(envelope(0, message));
  }

  // fail ends a stream with a Connect error of code and message, as serve ends a watch that failed.
  fail(call: Call, code: string, message: string): void {
    if (call.controller === null) {
      throw new Error(`the stream to ${call.path} has ended`);
    }
    call.controller.enqueue(envelope(2, { error: { code, message } }));
    call.controller.close();
    call.controller = null;
  }

  closeStreams(): void {
    for (const call of this.calls) {
      if (call.controller !== null) {
        call.controller.enqueue(envelope(2, {}));
        call.controller.close();
        call.controller = null;
      }
    }
  }
}

// A clock whose timers fire only when the test advances time.
function fakeClock() {
  let now = 0;
  let nextId = 1;
  const timers = new Map<unknown, { at: number; fn: () => void }>();
  const clock: SeenClock = {
    now: () => now,
    setTimeout(fn, ms) {
      const id = nextId++;
      timers.set(id, { at: now + ms, fn });
      return id;
    },
    clearTimeout(handle) {
      timers.delete(handle);
    },
  };
  return {
    clock,
    advance(ms: number) {
      const end = now + ms;
      for (;;) {
        let next: { id: unknown; at: number; fn: () => void } | undefined;
        for (const [id, timer] of timers) {
          if (timer.at <= end && (next === undefined || timer.at < next.at)) {
            next = { id, at: timer.at, fn: timer.fn };
          }
        }
        if (next === undefined) break;
        now = next.at;
        timers.delete(next.id);
        next.fn();
      }
      now = end;
    },
  };
}

// A listener registry for one event target, as seen.test.ts keeps one.
function listeners() {
  const byType = new Map<string, Set<() => void>>();
  return {
    addEventListener(type: string, fn: () => void) {
      const set = byType.get(type) ?? new Set<() => void>();
      set.add(fn);
      byType.set(type, set);
    },
    removeEventListener(type: string, fn: () => void) {
      byType.get(type)?.delete(fn);
    },
    emit(type: string) {
      for (const fn of [...(byType.get(type) ?? [])]) fn();
    },
    count() {
      let total = 0;
      for (const set of byType.values()) total += set.size;
      return total;
    },
  };
}

// fakeSeen is the page the seen watch reads: a document whose visibility and focus the test sets, input events the
// test emits, and a clock the test advances, so a dwell fires only when the test says so.
function fakeSeen() {
  const clock = fakeClock();
  const input = listeners();
  const page = listeners();
  const state = { visibilityState: "visible", focused: true };
  const seenWindow: SeenWindow = {
    document: {
      get visibilityState() {
        return state.visibilityState;
      },
      hasFocus: () => state.focused,
      addEventListener: input.addEventListener,
      removeEventListener: input.removeEventListener,
    },
    addEventListener: page.addEventListener,
    removeEventListener: page.removeEventListener,
  };
  return { clock: clock.clock, advance: clock.advance, input, page, state, window: seenWindow };
}

function json(body: unknown): Response {
  return new Response(JSON.stringify(body), { status: 200, headers: { "content-type": "application/json" } });
}

function decodeUnary(bytes: Uint8Array): Record<string, unknown> {
  return bytes.byteLength === 0 ? {} : JSON.parse(new TextDecoder().decode(bytes));
}

// decodeEnvelope reads the one message of a streamed request: a flag byte, a 4-byte length, and the JSON payload.
function decodeEnvelope(bytes: Uint8Array): Record<string, unknown> {
  const length = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength).getUint32(1);
  return JSON.parse(new TextDecoder().decode(bytes.subarray(5, 5 + length)));
}

function envelope(flag: number, message: object): Uint8Array {
  const payload = new TextEncoder().encode(JSON.stringify(message));
  const bytes = new Uint8Array(5 + payload.byteLength);
  bytes[0] = flag;
  new DataView(bytes.buffer).setUint32(1, payload.byteLength);
  bytes.set(payload, 5);
  return bytes;
}

function row(init: Partial<Row> & Pick<Row, "key">): Row {
  return {
    putOff: false,
    tool: "",
    id: init.key,
    kind: "pane",
    label: init.key,
    project: "/work/app",
    host: "box",
    state: "working",
    summary: "",
    question: "",
    questionHash: "",
    changed: 0,
    seen: 0,
    unseen: false,
    archived: false,
    archiveKind: "none",
    archiveId: "",
    ...init,
  };
}

// Inbox order: a (api), d (archive), c (docs), b (web), each in its own project's card, the projects by name.
function fixture(): Row[] {
  return [
    row({
      key: "a",
      archiveId: "sess-a",
      label: "build green",
      project: "/work/api",
      state: "waiting",
      question: "Ship it?",
      summary: "build green",
      changed: 300,
      seen: 100,
      unseen: true,
    }),
    row({
      key: "c",
      label: "wrote the guide",
      project: "/work/docs",
      host: "laptop",
      state: "done",
      summary: "wrote the guide",
      changed: 150,
      seen: 50,
      unseen: true,
    }),
    row({ key: "b", label: "bundling", project: "/work/web", state: "working", summary: "bundling", changed: 200, seen: 200 }),
    row({
      key: "d",
      label: "old",
      project: "/work/archive",
      state: "done",
      summary: "finished last week",
      changed: 10,
      seen: 10,
    }),
  ];
}

async function mount(container: HTMLElement, props: Props): Promise<void> {
  await act(() => {
    render(
      <App
        rows={props.rows}
        now={props.now}
        clients={props.clients}
        seenClock={props.seen.clock}
        seenWindow={props.seen.window}
        host={props.host}
        onViewing={props.onViewing}
      />,
      container,
    );
  });
}

// withApp mounts the app over a fake server in a fresh DOM and runs check. The app is unmounted, its streams closed and
// the DOM removed when the test ends, or as soon as signal aborts if it times out first, so the app never runs on into
// the next test (see teardownOnce).
async function withApp(
  signal: AbortSignal,
  props: Partial<Omit<Props, "clients" | "seen">>,
  check: (container: HTMLElement, fake: FakeServer) => void | Promise<void>,
  width?: number,
): Promise<void> {
  const window = installTestDom();
  if (width !== undefined) {
    window.innerWidth = width;
  }
  const container = document.createElement("div");
  document.body.append(container);
  const fake = new FakeServer();
  const teardown = teardownOnce(signal, async () => {
    await act(() => {
      render(null, container);
    });
    fake.closeStreams();
    container.remove();
    await removeTestDom(window);
  });
  try {
    await mount(container, { rows: fixture(), now, clients: fake.clients, seen: fake.seen, ...props });
    await check(container, fake);
  } finally {
    await teardown();
  }
}

// until waits as testwait's until does, with each pause run inside act, so the renders it lets through are applied.
function until(signal: AbortSignal, check: () => boolean, what: string): Promise<void> {
  return waitUntil(signal, check, what, { step: () => act(pause) });
}

// untilTurn waits as until does, but each round steps by turn inside act, so the wait reads no clock and arms no timer.
// sentTextIn is the pane, host and text of the send-text a message carries, which the test asserts it is.
function sentTextIn(message: ClientMessage): { pane: string; host: string; text: string } {
  assert.ok(message.body.case === "sendText", "the message is a send_text");
  const { pane, host, text } = message.body.value;
  return { pane, host, text };
}

// sayIn is the id, text and prompt id of the say a message carries, which the test asserts it is.
function sayIn(message: ClientMessage): { id: string; text: string; promptId: string } {
  assert.ok(message.body.case === "say", "the message is a say");
  const { id, text, promptId } = message.body.value;
  return { id, text, promptId };
}

function untilTurn(signal: AbortSignal, check: () => boolean, what: string): Promise<void> {
  return waitUntil(signal, check, what, { step: () => act(turn) });
}

// settle lets pending promises run, so a write the test expects to be absent has time to start.
async function settle(): Promise<void> {
  await act(() => new Promise((resolve) => setTimeout(resolve, 10)));
}

async function pressIn(element: Element, key: string, modifiers: KeyboardEventInit = {}): Promise<KeyboardEvent> {
  const event = new KeyboardEvent("keydown", { key, bubbles: true, cancelable: true, ...modifiers });
  await act(() => {
    element.dispatchEvent(event);
  });
  return event;
}

async function typeInto(box: HTMLTextAreaElement, text: string): Promise<void> {
  await act(() => {
    box.value = text;
    box.dispatchEvent(new Event("input", { bubbles: true }));
  });
}

// composer is the reply box the cursor's row shows: each row keeps its own, and only the cursor's is not hidden.
function composer(container: HTMLElement): HTMLTextAreaElement {
  const box = container.querySelector<HTMLTextAreaElement>(".reply:not([hidden]) textarea");
  assert.ok(box, "the reader has a composer");
  return box;
}

// composerSendButton is the send button of the reply box the cursor's row shows.
function composerSendButton(container: HTMLElement): HTMLButtonElement {
  const button = container.querySelector<HTMLButtonElement>('.reply:not([hidden]) button[aria-label="send"]');
  assert.ok(button, "the reply box has a send button");
  return button;
}

// toneOf is the state line's tone the dock around a reply box carries as data-state.
function toneOf(box: HTMLTextAreaElement): string {
  return box.closest(".dock-box")?.getAttribute("data-state") ?? "";
}

function readerText(container: HTMLElement): string {
  return container.querySelector(".reader")?.textContent ?? "";
}

// readerHead is the title row the cursor's reader opens with, or null when that reader draws none.
function readerHead(container: HTMLElement): Element | null {
  return container.querySelector('section[aria-label="reader"] > .convo-head > .title-row');
}

// pinnedHead is the title row the pinned reader opens with, or null when no row is pinned.
function pinnedHead(container: HTMLElement): Element | null {
  return container.querySelector('section[aria-label="pinned reader"] > .convo-head > .title-row');
}

// dockBox is the box of the dock a reader column shows: the visible dock under the column's reader, or null. Its state
// line says the row's state.
function dockBox(container: HTMLElement, section = "reader"): Element | null {
  return container.querySelector(`section[aria-label="${section}"] .send > div:not([hidden]) .dock-box`);
}

// dockWord is the word of the state line the column's dock draws, or empty when the column draws no dock.
function dockWord(container: HTMLElement, section = "reader"): string {
  return dockBox(container, section)?.querySelector(".statebar .word")?.textContent ?? "";
}

// crumbTexts are the labels of a title row's crumbs, in order: the directory's label first, the page's label last. The
// mark is not a label.
function crumbTexts(head: Element | null): string[] {
  return Array.from(head?.querySelectorAll(".crumbs .crumb") ?? [], (crumb) => crumb.textContent ?? "");
}

// readerNote is the working note under the cursor's reader, or null when that column draws none.
function readerNote(container: HTMLElement): Element | null {
  return container.querySelector('[aria-label="reader"] .work-note');
}

// noteWords is true when a reader section's text holds the working note's words, which no reader draws now.
function noteWords(section: Element | null): boolean {
  const text = section?.textContent ?? "";
  return text.includes("lands at Claude's next step") || text.includes("last turn ended");
}

// sectionChildren names each child of a reader section as its tag and first class, in order: a head, a conversation
// and a foot is ["header.head", "div.reader", "div.send"].
function sectionChildren(section: Element | null): string[] {
  return Array.from(section?.children ?? [], (child) => `${child.tagName.toLowerCase()}.${child.classList[0]}`);
}

// queueTexts is the text of each message in the cursor's foot queue, oldest first, without its tag.
function queueTexts(container: HTMLElement): string[] {
  return Array.from(
    container.querySelectorAll('[aria-label="reader"] .send .tray-row .text'),
    (text) => text.textContent ?? "",
  );
}

// pinnedQueueTexts is the text of each message in the pinned foot queue, oldest first, without its tag.
function pinnedQueueTexts(container: HTMLElement): string[] {
  return Array.from(
    container.querySelectorAll('[aria-label="pinned reader"] .send .tray-row .text'),
    (text) => text.textContent ?? "",
  );
}

// sendingRows are the sending rows a column's reader draws: the cursor's by default, or the one named, such as
// "pinned reader".
function sendingRows(container: HTMLElement, column = "reader"): Element[] {
  return Array.from(container.querySelectorAll(`[aria-label="${column}"] .sending-row`));
}

// ordinaryPromptRows are the prompt rows a column's reader draws for stored prompts, with no sending row among them.
function ordinaryPromptRows(container: HTMLElement, column = "reader"): Element[] {
  return Array.from(container.querySelectorAll(`[aria-label="${column}"] .reader > .t:not(.sending-row) .you`));
}

// sendingMark is the label of the sending block a sending row draws, or null when the element holds none.
function sendingMark(row: Element): string | null {
  return row.querySelector(".block.pending .label")?.textContent ?? null;
}

// workingPane is the pane a stream sends while it runs a tool. The tool started at 940, a minute before the test's
// now of 1000, and the last turn ended at 700, five minutes before it.
function workingPane(tool: string) {
  return {
    id: "a",
    state: "working",
    claudeSession: "5e0e0000-0000-4000-8000-000000000001",
    tool: JSON.stringify({ id: "t1", name: tool, input: "ls", start: 940 }),
    changed: "900",
    lastTurnEnd: "700",
  };
}

const paneRow = row({
  key: "a",
  label: "build green",
  state: "waiting",
  question: "Ship it?",
  changed: 300,
  seen: 100,
  unseen: true,
});

const sessionRow = row({
  key: "s1",
  id: "s1",
  archiveId: "s1",
  kind: "session",
  archiveKind: "session",
  label: "notes",
  project: "",
  host: "",
  state: "working",
  changed: 30,
  seen: 30,
});

async function press(key: string, modifiers: KeyboardEventInit = {}): Promise<KeyboardEvent> {
  const event = new KeyboardEvent("keydown", { key, cancelable: true, ...modifiers });
  await act(() => {
    document.dispatchEvent(event);
  });
  return event;
}

async function pressEach(keys: string[]): Promise<void> {
  for (const key of keys) {
    await press(key);
  }
}

async function typeFilter(container: HTMLElement, text: string): Promise<void> {
  if (container.querySelector(".inbox-search input") === null) {
    await nav.control('button[aria-label="Search conversations"]');
  }
  const input = filterInput(container);
  await act(() => {
    input.value = text;
    input.dispatchEvent(new Event("input", { bubbles: true }));
  });
}

function filterInput(container: HTMLElement): HTMLInputElement {
  const input = container.querySelector<HTMLInputElement>(".inbox-search input");
  assert.ok(input, "the filter input is rendered");
  return input;
}

function rowKeys(container: HTMLElement): string[] {
  return [...container.querySelectorAll(".row[data-key]")].map((element) => element.getAttribute("data-key") ?? "");
}

function cursorKey(container: HTMLElement): string | null {
  return container.querySelector(".row.cur")?.getAttribute("data-key") ?? null;
}

// askNote is the Ask's error note, or "" when the Ask draws none.
function askNote(container: HTMLElement): string {
  return container.querySelector(".ask p.inote.error")?.textContent ?? "";
}

function alertTexts(container: HTMLElement): string[] {
  return [...container.querySelectorAll('[role="alert"]')].map((element) => element.textContent ?? "");
}

function rowElement(container: HTMLElement, key: string): Element {
  const element = container.querySelector(`[data-key="${key}"]`);
  assert.ok(element, `row ${key} is rendered`);
  return element;
}

// listChildren names the children of the list in order by class: the top block, then the rows.
function listChildren(container: HTMLElement): string[] {
  const list = container.querySelector(".list");
  assert.ok(list !== null, "the list is rendered");
  return [...list.children].map((element) => element.getAttribute("class") ?? "");
}

// inboxChildren names the children of the inbox, in order by class.
function inboxChildren(container: HTMLElement): string[] {
  const inbox = container.querySelector(".list > nav.inbox");
  assert.ok(inbox !== null, "the inbox is inside the list");
  return [...inbox.children].map((element) => element.getAttribute("class") ?? "");
}

// outsideList names the elements the selector matches that sit outside the list, by class.
function outsideList(container: HTMLElement, selector: string): string[] {
  return [...container.querySelectorAll(selector)]
    .filter((element) => element.closest(".list") === null)
    .map((element) => element.getAttribute("class") ?? "");
}

// chipTexts is the text of each option chip the row draws, in order. Round 6's row draws none, so this is empty.
function chipTexts(container: HTMLElement, key: string): string[] {
  return [...rowElement(container, key).querySelectorAll(".opts > .opt")].map((chip) => chip.textContent ?? "");
}

// answerLine is the green line a landed answer leaves on the row, or null when the row shows none.
function answerLine(container: HTMLElement, key: string): string | null {
  return rowElement(container, key).querySelector(".ans")?.textContent ?? null;
}

test("Esc in the filter clears it, closes it and blurs it", (t) =>
  withApp(t.signal, {}, async (container) => {
    await nav.control('button[aria-label="Search conversations"]');
    await typeFilter(container, "docs");
    assert.deepEqual(rowKeys(container), ["c"]);
    await pressIn(filterInput(container), "Escape");
    assert.equal(container.querySelector(".inbox-search") === null, true, "Escape closes the search field");
    assert.equal(document.activeElement?.tagName === "INPUT", false, "the field is not focused");
    assert.deepEqual(rowKeys(container), ["a", "d", "c", "b"]);
    await nav.control('button[aria-label="Search conversations"]');
    assert.equal(filterInput(container).value, "", "the reopened field is empty");
  }));

test("the filter keeps rows whose fields contain every typed word, case-insensitively", (t) =>
  withApp(t.signal, {}, async (container) => {
    await nav.control('button[aria-label="Search conversations"]');
    await typeFilter(container, "API WAITING");
    assert.deepEqual(rowKeys(container), ["a"]);
    await typeFilter(container, "archive done");
    assert.deepEqual(rowKeys(container), ["d"]);
    await typeFilter(container, "build");
    assert.deepEqual(rowKeys(container), ["a"]);
    await typeFilter(container, "laptop");
    assert.deepEqual(rowKeys(container), ["c"]);
    await typeFilter(container, "");
    assert.deepEqual(rowKeys(container), ["a", "d", "c", "b"]);
  }));

test("modifier keys leave the cursor alone", (t) =>
  withApp(t.signal, {}, async (container) => {
    await press("j", { ctrlKey: true });
    await press("j", { metaKey: true });
    await press("j", { altKey: true });
    await press("G", { ctrlKey: true });
    assert.equal(cursorKey(container), "a");
  }));

test("u outside the filter changes nothing", (t) =>
  withApp(t.signal, {}, async (container, fake) => {
    await press("u");
    assert.equal(cursorKey(container), "a");
    assert.deepEqual(rowKeys(container), ["a", "d", "c", "b"]);
    assert.equal(container.querySelector('[role="dialog"][aria-label="Keys"]') === null, true);
    assert.equal(container.querySelector(".inbox-search") === null, true, "no search field opened");
    await settle();
    assert.equal(fake.callsTo(markPanePath).length, 0, "no seen was written");
  }));

test("the cursor keeps its row across new rows and clamps when its row leaves", (t) =>
  withApp(t.signal, {}, async (container, fake) => {
    await nav.rowAt(1);
    await nav.rowAt(1);
    assert.equal(cursorKey(container), "c");

    const added = row({ key: "e", label: "new", state: "waiting", changed: 900, seen: 1, unseen: true });
    await mount(container, { rows: [...fixture(), added], now, clients: fake.clients, seen: fake.seen });
    assert.equal(cursorKey(container), "c");

    await mount(container, { rows: fixture().filter((item) => item.key !== "c"), now, clients: fake.clients, seen: fake.seen });
    assert.equal(cursorKey(container), "b");
  }));

test("an unmoved cursor keeps its row when a row sorts in above it", (t) =>
  withApp(t.signal, {}, async (container, fake) => {
    assert.equal(cursorKey(container), "a");
    const added = row({ key: "e", label: "new", state: "waiting", changed: 900, seen: 1, unseen: true });
    await mount(container, { rows: [...fixture(), added], now, clients: fake.clients, seen: fake.seen });
    assert.equal(cursorKey(container), "a");
  }));

test("a clamped cursor keeps the row it moved to", (t) =>
  withApp(t.signal, {}, async (container, fake) => {
    await nav.rowAt(1);
    await nav.rowAt(1);
    assert.equal(cursorKey(container), "c");
    await mount(container, { rows: fixture().filter((item) => item.key !== "c"), now, clients: fake.clients, seen: fake.seen });
    assert.equal(cursorKey(container), "b");
    const added = row({ key: "e", label: "new", state: "waiting", changed: 900, seen: 1, unseen: true });
    await mount(container, { rows: [...fixture().filter((item) => item.key !== "c"), added], now, clients: fake.clients, seen: fake.seen });
    assert.equal(cursorKey(container), "b");
  }));

test("only unseen rows carry the unseen mark", (t) =>
  withApp(t.signal, {}, (container) => {
    const marked = [...container.querySelectorAll("[data-unseen]")].map((element) => element.getAttribute("data-key"));
    assert.deepEqual(marked, ["a", "c"]);
    assert.equal(rowElement(container, "b").hasAttribute("data-unseen"), false);
    assert.equal(rowElement(container, "d").hasAttribute("data-unseen"), false);
  }));

test("a row shows its label as its title, its age, and its reply text led by a question mark, and no directory", (t) =>
  withApp(t.signal, {}, (container) => {
    const element = rowElement(container, "a");
    assert.equal(element.querySelector(".title")?.textContent, "build green");
    assertNone(element.querySelector(".title-dir"), "the row draws no directory");
    assert.equal(element.querySelector(".label") === null && element.querySelector(".proj") === null, true, "no label or project span");
    assert.equal(element.querySelector(".age")?.textContent, "11m");
    assert.equal(element.querySelector(".l2")?.textContent, "Ship it?", "the question is the second line");
    assert.ok(element.querySelector(".l2.asks svg"), "the question is led by a question mark");
  }));

// stateRows has a row in each state a row can carry, one waiting with a question, one without, and two seen.
function stateRows(): Row[] {
  return [
    row({ key: "q", state: "waiting", question: "Ship it?", changed: 300, seen: 300 }),
    row({ key: "w", state: "waiting", changed: 250, seen: 250 }),
    row({ key: "k", state: "working", changed: 200, seen: 200 }),
    row({ key: "d", state: "done", changed: 150, seen: 150 }),
    row({ key: "i", state: "interrupted", changed: 100, seen: 100 }),
  ];
}

test("a waiting row with a question leads its second line with a question mark, and no row draws a type tag", (t) =>
  withApp(t.signal, { rows: stateRows() }, (container) => {
    const leadsWithMark = (key: string) => rowElement(container, key).querySelector(".l2.asks svg") !== null;
    assert.equal(leadsWithMark("q"), true, "a waiting row with a question");
    assert.equal(leadsWithMark("w"), false, "a waiting row without one");
    assertNone(container.querySelector(".ty"), "no row draws a type tag");
  }));

test("no row draws a state element, and no row's title holds its state word", (t) =>
  withApp(t.signal, { rows: stateRows() }, (container) => {
    const rows = [...container.querySelectorAll("[data-row]")];
    assert.equal(
      rows.some((element) => element.querySelector(".state") !== null),
      false,
      "no row draws a .state element",
    );
    for (const [key, word] of [
      ["k", "working"],
      ["d", "done"],
      ["i", "interrupted"],
    ]) {
      assert.equal(rowElement(container, key).querySelector(".title")?.textContent?.includes(word), false, `row ${key} has no ${word}`);
    }
  }));

test("each row's glyph carries its state", (t) =>
  withApp(t.signal, { rows: stateRows() }, (container) => {
    const glyphOf = (key: string) => rowElement(container, key).querySelector("svg.glyph")?.getAttribute("data-state") ?? null;
    assert.equal(glyphOf("q"), "waiting");
    assert.equal(glyphOf("k"), "working");
    assert.equal(glyphOf("d"), "done");
    assert.equal(glyphOf("i"), "interrupted");
  }));

test("a row's conversation summary runs two lines, whether the row is unseen or seen", (t) =>
  withApp(
    t.signal,
    {
      rows: [
        row({ key: "u", kind: "session", label: "u", state: "done", conversationSummary: "unseen summary", changed: 20, seen: 10, unseen: true }),
        row({ key: "v", kind: "session", label: "v", state: "done", conversationSummary: "seen summary", changed: 5, seen: 5 }),
      ],
    },
    (container) => {
      assert.equal(rowElement(container, "u").querySelector(".l2")?.getAttribute("class"), "l2 two", "u is unseen");
      assert.equal(rowElement(container, "v").querySelector(".l2")?.getAttribute("class"), "l2 two", "v is seen");
    },
  ));

test("a session row that is not waiting shows its summary, not its question", (t) =>
  withApp(t.signal,
    {
      rows: [row({ key: "s", kind: "session", state: "working", question: "stale?", conversationSummary: "compiling" })],
    },
    (container) => {
      assert.equal(rowElement(container, "s").querySelector(".l2")?.textContent, "compiling", "only a waiting row shows its question");
    },
  ));

test("reply text renders as text, never as markup", (t) =>
  withApp(t.signal,
    {
      rows: [row({ key: "x", kind: "session", state: "working", conversationSummary: "<script>alert(1)</script> and <img src=x onerror=alert(1)>" })],
    },
    (container) => {
      assert.equal(container.querySelector("script") === null, true);
      assert.equal(container.querySelector("img") === null, true);
      assert.equal(
        rowElement(container, "x").querySelector(".l2")?.textContent,
        "<script>alert(1)</script> and <img src=x onerror=alert(1)>",
      );
    },
  ));

test("the head, the chips, the rows and the foot sit inside the list, in that order, and no head block is outside it", (t) =>
  withApp(t.signal, {}, (container) => {
    assert.deepEqual(listChildren(container), ["inbox"]);
    assert.deepEqual(inboxChildren(container), ["inbox-head", "inbox-attn", "inbox-rows", "inbox-foot"]);
    assert.deepEqual(outsideList(container, ".inbox-head, .inbox-foot"), []);
  }));

test("a failed write's line shows in the list, under the head and its chips and above the rows, as round 6 draws it", (t) =>
  withApp(t.signal, {}, async (container, fake) => {
    fake.failNext.add(markPanePath);
    await nav.markSeen();
    await until(t.signal, () => container.querySelector('[role="alert"]') !== null, "the seen failure line");
    assert.deepEqual(inboxChildren(container), ["inbox-head", "inbox-attn", "inote error", "inbox-rows", "inbox-foot"]);
    assert.deepEqual(outsideList(container, ".error"), []);
  }));

test("no error line shows when nothing failed", (t) =>
  withApp(t.signal, {}, (container) => {
    assert.equal(container.querySelector('[role="alert"]') === null, true);
  }));

test("the brand draws the Vada ribbon and wordmark hidden from assistive tech", (t) =>
  withApp(t.signal, {}, (container) => {
    assert.equal(container.querySelector(".inbox-head > svg.mark")?.getAttribute("viewBox"), "22 120 316 188");
    assert.equal(container.querySelector(".inbox-head > svg.mark")?.getAttribute("aria-hidden"), "true");
    assert.equal(container.querySelector(".inbox-head > svg.mark")?.getAttribute("style"), null);
    assert.equal(container.querySelector(".inbox-head .wordmark")?.getAttribute("aria-hidden"), "true");
    assert.equal(container.querySelectorAll(".inbox-head > svg.mark > path").length, 6);
  }));

test("the brand reads Vada, and holds the New button", (t) =>
  withApp(t.signal, { rows: [] }, (container) => {
    assert.equal(container.querySelector(".inbox-head")?.textContent, "VadaNew", "the head holds the name and the New button");
  }));

test("NewPanel: no control in the page reads Ask", (t) =>
  withApp(t.signal, {}, (container) => {
    const labels = [...container.querySelectorAll("button")].map((button) =>
      [button.textContent, button.getAttribute("aria-label"), button.title].join(" "),
    );
    assert.deepEqual(
      labels.filter((label) => /\bAsk\b/.test(label)),
      [],
      "no button reads Ask",
    );
  }));

test("NewPanel: the head's New button has a plus icon and the tip Start a session, or find one", (t) =>
  withApp(t.signal, {}, (container) => {
    const button = newButton(container);
    assert.equal(button.getAttribute("title"), "Start a session, or find one");
    assert.equal(button.querySelector("svg.icon > path")?.getAttribute("d"), "M8 3v10M3 8h10");
    assert.equal(button.querySelector("svg")?.getAttribute("aria-hidden"), "true");
  }));

test("the cursor's pane row opens its conversation, and the reader shows the streamed reply as text", (t) =>
  withApp(t.signal, {}, async (container, fake) => {
    await until(t.signal, () => fake.callsTo(paneWatchPath).length === 1, "the pane stream");
    const [stream] = fake.callsTo(paneWatchPath);
    assert.equal(stream.body.pane, "a");
    fake.emit(stream, {
      transcript: "t1",
      seq: "1",
      reset: true,
      items: [{ kind: "reply", text: "the streamed reply" }],
    });
    await until(t.signal, () => readerText(container).includes("the streamed reply"), "the streamed reply");
  }));

test("a cursor's pane stream that fails keeps its reply drawn and says why it is not updating", (t) =>
  withApp(t.signal, {}, async (container, fake) => {
    await until(t.signal, () => fake.callsTo(paneWatchPath).length === 1, "the pane stream");
    const [stream] = fake.callsTo(paneWatchPath);
    fake.emit(stream, { transcript: "t1", seq: "1", reset: true, items: [{ kind: "reply", text: "the streamed reply" }] });
    await until(t.signal, () => readerText(container).includes("the streamed reply"), "the streamed reply");
    fake.fail(stream, "unavailable", "pane sends unreadable");
    await until(
      t.signal,
      () => container.querySelector(".reader-failing")?.textContent === "not updating: pane sends unreadable. Trying again.",
      "the failing line",
    );
    assert.equal(readerText(container).includes("the streamed reply"), true, "the held reply stays drawn");
  }));

test("the cursor's reader opens on the title row: no back button at the desk, the crumb of the label, and its state on the dock", (t) =>
  withApp(t.signal, { rows: [paneRow] }, (container) => {
    assert.equal(
      container.querySelector('section[aria-label="reader"]')?.firstElementChild?.getAttribute("class"),
      "convo-head",
    );
    assert.equal(readerHead(container)?.getAttribute("class"), "title-row");
    assertNone(readerHead(container)?.querySelector(".back"), "the inbox is beside it, so there is no back");
    assert.deepEqual(crumbTexts(readerHead(container)), ["app", "build green"]);
    assert.equal(dockWord(container), "waiting on you");
    assert.equal(dockBox(container)?.querySelector(".statebar .clock") === null, true);
  }));

test("a session's conversation draws the title row: no back button at the desk, the crumb of the session's label, and its state on the dock with no tool", (t) =>
  withApp(t.signal, { rows: [sessionRow] }, (container) => {
    assert.equal(readerHead(container)?.getAttribute("class"), "title-row");
    assertNone(readerHead(container)?.querySelector(".back"), "the inbox is beside it, so there is no back");
    assert.deepEqual(crumbTexts(readerHead(container)), ["notes"]);
    assert.equal(dockWord(container), "working");
    assert.equal(dockBox(container)?.querySelector(".statebar .name") === null, true);
  }));

test("a working pane's delta puts its tool and time on the dock's line, and draws no note under the reader", (t) =>
  withApp(t.signal, {}, async (container, fake) => {
    await until(t.signal, () => fake.callsTo(paneWatchPath).length === 1, "the pane stream");
    const [stream] = fake.callsTo(paneWatchPath);
    fake.emit(stream, { transcript: "t1", seq: "1", reset: true, items: [], state: { pane: workingPane("Bash") } });
    await until(t.signal, () => dockWord(container) === "working", "the working line");
    assert.equal(dockBox(container)?.querySelector(".statebar .name")?.textContent, "Shell");
    assert.equal(dockBox(container)?.querySelector(".statebar .clock")?.textContent, "1:00");
    assert.equal(readerNote(container) === null, true, "the cursor's reader draws no working note");
    assert.equal(noteWords(container.querySelector('section[aria-label="reader"]')), false, "the reader's text names no note");
    assert.equal(container.querySelector(".work-line") === null, true, "no work line is drawn");
  }));

test("a later delta whose pane is done draws no working note", (t) =>
  withApp(t.signal, {}, async (container, fake) => {
    await until(t.signal, () => fake.callsTo(paneWatchPath).length === 1, "the pane stream");
    const [stream] = fake.callsTo(paneWatchPath);
    fake.emit(stream, { transcript: "t1", seq: "1", reset: true, items: [], state: { pane: workingPane("Bash") } });
    await until(t.signal, () => dockBox(container)?.querySelector(".statebar .name")?.textContent === "Shell", "the working tool");
    fake.emit(stream, {
      transcript: "t1",
      seq: "2",
      items: [],
      state: { pane: { id: "a", state: "done", tool: "", changed: "1000", lastTurnEnd: "1000" } },
    });
    await until(t.signal, () => dockWord(container) === "done", "the done line");
    assert.equal(dockBox(container)?.querySelector(".statebar .name") === null, true);
    assert.equal(readerNote(container) === null, true, "the cursor's reader draws no working note");
  }));

test("DockState: a working pane's head draws no state word or pill, and its dock's line reads working", (t) =>
  withApp(t.signal, {}, async (container, fake) => {
    await until(t.signal, () => fake.callsTo(paneWatchPath).length === 1, "the pane stream");
    const [stream] = fake.callsTo(paneWatchPath);
    fake.emit(stream, { transcript: "t1", seq: "1", reset: true, items: [], state: { pane: workingPane("Bash") } });
    await until(t.signal, () => dockWord(container) === "working", "the working line");
    assert.equal(readerHead(container)?.querySelector(".state") === null, true, "the head draws no state word");
    assert.equal(readerHead(container)?.querySelector(".pill") === null, true, "the head draws no pill");
  }));

test("DockState: a waiting row's head draws no state word or pill, and its dock's line reads waiting on you", (t) =>
  withApp(t.signal, { rows: [paneRow] }, (container) => {
    assert.equal(readerHead(container)?.querySelector(".state") === null, true, "the head draws no state word");
    assert.equal(readerHead(container)?.querySelector(".pill") === null, true, "the head draws no pill");
    assert.equal(dockWord(container), "waiting on you");
  }));

test("moving the cursor to a session row aborts the pane's stream and opens the session's", (t) =>
  withApp(t.signal, { rows: [paneRow, sessionRow] }, async (container, fake) => {
    await until(t.signal, () => fake.callsTo(paneWatchPath).length === 1, "the pane stream");
    const [pane] = fake.callsTo(paneWatchPath);
    await nav.rowAt(1);
    assert.equal(cursorKey(container), "s1");
    assert.equal(pane.signal.aborted, true, "the pane stream was aborted");
    await until(t.signal, () => fake.callsTo(sessionWatchPath).length === 1, "the session stream");
    assert.equal(fake.callsTo(sessionWatchPath)[0].body.id, "s1");
  }));

test("leaving the page stops the cursor's stream", (t) =>
  withApp(t.signal, {}, async (container, fake) => {
    await until(t.signal, () => fake.callsTo(paneWatchPath).length === 1, "the pane stream");
    const [stream] = fake.callsTo(paneWatchPath);
    await act(() => {
      render(null, container);
    });
    assert.equal(stream.signal.aborted, true, "the stream was aborted on unmount");
  }));

test("Enter in the composer sends the text to the pane as a send_text through Inbox.Send", (t) =>
  withApp(t.signal, {}, async (container, fake) => {

    const box = composer(container);
    assert.equal(document.activeElement === box, true);
    await typeInto(box, "keep going");
    await pressIn(box, "Enter");
    await until(t.signal, () => fake.inbox.messages.length === 1, "the send");
    assert.deepEqual(sentTextIn(fake.inbox.messages[0]), { pane: "a", host: "box", text: "keep going" });
    await until(t.signal, () => box.value === "", "the sent draft cleared");
  }));

test("a click on the send button sends the cursor's text once as a send_text through Inbox.Send", (t) =>
  withApp(t.signal, {}, async (container, fake) => {

    const box = composer(container);
    await typeInto(box, "keep going");
    await act(() => {
      composerSendButton(container).dispatchEvent(clickEvent());
    });
    await until(t.signal, () => fake.inbox.messages.length === 1, "the send");
    await settle();
    assert.equal(fake.inbox.messages.length, 1, "the click sent once");
    assert.deepEqual(sentTextIn(fake.inbox.messages[0]), { pane: "a", host: "box", text: "keep going" });
    await until(t.signal, () => box.value === "", "the sent draft cleared");
  }));

test("the cursor's reader is its head, its conversation and its foot, and nothing else", (t) =>
  withApp(t.signal, {}, async (container, fake) => {
    await untilTurn(t.signal, () => fake.callsTo(paneWatchPath).length === 1, "the pane stream");
    assert.deepEqual(sectionChildren(container.querySelector('section[aria-label="reader"]')), [
      "div.convo-head",
      "div.reader",
      "div.send",
    ]);
  }));

test("the pinned reader is its head, its conversation and its foot, and nothing else", (t) =>
  withApp(t.signal, {}, async (container, fake) => {
    await untilTurn(t.signal, () => fake.callsTo(paneWatchPath).length === 1, "the cursor's stream");
    await nav.togglePin();
    await untilTurn(t.signal, () => fake.callsTo(paneWatchPath).length === 2, "the pinned stream");
    assert.deepEqual(sectionChildren(container.querySelector('section[aria-label="pinned reader"]')), [
      "div.convo-head",
      "div.reader",
      "div.send",
    ]);
  }));

test("the cursor's queued messages dock in its foot, oldest first, and draw nowhere in its reader", (t) =>
  withApp(t.signal, {}, async (container, fake) => {
    await until(t.signal, () => fake.callsTo(paneWatchPath).length === 1, "the pane stream");
    const [stream] = fake.callsTo(paneWatchPath);
    fake.emit(stream, {
      transcript: "t1",
      seq: "1",
      reset: true,
      items: [{ kind: "reply", text: "a reply" }],
      state: {
        waiting: [
          { text: "first waiting", canceled: false },
          { text: "second waiting", canceled: true },
        ],
      },
    });
    await until(t.signal, () => queueTexts(container).length === 2, "the queued messages");
    assert.deepEqual(queueTexts(container), ["first waiting", "second waiting"]);
    assert.equal(container.querySelectorAll('[aria-label="reader"] .send .tray-row.cancelled').length, 1);
    const reader = container.querySelector('[aria-label="reader"] > .reader')?.textContent ?? "";
    assert.equal(reader.includes("first waiting"), false, "the reader draws no queued message");
    assert.equal(reader.includes("second waiting"), false, "the reader draws no canceled message");
    assert.ok(reader.includes("a reply"));
  }));

test("a row's queued messages draw in no other foot: the pin keeps its own, and a hidden composer shows none", (t) =>
  withApp(t.signal, {}, async (container, fake) => {
    await until(t.signal, () => fake.callsTo(paneWatchPath).length === 1, "the cursor's stream");
    await nav.togglePin();
    await until(t.signal, () => fake.callsTo(paneWatchPath).length === 2, "the pinned stream");
    const [, pinnedStream] = fake.callsTo(paneWatchPath);
    fake.emit(pinnedStream, {
      transcript: "t1",
      seq: "1",
      reset: true,
      items: [],
      state: { waiting: [{ text: "pinned waiting", canceled: false }] },
    });
    await until(t.signal, () => pinnedQueueTexts(container).length === 1, "the pinned queue");

    await nav.rowAt(1);
    assert.equal(cursorKey(container), "d");
    await until(t.signal, () => fake.callsTo(paneWatchPath).some((call) => call.body.pane === "d"), "the cursor's stream on d");
    const cursorStream = fake.callsTo(paneWatchPath).find((call) => call.body.pane === "d");
    assert.ok(cursorStream !== undefined, "the cursor's stream on d");
    fake.emit(cursorStream, {
      transcript: "t2",
      seq: "1",
      reset: true,
      items: [],
      state: { waiting: [{ text: "d waiting", canceled: false }] },
    });
    await until(t.signal, () => queueTexts(container).includes("d waiting"), "d's queue");
    assert.deepEqual(queueTexts(container), ["d waiting"], "only d's composer draws d's queue");
    assert.deepEqual(pinnedQueueTexts(container), ["pinned waiting"]);
    assert.equal(container.querySelector(".reply[hidden] .tray") === null, true, "a's hidden composer draws no tray");
  }));

test("Enter in a session's composer sends the text as a say through Inbox.Send, with a prompt id", (t) =>
  withApp(t.signal, { rows: [sessionRow] }, async (container, fake) => {

    const box = composer(container);
    await typeInto(box, "keep going");
    await pressIn(box, "Enter");
    await until(t.signal, () => fake.inbox.messages.length === 1, "the say");
    const [say] = fake.inbox.messages.map(sayIn);
    assert.equal(say.id, "s1");
    assert.equal(say.text, "keep going");
    assert.match(say.promptId, /^[0-9a-f-]{36}$/);
  }));

const sendUnknownNote = "No answer from the server. It may have been sent: check the conversation before sending again.";

test("a message sent to a headless session draws at once as a sending row, and its stored prompt replaces it", (t) =>
  withApp(t.signal, { rows: [{ ...sessionRow, state: "done" }] }, async (container, fake) => {
    await untilTurn(t.signal, () => fake.callsTo(sessionWatchPath).length === 1, "the session stream");
    const [stream] = fake.callsTo(sessionWatchPath);
    fake.emit(stream, { transcript: "t1", seq: "1", reset: true, items: [] });
    const releaseSay = fake.holdNext(sayPath);

    await typeInto(composer(container), "keep going");
    await pressIn(composer(container), "Enter");
    await untilTurn(t.signal, () => fake.inbox.messages.length === 1, "the say");
    const [say] = fake.inbox.messages.map(sayIn);
    assert.equal(sendingRows(container).length, 1, "the row draws while the say is pending");
    assert.equal(sendingRows(container)[0].textContent?.includes("keep going"), true, "the row holds the text");
    assert.equal(sendingMark(sendingRows(container)[0]), "SENDING", "the row is marked sending");

    releaseSay();
    await untilTurn(t.signal, () => composer(container).value === "", "the say was answered");
    assert.equal(sendingRows(container).length, 1, "the row stays until the stored prompt arrives");

    fake.emit(stream, {
      transcript: "t1",
      seq: "2",
      reset: false,
      items: [{ kind: "prompt", text: "keep going", promptId: say.promptId, message: say.promptId }],
    });
    await untilTurn(t.signal, () => sendingRows(container).length === 0, "the sending row leaves");
    assert.equal(ordinaryPromptRows(container).length, 1, "the stored prompt is the one ordinary prompt row");
    assert.equal(ordinaryPromptRows(container)[0].textContent?.includes("keep going"), true);

    fake.emit(stream, { transcript: "t1", seq: "3", reset: true, items: [{ kind: "reply", text: "a later reply" }] });
    await untilTurn(t.signal, () => readerText(container).includes("a later reply"), "the reset that drops the prompt");
    assert.equal(sendingRows(container).length, 0, "a sent message that left never draws again");
  }));

test("a message sent to a pane draws as a sending row until the pane's stream delivers its prompt", (t) =>
  withApp(t.signal, {}, async (container, fake) => {
    await untilTurn(t.signal, () => fake.callsTo(paneWatchPath).length === 1, "the pane stream");
    const [stream] = fake.callsTo(paneWatchPath);
    fake.emit(stream, { transcript: "t1", seq: "1", reset: true, items: [] });

    await typeInto(composer(container), "keep going");
    await pressIn(composer(container), "Enter");
    await untilTurn(t.signal, () => fake.inbox.messages.length === 1, "the send");
    await untilTurn(t.signal, () => composer(container).value === "", "the sent draft cleared");
    assert.equal(sendingRows(container).length, 1, "the row draws while the stream has not shown the prompt");
    assert.equal(sendingMark(sendingRows(container)[0]), "SENDING");

    fake.emit(stream, {
      transcript: "t1",
      seq: "2",
      items: [{ kind: "prompt", text: "keep going", message: fake.inbox.messages[0].id }],
    });
    await untilTurn(t.signal, () => sendingRows(container).length === 0, "the sending row leaves");
    assert.equal(ordinaryPromptRows(container).length, 1, "the stored prompt is the one ordinary prompt row");

    fake.emit(stream, { transcript: "t1", seq: "3", reset: true, items: [{ kind: "reply", text: "a later reply" }] });
    await untilTurn(t.signal, () => readerText(container).includes("a later reply"), "the reset that drops the prompt");
    assert.equal(sendingRows(container).length, 0, "a sent message that left never draws again");
  }));

test("a message sent from the pinned composer draws as a sending row in the pinned reader until its prompt arrives there", (t) =>
  withApp(t.signal, {}, async (container, fake) => {
    await untilTurn(t.signal, () => fake.callsTo(paneWatchPath).length === 1, "the cursor's stream");
    await nav.togglePin();
    await untilTurn(t.signal, () => fake.callsTo(paneWatchPath).length === 2, "the pinned stream");
    const [, pinnedStream] = fake.callsTo(paneWatchPath);
    fake.emit(pinnedStream, { transcript: "t1", seq: "1", reset: true, items: [] });

    await nav.rowAt(1);
    assert.equal(cursorKey(container), "d", "the cursor moves off the pinned row");
    await typeInto(pinnedComposer(container), "keep going");
    await act(() => {
      pinnedComposer(container).focus();
    });
    await pressIn(pinnedComposer(container), "Enter");
    await untilTurn(t.signal, () => fake.inbox.messages.length === 1, "the send");
    assert.deepEqual(sentTextIn(fake.inbox.messages[0]), { pane: "a", host: "box", text: "keep going" });
    assert.equal(sendingRows(container, "pinned reader").length, 1, "the pinned reader draws the sending row");
    assert.equal(sendingRows(container).length, 0, "the cursor's reader on d draws none");

    fake.emit(pinnedStream, {
      transcript: "t1",
      seq: "2",
      items: [{ kind: "prompt", text: "keep going", message: fake.inbox.messages[0].id }],
    });
    await untilTurn(t.signal, () => sendingRows(container, "pinned reader").length === 0, "the pinned sending row leaves");
    assert.equal(ordinaryPromptRows(container, "pinned reader").length, 1, "the stored prompt is the one pinned prompt row");
  }));

test("a failed send to a session leaves no sending row, and keeps the draft and its error line", (t) =>
  withApp(t.signal, { rows: [{ ...sessionRow, state: "done" }] }, async (container, fake) => {
    let releaseSay: () => void = () => {};
    const held = new Promise<void>((resolve) => {
      releaseSay = resolve;
    });
    fake.inbox.refuseNext(new ConnectError("queue unreachable", Code.Unavailable), () => held);

    await typeInto(composer(container), "keep going");
    await pressIn(composer(container), "Enter");
    await untilTurn(t.signal, () => fake.inbox.messages.length === 1, "the say");
    assert.equal(sendingRows(container).length, 1, "the row draws while the say is pending");
    releaseSay();
    await untilTurn(t.signal, () => container.querySelector('.dock .inote') !== null, "the failed send's line");
    assert.equal(container.querySelector('.dock .inote')?.textContent, sendUnknownNote);
    assert.equal(sendingRows(container).length, 0, "no sending row is left");
    assert.equal(composer(container).value, "keep going", "the draft is kept");
  }));

test("a message sent to a working session draws above the box as queued, and leaves when the row's turn ends", (t) =>
  withApp(t.signal, { rows: [sessionRow] }, async (container, fake) => {

    await typeInto(composer(container), "after the turn");
    await pressIn(composer(container), "Enter");
    await untilTurn(t.signal, () => queueTexts(container).length === 1, "the queued send");
    assert.deepEqual(queueTexts(container), ["after the turn"]);
    assert.equal(container.querySelector('[aria-label="reader"] .send .tray-head .lbl')?.textContent, "Queued 1");
    const queued = container.querySelector('[aria-label="reader"] .send .tray-row');
    assertNone(queued?.querySelector(".lbl"), "a waiting row carries no label, since the head names it");
    assertNone(queued?.querySelector(".note"), "a waiting row carries no note on when it sends");
    await mount(container, {
      rows: [{ ...sessionRow, state: "done" }],
      now,
      clients: fake.clients,
      seen: fake.seen,
    });
    await untilTurn(t.signal, () => queueTexts(container).length === 0, "the queue after the turn");
  }));

test("a message sent to a working pane draws above the box as queued, and leaves when the pane's turn ends", (t) =>
  withApp(t.signal, {}, async (container, fake) => {
    await untilTurn(t.signal, () => fake.callsTo(paneWatchPath).length === 1, "the pane stream");
    const [stream] = fake.callsTo(paneWatchPath);
    fake.emit(stream, { transcript: "t1", seq: "1", reset: true, items: [], state: { pane: workingPane("Bash") } });
    await untilTurn(t.signal, () => composer(container).placeholder.startsWith("Queue a message for"), "the working placeholder");

    await typeInto(composer(container), "after the turn");
    await pressIn(composer(container), "Enter");
    await untilTurn(t.signal, () => queueTexts(container).length === 1, "the queued send");
    assert.deepEqual(queueTexts(container), ["after the turn"]);
    assertNone(
      container.querySelector('[aria-label="reader"] .send .tray-row .note'),
      "a waiting row carries no note on when it sends",
    );

    fake.emit(stream, { transcript: "t1", seq: "2", items: [], state: { pane: { id: "a", state: "idle" } } });
    await untilTurn(t.signal, () => queueTexts(container).length === 0, "the queue after the turn");
  }));

test("a draft survives moving the cursor away and back", (t) =>
  withApp(t.signal, {}, async (container, fake) => {
    fake.replies.set(pullPath, [{ text: "" }]);

    const box = composer(container);
    await typeInto(box, "half a thought");
    await pressIn(box, "Escape");
    assert.equal(document.activeElement === box, true);
    await nav.rowAt(1);
    assert.equal(cursorKey(container), "d");
    await nav.rowAt(-1);
    assert.equal(cursorKey(container), "a");
    assert.equal(composer(container).value, "half a thought");
  }));

test("a failed send keeps its prompt id when the cursor moves away and back", (t) =>
  withApp(t.signal, { rows: [paneRow, sessionRow] }, async (container, fake) => {
    fake.inbox.refuseNext(new ConnectError("queue unreachable", Code.Unavailable));
    await nav.rowAt(1);
    assert.equal(cursorKey(container), "s1");

    const box = composer(container);
    await typeInto(box, "keep going");
    await pressIn(box, "Enter");
    await until(t.signal, () => container.querySelector('.dock .inote') !== null, "the failed send's line");
    await act(() => {
      box.blur();
    });
    await nav.rowAt(-1);
    assert.equal(cursorKey(container), "a");
    await nav.rowAt(1);
    assert.equal(cursorKey(container), "s1");
    assert.equal(composer(container).value, "keep going", "the draft survived");
    await pressIn(composer(container), "Enter");
    await until(t.signal, () => fake.inbox.messages.length === 2, "the second say");
    const [first, second] = fake.inbox.messages.map(sayIn);
    assert.equal(second.text, "keep going");
    assert.equal(second.promptId, first.promptId, "the retry reused the prompt id");
  }));

test("a failed send keeps its draft and prompt id through a poll that lists no sessions", (t) =>
  withApp(t.signal, { rows: [paneRow, sessionRow] }, async (container, fake) => {
    fake.inbox.refuseNext(new ConnectError("queue unreachable", Code.Unavailable));
    await nav.rowAt(1);
    assert.equal(cursorKey(container), "s1");

    await typeInto(composer(container), "keep going");
    await pressIn(composer(container), "Enter");
    await until(t.signal, () => container.querySelector('.dock .inote') !== null, "the failed send's line");
    await act(() => {
      composer(container).blur();
    });
    // A poll whose Sessions.List failed lists the panes only; the next poll lists the session again.
    await mount(container, { rows: [paneRow], now, clients: fake.clients, seen: fake.seen });
    await mount(container, { rows: [paneRow, sessionRow], now, clients: fake.clients, seen: fake.seen });
    if (cursorKey(container) !== "s1") {
      await nav.rowAt(1);
    }
    assert.equal(cursorKey(container), "s1");
    assert.equal(composer(container).value, "keep going", "the draft survived the poll");
    await pressIn(composer(container), "Enter");
    await until(t.signal, () => fake.inbox.messages.length === 2, "the second say");
    const [first, second] = fake.inbox.messages.map(sayIn);
    assert.equal(second.promptId, first.promptId, "the retry reused the prompt id");
  }));

test("Page commands other than i are inert with and without a focused composer", (t) =>
  withApp(t.signal, {}, async (container, fake) => {
    const box = composer(container);
    assert.equal(document.activeElement === box, true);
    for (const key of ["j", "k", "g", "g", "G", "n", "N", "v", "h", "p", "o", "m", "b", "w", "e", "x", "i",
      "1", "2", "9", "?", "|", "]", "/", "ArrowUp", "ArrowDown", "ArrowLeft"]) {
      assert.equal((await pressIn(box, key)).defaultPrevented, false, key);
      assert.equal(document.activeElement === box, true, key);
    }
    box.blur();
    await pressEach(["j", "k", "G", "g", "g", "n", "N", "v", "h", "p", "o", "m", "b", "w", "e", "x",
      "1", "2", "9", "?", "|", "]", "/", "ArrowUp", "ArrowDown", "ArrowLeft", "Enter"]);
    await press("k", { ctrlKey: true });
    await press("k", { metaKey: true });
    assert.equal(cursorKey(container), "a");
    assert.equal(container.querySelector('[role="dialog"], .inbox-search, .find input, .read.pinned:not([hidden])') === null, true);
    assert.equal(container.querySelector(".panes")?.getAttribute("data-inbox"), "expanded");
    assert.equal(fake.callsTo(pullPath).length, 0);
    assert.equal(fake.callsTo(markPanePath).length, 0);
    assert.equal(fake.inbox.messages.length, 0);
  }));

test("InsertFocus: plain i resumes a draft at its caret and typing i remains normal", (t) =>
  withApp(t.signal, {}, async (container) => {
    const box = composer(container);
    await typeInto(box, "a draft");
    box.setSelectionRange(2, 2);
    box.blur();
    for (const modifier of ["ctrlKey", "metaKey", "altKey", "shiftKey", "isComposing", "repeat"]) {
      assert.equal((await press("i", { [modifier]: true })).defaultPrevented, false, modifier);
    }
    assert.ok(document.activeElement !== box);
    assert.equal((await press("i")).defaultPrevented, true);
    assert.ok(document.activeElement === box);
    assert.equal(box.value, "a draft");
    assert.equal(box.selectionStart, 2);
    assert.equal((await pressIn(box, "i")).defaultPrevented, false);
    await nav.control('button[aria-label="Search conversations"]');
    const search = filterInput(container);
    assert.equal((await pressIn(search, "i")).defaultPrevented, false);
    assert.ok(document.activeElement === search);
  }));

test("InsertFocus: i leaves dialogs and unavailable composers alone", (t) =>
  withApp(t.signal, {}, async (container) => {
    const box = composer(container);
    box.blur();
    const dialog = document.createElement("dialog");
    dialog.open = true;
    container.append(dialog);
    assert.equal((await press("i")).defaultPrevented, false);
    dialog.remove();
    box.readOnly = true;
    assert.equal((await press("i")).defaultPrevented, false);
    assert.ok(document.activeElement !== box);
  }));

test("Opening and switching conversations focuses the visible composer without stealing focus on refresh", (t) =>
  withApp(t.signal, { rows: [paneRow, sessionRow] }, async (container, fake) => {
    assert.equal(document.activeElement === composer(container), true);
    await nav.rowAt(1);
    assert.equal(document.activeElement === composer(container), true);
    await nav.togglePin();
    assert.equal(document.activeElement === pinnedComposer(container), true);
    await nav.togglePin();
    assert.equal(document.activeElement === composer(container), true);
    await nav.control('button[aria-label="Search conversations"]');
    const input = filterInput(container);
    await mount(container, { rows: [paneRow, sessionRow], now: now + 1, clients: fake.clients, seen: fake.seen });
    assert.equal(document.activeElement === input, true);
  }));

test("Only plain Escape interrupts the focused working session when two readers are open", (t) =>
  withApp(t.signal, { rows: [sessionRow, { ...sessionRow, key: "s2", id: "s2", archiveId: "s2", label: "other" }] }, async (container, fake) => {
    await clickRow(container, "s1");
    await nav.togglePin();
    await clickRow(container, "s2");
    assert.ok(document.activeElement === composer(container));
    const pinned = pinnedComposer(container);
    pinned.focus();
    for (const modifier of [{ ctrlKey: true }, { altKey: true }, { shiftKey: true }, { metaKey: true }, { repeat: true }, { isComposing: true }]) {
      assert.equal((await pressIn(pinned, "Escape", modifier)).defaultPrevented, false);
    }
    assert.equal(fake.callsTo(interruptPath).length, 0);
    await pressIn(pinned, "Escape");
    await until(t.signal, () => fake.callsTo(interruptPath).length > 0, "the pin's interrupt");
    assert.deepEqual(fake.callsTo(interruptPath).map((call) => call.body.id), ["s1"]);
    assert.ok(document.activeElement === pinned);
  }));

test("ArrowUp in a session's composer pulls nothing", (t) =>
  withApp(t.signal, { rows: [sessionRow] }, async (container, fake) => {

    const box = composer(container);
    await pressIn(box, "ArrowUp");
    await until(t.signal, () => fake.callsTo(sessionWatchPath).length === 1, "the session stream");
    assert.equal(fake.callsTo(pullPath).length, 0, "a session has no queue to pull");
    assert.equal(box.value, "");
  }));

// clickRow clicks the list row with the key, as a pointer click on it does, and lets Preact draw what the click changed.
async function clickRow(container: HTMLElement, key: string): Promise<void> {
  await act(() => {
    rowElement(container, key).dispatchEvent(clickEvent());
  });
}

test("ComposerFocus: a click on a session row focuses its reply box, and the caret goes to the end of its text", (t) =>
  withApp(t.signal, { rows: [paneRow, sessionRow] }, async (container) => {
    await clickRow(container, "s1");
    const box = composer(container);
    assert.equal(document.activeElement === box, true, "the session's reply box has focus");
    await typeInto(box, "half a thought");
    box.setSelectionRange(0, 0);
    assert.equal((await pressIn(box, "Tab", { shiftKey: true })).defaultPrevented, false);
    box.blur();
    await clickRow(container, "s1");
    assert.equal(document.activeElement === box, true, "the click focuses the box again");
    assert.equal(box.selectionStart, box.value.length, "the caret is at the end of the draft");
  }));

test("ComposerFocus: Escape in the focused reply box of an idle session keeps focus and interrupts nothing", (t) =>
  withApp(t.signal, { rows: [{ ...sessionRow, state: "done" }] }, async (container, fake) => {
    await clickRow(container, "s1");
    const box = composer(container);
    assert.equal(document.activeElement === box, true, "the reply box has focus");
    await pressIn(box, "Escape");
    assert.equal(document.activeElement === box, true);
    assert.equal(fake.callsTo(withdrawPath).length, 0, "an idle session asks for no withdraw");
    assert.equal(fake.callsTo(interruptPath).length, 0, "an idle session is not interrupted");
  }));

// Give both readers enough content to scroll at desktop width.
const readerBoxPixels = 400;
const readerContentPixels = 2000;
const pagingWidth = 760;

// stubReaderBox gives a reader the box and content heights a browser would lay out, which happy-dom does not.
function stubReaderBox(reader: HTMLElement): void {
  let top = 0;
  Object.defineProperties(reader, {
    scrollTop: {
      configurable: true,
      get: () => top,
      set: (value: number) => { top = Math.max(0, Math.min(value, readerContentPixels - readerBoxPixels)); },
    },
    clientHeight: { configurable: true, get: () => readerBoxPixels },
    scrollHeight: { configurable: true, get: () => readerContentPixels },
  });
}

// cursorReaderOf is the conversation root of the cursor's reader, and pinnedReaderOf of the pinned reader.
function cursorReaderOf(container: HTMLElement): HTMLElement {
  const reader = container.querySelector<HTMLElement>('section[aria-label="reader"] > .reader');
  assert.ok(reader !== null, "the cursor's reader is drawn");
  return reader;
}

function pinnedReaderOf(container: HTMLElement): HTMLElement {
  const reader = container.querySelector<HTMLElement>('section[aria-label="pinned reader"] > .reader');
  assert.ok(reader !== null, "the pinned reader is drawn");
  return reader;
}

test("ReaderPaging: paging and returning to latest preserve the draft and focus", (t) =>
  withApp(t.signal, { rows: [paneRow, sessionRow] }, async (container, fake) => {
    window.innerWidth = pagingWidth;
    await clickRow(container, "s1");
    await until(t.signal, () => fake.callsTo(sessionWatchPath).length === 1, "the session stream");
    fake.emit(fake.callsTo(sessionWatchPath)[0], {
      transcript: "t1", seq: "1", reset: true, items: [{ kind: "reply", text: "the latest reply" }],
    });
    await until(t.signal, () => readerText(container).includes("the latest reply"), "the conversation");
    const box = composer(container);
    const reader = cursorReaderOf(container);
    stubReaderBox(reader);
    const bottom = readerContentPixels - readerBoxPixels;
    reader.scrollTop = bottom;
    await typeInto(box, "half a thought");
    box.setSelectionRange(3, 3);
    const jump = () => container.querySelector<HTMLButtonElement>(".jump-latest");
    assert.equal(jump() === null, true);
    assert.equal((await pressIn(box, "PageUp")).defaultPrevented, true);
    assert.equal(reader.scrollTop, bottom - readerBoxPixels + 40);
    assert.equal((await pressIn(box, "PageDown")).defaultPrevented, true);
    assert.equal(reader.scrollTop, bottom);
    await pressIn(box, "PageUp");
    assert.equal((await pressIn(box, "End", { shiftKey: true })).defaultPrevented, false);
    assert.equal((await pressIn(box, "PageDown", { ctrlKey: true })).defaultPrevented, false);
    assert.equal((await pressIn(box, "PageDown", { isComposing: true })).defaultPrevented, false);
    assert.equal(reader.scrollTop, bottom - readerBoxPixels + 40);
    assert.equal((await pressIn(box, "End")).defaultPrevented, true);
    assert.equal(reader.scrollTop, bottom);
    assert.equal(jump() === null, true);
    assert.equal((await pressIn(box, "End")).defaultPrevented, false, "line editing at the end");
    await pressIn(box, "PageUp");
    const pill = jump();
    assert.ok(pill);
    await clickIn(pill);
    assert.equal(reader.scrollTop, bottom);
    assert.equal(jump() === null, true);
    assert.equal(document.activeElement === box, true);
    assert.equal(box.value, "half a thought");
    assert.equal(box.selectionStart, 3);
  }));

test("ReaderPaging: Page Down in a pinned composer moves only the pinned reader", (t) =>
  withApp(t.signal, {}, async (container) => {
    window.innerWidth = pagingWidth;
    await nav.togglePin();
    const box = pinnedComposer(container);
    const cursor = cursorReaderOf(container);
    const pinned = pinnedReaderOf(container);
    stubReaderBox(cursor);
    stubReaderBox(pinned);
    assert.equal((await pressIn(box, "PageDown")).defaultPrevented, true);
    assert.equal(pinned.scrollTop, readerBoxPixels - 40);
    assert.equal(cursor.scrollTop, 0);
    await pressIn(box, "End");
    assert.equal(pinned.scrollTop, readerContentPixels - readerBoxPixels);
    assert.equal(cursor.scrollTop, 0);
  }));

test("Mark seen writes Panes.MarkSeen for a pane row and Control.Seen for a session row", (t) =>
  withApp(t.signal, { rows: [paneRow, sessionRow] }, async (container, fake) => {
    await nav.markSeen();
    await until(t.signal, () => fake.callsTo(markPanePath).length === 1, "the pane write");
    assert.deepEqual(fake.callsTo(markPanePath)[0].body, { pane: "a", host: "box" });
    await nav.rowAt(1);
    assert.equal(cursorKey(container), "s1");
    await nav.markSeen();
    await until(t.signal, () => fake.callsTo(markSessionPath).length === 1, "the session write");
    assert.deepEqual(fake.callsTo(markSessionPath)[0].body, { id: "s1" });
  }));

test("Enter in a composer sends its text and writes no seen, even for keys typed as shortcuts", (t) =>
  withApp(t.signal, {}, async (container, fake) => {

    const box = composer(container);
    await typeInto(box, "keep going");
    await pressIn(box, "x");
    await pressIn(box, "e");
    await pressIn(box, "Enter");
    await until(t.signal, () => fake.inbox.messages.length === 1, "the send");
    await settle();
    assert.equal(fake.callsTo(markPanePath).length, 0);
    assert.equal(fake.callsTo(markSessionPath).length, 0);
  }));

test("resting one second on an unseen row with recent input writes seen once", (t) =>
  withApp(t.signal, {}, async (_container, fake) => {
    fake.seen.input.emit("keydown");
    fake.seen.advance(999);
    await settle();
    assert.equal(fake.callsTo(markPanePath).length, 0, "not yet a second");
    fake.seen.advance(1);
    await until(t.signal, () => fake.callsTo(markPanePath).length === 1, "the dwell write");
    assert.deepEqual(fake.callsTo(markPanePath)[0].body, { pane: "a", host: "box" });
    fake.seen.advance(5000);
    await settle();
    assert.equal(fake.callsTo(markPanePath).length, 1, "the row is written once");
  }));

test("a hidden page writes no seen on the fake clock", (t) =>
  withApp(t.signal, {}, async (_container, fake) => {
    fake.seen.state.visibilityState = "hidden";
    fake.seen.input.emit("keydown");
    fake.seen.advance(5000);
    await settle();
    assert.equal(fake.callsTo(markPanePath).length, 0);
  }));

test("an unfocused page writes no seen on the fake clock", (t) =>
  withApp(t.signal, {}, async (_container, fake) => {
    fake.seen.state.focused = false;
    fake.seen.input.emit("keydown");
    fake.seen.advance(5000);
    await settle();
    assert.equal(fake.callsTo(markPanePath).length, 0);
  }));

test("a page refocused with no input in the last 30 s writes no seen until input comes", (t) =>
  withApp(t.signal, {}, async (_container, fake) => {
    fake.seen.state.focused = false;
    fake.seen.input.emit("keydown");
    fake.seen.advance(31000);
    fake.seen.state.focused = true;
    fake.seen.page.emit("focus");
    fake.seen.advance(5000);
    await settle();
    assert.equal(fake.callsTo(markPanePath).length, 0, "the last input is over 30 s old");
    fake.seen.input.emit("keydown");
    fake.seen.advance(1000);
    await until(t.signal, () => fake.callsTo(markPanePath).length === 1, "the write after fresh input");
  }));

test("a row that changes while the cursor rests on it is written again after one second", (t) =>
  withApp(t.signal, {}, async (container, fake) => {
    fake.seen.input.emit("keydown");
    fake.seen.advance(1000);
    await until(t.signal, () => fake.callsTo(markPanePath).length === 1, "the first dwell write");
    await until(t.signal, () => !rowElement(container, "a").hasAttribute("data-unseen"), "the row to read as seen");

    const moved = fixture().map((item) => (item.key === "a" ? { ...item, changed: 400 } : item));
    await mount(container, { rows: moved, now, clients: fake.clients, seen: fake.seen });
    assert.equal(rowElement(container, "a").hasAttribute("data-unseen"), true, "the newer change is unseen");
    fake.seen.input.emit("keydown");
    fake.seen.advance(1000);
    await until(t.signal, () => fake.callsTo(markPanePath).length === 2, "the second dwell write");
  }));

test("a written row stops showing unseen until its changed time moves past the one it had", (t) =>
  withApp(t.signal, {}, async (container, fake) => {
    assert.equal(rowElement(container, "a").hasAttribute("data-unseen"), true);
    await nav.markSeen();
    await until(t.signal, () => !rowElement(container, "a").hasAttribute("data-unseen"), "the row to read as seen");

    await mount(container, { rows: fixture(), now, clients: fake.clients, seen: fake.seen });
    assert.equal(rowElement(container, "a").hasAttribute("data-unseen"), false, "the server has not caught up yet");

    const moved = fixture().map((item) => (item.key === "a" ? { ...item, changed: 400 } : item));
    await mount(container, { rows: moved, now, clients: fake.clients, seen: fake.seen });
    assert.equal(rowElement(container, "a").hasAttribute("data-unseen"), true, "a newer change is unseen again");
  }));

test("a failed write leaves the row unseen and shows a fixed line", (t) =>
  withApp(t.signal, {}, async (container, fake) => {
    fake.failNext.add(markPanePath);
    await nav.markSeen();
    await until(t.signal, () => container.querySelector('[role="alert"]') !== null, "the seen failure line");
    assert.equal(container.querySelector('[role="alert"]')?.textContent, seenFailedText);
    assert.equal(rowElement(container, "a").hasAttribute("data-unseen"), true);
  }));

test("leaving the page stops the seen watch before its dwell writes", (t) =>
  withApp(t.signal, {}, async (container, fake) => {
    fake.seen.input.emit("keydown");
    await act(() => {
      render(null, container);
    });
    fake.seen.advance(5000);
    await settle();
    assert.equal(fake.callsTo(markPanePath).length, 0, "the pending dwell was cancelled on unmount");
    assert.equal(fake.seen.input.count(), 0, "the input listeners were removed on unmount");
  }));

const answerableRow = row({
  key: "a",
  label: "api",
  state: "waiting",
  question: JSON.stringify({ questions: [{ question: "Pick one", options: [{ label: "Yes" }, { label: "No" }] }] }),
  questionHash: "qh-1",
  changed: 300,
  seen: 100,
  unseen: true,
});

const otherSessionRow = row({
  key: "s2",
  id: "s2",
  archiveId: "s2",
  kind: "session",
  archiveKind: "session",
  label: "docs",
  project: "",
  host: "",
  state: "done",
  changed: 10,
  seen: 10,
});

test("Clicking the second choice on a waiting pane sends its digit with the row's question hash", (t) =>
  withApp(t.signal, { rows: [answerableRow] }, async (container, fake) => {
    await until(t.signal, () => fake.callsTo(paneWatchPath).length === 1, "the pane stream");
    fake.emit(fake.callsTo(paneWatchPath)[0], { transcript: "t1", seq: "1", reset: true, items: [] });
    await settle();
    await nav.answer(2);
    await until(t.signal, () => keysSent(fake).length === 1, "the answer");
    assert.deepEqual(keysSent(fake)[0], { pane: "a", host: "box", keys: ["2"], expectQuestion: "qh-1" });
    assert.deepEqual(alertTexts(container), [], "no line shows for a sent answer");
  }));

test("Clicking the first answer on a session row answers the request its stream holds with the first option", (t) =>
  withApp(t.signal, { rows: [sessionRow] }, async (container, fake) => {
    await until(t.signal, () => fake.callsTo(sessionWatchPath).length === 1, "the session stream");
    fake.emit(fake.callsTo(sessionWatchPath)[0], {
      transcript: "t1",
      seq: "1",
      reset: true,
      items: [{ kind: "reply", text: "the streamed question" }],
      state: { request: { id: "req-7", kind: "question", question: "Pick one", options: ["Yes", "No"] } },
    });
    await until(t.signal, () => readerText(container).includes("the streamed question"), "the streamed question");
    await nav.answer(1);
    await until(t.signal, () => answersSent(fake).length === 1, "the answer");
    assert.deepEqual(answersSent(fake)[0], { id: "s1", requestId: "req-7", answer: "Yes" });
  }));

test("a stream held for another row never answers the cursor's row", (t) =>
  withApp(t.signal, { rows: [sessionRow, otherSessionRow] }, async (container, fake) => {
    await until(t.signal, () => fake.callsTo(sessionWatchPath).length === 1, "the session stream");
    fake.emit(fake.callsTo(sessionWatchPath)[0], {
      transcript: "t1",
      seq: "1",
      reset: true,
      items: [{ kind: "reply", text: "the streamed question" }],
      state: { request: { id: "req-7", kind: "question", question: "Pick one", options: ["Yes", "No"] } },
    });
    await until(t.signal, () => readerText(container).includes("the streamed question"), "the streamed question");
    await nav.rowAt(1);
    assert.equal(cursorKey(container), "s2");
    await press("1");
    await settle();
    assert.equal(answersSent(fake).length, 0, "the other row's request was not answered");
    assert.deepEqual(alertTexts(container), [], "a digit with no question of its own shows no line");
  }));

test("3 on a row with no answerable question sends nothing and shows no line", (t) =>
  withApp(t.signal, {}, async (container, fake) => {
    await press("3");
    await settle();
    assert.equal(keysSent(fake).length, 0);
    assert.equal(answersSent(fake).length, 0);
    assert.deepEqual(alertTexts(container), [], "no line names the digit");
  }));

test("a rejected answer shows the Ask's refusal words, never the server's text, and is not retried", (t) =>
  withApp(t.signal, { rows: [answerableRow] }, async (container, fake) => {
    await until(t.signal, () => fake.callsTo(paneWatchPath).length === 1, "the pane stream");
    fake.emit(fake.callsTo(paneWatchPath)[0], { transcript: "t1", seq: "1", reset: true, items: [] });
    fake.inbox.refuseNext(new ConnectError("queue unreachable", Code.Unavailable));
    await settle();
    await nav.answer(2);
    await until(t.signal, () => askNote(container) === askRefusedText, "the Ask's refusal");
    await settle();
    assert.equal(keysSent(fake).length, 1, "the answer was not retried");
    assert.equal(container.textContent?.includes("queue unreachable"), false, "the server's text is not shown");
  }));

test("1 2 and 3 do nothing while the filter or a composer has focus", (t) =>
  withApp(t.signal, { rows: [answerableRow] }, async (container, fake) => {
    await nav.control('button[aria-label="Search conversations"]');
    await press("2");
    await settle();
    assert.equal(keysSent(fake).length, 0, "a digit in the filter answers nothing");
    await pressIn(filterInput(container), "Escape");

    await pressIn(composer(container), "2");
    await settle();
    assert.equal(keysSent(fake).length, 0, "a digit in the reply box answers nothing");
  }));

test("The first choice answers the cursor's session row", (t) =>
  withApp(t.signal, { rows: [sessionRow] }, async (container, fake) => {
    assert.equal(cursorKey(container), "s1", "the cursor rests on the session row");
    await until(t.signal, () => fake.callsTo(sessionWatchPath).length === 1, "the session stream");
    const [stream] = fake.callsTo(sessionWatchPath);
    fake.emit(stream, {
      transcript: "t1",
      seq: "1",
      reset: true,
      items: [{ kind: "reply", text: "the streamed question" }],
      state: { request: { id: "req-7", kind: "question", question: "Pick one", options: ["Yes", "No"] } },
    });
    await until(t.signal, () => readerText(container).includes("the streamed question"), "the streamed question");
    await nav.answer(1);
    await until(t.signal, () => answersSent(fake).length === 1, "the answer");
    assert.deepEqual(answersSent(fake)[0], { id: "s1", requestId: "req-7", answer: "Yes" });
  }));

const fourOptionQuestion = JSON.stringify({
  questions: [
    {
      question: "Which one?",
      options: [
        { label: "Alpha", description: "" },
        { label: "Beta", description: "" },
        { label: "Gamma", description: "" },
        { label: "Delta", description: "" },
      ],
    },
  ],
});

const fourOptionRow = row({
  key: "f",
  label: "api",
  state: "waiting",
  question: fourOptionQuestion,
  questionHash: "qh-f",
  changed: 300,
  seen: 100,
  unseen: true,
});

const permissionRow = row({
  key: "p",
  label: "shell",
  state: "waiting",
  question: JSON.stringify({ tool: "Bash", input: { command: "ls" } }),
  questionHash: "qh-p",
  changed: 300,
  seen: 100,
  unseen: true,
});

const waitingSession = row({
  key: "s1",
  id: "s1",
  archiveId: "s1",
  kind: "session",
  archiveKind: "session",
  label: "notes",
  project: "",
  host: "",
  state: "waiting",
  changed: 30,
  seen: 30,
});

const workingSession = row({
  key: "s1",
  id: "s1",
  archiveId: "s1",
  kind: "session",
  archiveKind: "session",
  label: "notes",
  project: "",
  host: "",
  state: "working",
  changed: 40,
  seen: 30,
});

// permissionStream is the session's stream holding a permission request with two options, allow and deny.
const permissionStream = {
  transcript: "t1",
  seq: "1",
  reset: true,
  items: [{ kind: "reply", text: "the streamed question" }],
  state: { request: { id: "req-7", kind: "question", question: "Allow the command?", options: ["allow", "deny"] } },
};

// openPermissionRequest waits for the cursor's session stream, then sends the permission request and waits for the
// reader to draw its Ask.
async function openPermissionRequest(signal: AbortSignal, container: HTMLElement, fake: FakeServer): Promise<void> {
  await until(signal, () => fake.callsTo(sessionWatchPath).length === 1, "the session stream");
  fake.emit(fake.callsTo(sessionWatchPath)[0], permissionStream);
  await until(signal, () => container.querySelector(".ask") !== null, "the Ask");
}

test("a waiting pane row draws no option chips, and clicking the second answer sends keys [\"2\"] to its question", (t) =>
  withApp(t.signal, { rows: [fourOptionRow] }, async (container, fake) => {
    assert.deepEqual(chipTexts(container, "f"), [], "the row draws no option chips");
    await until(t.signal, () => fake.callsTo(paneWatchPath).length === 1, "the pane stream");
    fake.emit(fake.callsTo(paneWatchPath)[0], { transcript: "t1", seq: "1", reset: true, items: [] });
    await settle();
    await nav.answer(2);
    await until(t.signal, () => keysSent(fake).length === 1, "the answer");
    assert.deepEqual(keysSent(fake)[0], { pane: "f", host: "box", keys: ["2"], expectQuestion: "qh-f" });
  }));

test("a pane permission question draws no option chips on its row", (t) =>
  withApp(t.signal, { rows: [permissionRow] }, (container) => {
    assert.deepEqual(chipTexts(container, "p"), []);
  }));

test("a landed pane answer leaves no line on its row, since the conversation holds the answer", (t) =>
  withApp(t.signal, { rows: [fourOptionRow] }, async (container, fake) => {
    await until(t.signal, () => fake.callsTo(paneWatchPath).length === 1, "the pane stream");
    fake.emit(fake.callsTo(paneWatchPath)[0], { transcript: "t1", seq: "1", reset: true, items: [] });
    await settle();
    await nav.answer(2);
    await until(t.signal, () => keysSent(fake).length === 1, "the answer");
    await settle();
    assert.equal(answerLine(container, "f"), null, "no line names the choice");
    assert.deepEqual(chipTexts(container, "f"), [], "the row draws no chips");
  }));

test("a failed answer shows the Ask's refusal words and leaves the row with no chips or line", (t) =>
  withApp(t.signal, { rows: [fourOptionRow] }, async (container, fake) => {
    await until(t.signal, () => fake.callsTo(paneWatchPath).length === 1, "the pane stream");
    fake.emit(fake.callsTo(paneWatchPath)[0], { transcript: "t1", seq: "1", reset: true, items: [] });
    fake.inbox.refuseNext(new ConnectError("queue unreachable", Code.Unavailable));
    await settle();
    await nav.answer(2);
    await until(t.signal, () => askNote(container) === askRefusedText, "the Ask's refusal");
    await settle();
    assert.equal(answerLine(container, "f"), null, "no line for an answer that did not land");
    assert.deepEqual(chipTexts(container, "f"), [], "the row draws no chips");
  }));

test("a waiting session row's held permission request answers deny by its request id, and its row draws no chips", (t) =>
  withApp(t.signal, { rows: [waitingSession] }, async (container, fake) => {
    await openPermissionRequest(t.signal, container, fake);
    await nav.answer(2);
    await until(t.signal, () => answersSent(fake).length === 1, "the answer");
    assert.deepEqual(answersSent(fake)[0], { id: "s1", requestId: "req-7", answer: "deny" });
    await settle();
    assert.deepEqual(chipTexts(container, "s1"), [], "the row draws no chips");
    assert.equal(answerLine(container, "s1"), null, "the row draws no answer line");
  }));

test("a session row that turns working after an answer draws no chips and no answer line", (t) =>
  withApp(t.signal, { rows: [waitingSession] }, async (container, fake) => {
    await openPermissionRequest(t.signal, container, fake);
    await nav.answer(2);
    await until(t.signal, () => answersSent(fake).length === 1, "the answer");
    await mount(container, { rows: [workingSession], now, clients: fake.clients, seen: fake.seen });
    assert.equal(answerLine(container, "s1"), null, "no answer line");
    assert.deepEqual(chipTexts(container, "s1"), [], "a working row shows no chips");
  }));

test("a row that waits on another question after an answer draws no chips for it and no answer line", (t) =>
  withApp(t.signal, { rows: [fourOptionRow] }, async (container, fake) => {
    await until(t.signal, () => fake.callsTo(paneWatchPath).length === 1, "the pane stream");
    fake.emit(fake.callsTo(paneWatchPath)[0], { transcript: "t1", seq: "1", reset: true, items: [] });
    await settle();
    await nav.answer(2);
    await until(t.signal, () => keysSent(fake).length === 1, "the answer");
    const nextQuestion = JSON.stringify({
      questions: [{ question: "Next?", options: [{ label: "Yes", description: "" }] }],
    });
    await mount(container, {
      rows: [row({ ...fourOptionRow, question: nextQuestion })],
      now,
      clients: fake.clients,
      seen: fake.seen,
    });
    assert.equal(answerLine(container, "f"), null, "no line follows the row to its next question");
    assert.deepEqual(chipTexts(container, "f"), [], "the next question's options are the conversation's, not the row's");
  }));

test("a waiting session row with no held request shows no chips", (t) =>
  withApp(t.signal, { rows: [waitingSession] }, async (container, fake) => {
    await until(t.signal, () => fake.callsTo(sessionWatchPath).length === 1, "the session stream");
    await settle();
    assert.deepEqual(chipTexts(container, "s1"), []);
  }));

test("a working session row shows no chips, though its held stream carries a request", (t) =>
  withApp(t.signal, { rows: [workingSession] }, async (container, fake) => {
    await until(t.signal, () => fake.callsTo(sessionWatchPath).length === 1, "the session stream");
    fake.emit(fake.callsTo(sessionWatchPath)[0], permissionStream);
    await until(t.signal, () => readerText(container).includes("the streamed question"), "the streamed question");
    assert.deepEqual(chipTexts(container, "s1"), []);
  }));

test("no row of the fixture draws option chips, the waiting one included", (t) =>
  withApp(t.signal, {}, (container) => {
    const drawsChips = ["a", "b", "c", "d"].map((key) => chipTexts(container, key).length > 0);
    assert.deepEqual(drawsChips, [false, false, false, false]);
  }));

// pinnedColumn is the second reader column pinned beside the list, or null when no row is pinned. The column
// stays mounted while closed, so its composers keep their drafts; a closed column is hidden.
function pinnedColumn(container: HTMLElement): HTMLElement | null {
  return container.querySelector<HTMLElement>('[aria-label="pinned reader"]:not([hidden])');
}

// pinnedComposer is the reply box of the open pin: each pinned row keeps its own, and only the open pin's is not hidden.
function pinnedComposer(container: HTMLElement): HTMLTextAreaElement {
  const box = pinnedColumn(container)?.querySelector<HTMLTextAreaElement>(".pin-reply:not([hidden]) textarea");
  assert.ok(box, "the pinned column has a composer");
  return box;
}

// pinnedNote is the working note under the pinned reader, or null when the pinned column draws none.
function pinnedNote(container: HTMLElement): Element | null {
  return pinnedColumn(container)?.querySelector(".work-note") ?? null;
}

test("the pinned title row names the pinned row while the cursor rests on another, and no .pin-head is drawn", (t) =>
  withApp(t.signal, {}, async (container, fake) => {
    await untilTurn(t.signal, () => fake.callsTo(paneWatchPath).length === 1, "the cursor's stream");
    await nav.togglePin();
    await untilTurn(t.signal, () => fake.callsTo(paneWatchPath).length === 2, "the pinned stream");

    await nav.rowAt(1);
    assert.equal(cursorKey(container), "d");
    assert.deepEqual(crumbTexts(pinnedHead(container)), ["api", "build green"]);
    assert.equal(dockWord(container, "pinned reader"), "waiting on you");
    assert.deepEqual(crumbTexts(readerHead(container)), ["archive", "old"]);
    assert.equal(dockWord(container), "done");
    assert.equal(container.querySelector(".pin-head") === null, true);
  }));

test("‹ on the pinned title row closes the pin, returning to the main reader", (t) =>
  withApp(t.signal, {}, async (container, fake) => {
    await untilTurn(t.signal, () => fake.callsTo(paneWatchPath).length === 1, "the cursor's stream");
    await nav.togglePin();
    assert.ok(pinnedColumn(container) !== null, "the pin is open");
    await clickButton(container, 'section[aria-label="pinned reader"] .title-row', "‹");
    assert.equal(pinnedColumn(container), null, "the pin is closed");
    assert.equal(container.querySelector(".read.pinned")?.hasAttribute("hidden"), true, "the pinned reader is hidden");
  }));

test("the pinned column's dock line draws its own stream's state and no note while the cursor rests on another pane", (t) =>
  withApp(t.signal, {}, async (container, fake) => {
    await until(t.signal, () => fake.callsTo(paneWatchPath).length === 1, "the cursor's stream");
    await nav.togglePin();
    await until(t.signal, () => fake.callsTo(paneWatchPath).length === 2, "the pinned stream");

    await nav.rowAt(1);
    assert.equal(cursorKey(container), "d");
    await until(t.signal, () => fake.callsTo(paneWatchPath).some((call) => call.body.pane === "d"), "the cursor's stream on d");
    const [, pinnedStream] = fake.callsTo(paneWatchPath);
    assert.equal(pinnedStream.body.pane, "a");
    fake.emit(pinnedStream, {
      transcript: "t1",
      seq: "1",
      reset: true,
      items: [],
      state: { pane: workingPane("Bash") },
    });
    await until(t.signal, () => dockWord(container, "pinned reader") === "working", "the pinned line");
    assert.equal(dockBox(container, "pinned reader")?.querySelector(".statebar .name")?.textContent, "Shell");
    assert.equal(dockBox(container, "pinned reader")?.querySelector(".statebar .clock")?.textContent, "1:00");
    assert.equal(pinnedNote(container) === null, true, "the pinned reader draws no working note");
    assert.equal(
      noteWords(container.querySelector('section[aria-label="pinned reader"]')),
      false,
      "the pinned reader's text names no note",
    );
    assert.equal(readerNote(container) === null, true, "the cursor's reader on d draws no note");
    assert.equal(dockBox(container)?.querySelector(".statebar .name") === null, true, "d's line has no tool");
  }));

test("the reader's composer on a working row has the working edge and says it queues", (t) =>
  withApp(t.signal, {}, async (container) => {
    await nav.rowAt(1);
    await nav.rowAt(1);
    await nav.rowAt(1);
    assert.equal(cursorKey(container), "b");
    assert.equal(toneOf(composer(container)), "working");
    assert.equal(composer(container).placeholder, "Queue a message for web. Claude Code takes it when it can");
  }));

test("a working pane turns a waiting row's composer from answering to queueing", (t) =>
  withApp(t.signal, {}, async (container, fake) => {
    assert.equal(toneOf(composer(container)), "waiting");
    assert.equal(composer(container).placeholder, "Answer api");
    await until(t.signal, () => fake.callsTo(paneWatchPath).length === 1, "the pane stream");
    const [stream] = fake.callsTo(paneWatchPath);
    fake.emit(stream, { transcript: "t1", seq: "1", reset: true, items: [], state: { pane: workingPane("Bash") } });
    await until(t.signal, () => composer(container).placeholder.startsWith("Queue a message for"), "the working placeholder");
    assert.equal(toneOf(composer(container)), "working");
    assert.equal(composer(container).placeholder, "Queue a message for api. Claude Code takes it when it can");
  }));

test("a pane on the cursor's stream turns only the shown composer; a visited row's hidden composer keeps its row's state", (t) =>
  withApp(t.signal, {}, async (container, fake) => {
    await until(t.signal, () => fake.callsTo(paneWatchPath).length === 1, "the cursor's stream on a");
    await nav.rowAt(1);
    assert.equal(cursorKey(container), "d");
    await until(t.signal, () => fake.callsTo(paneWatchPath).some((call) => call.body.pane === "d"), "the cursor's stream on d");
    const stream = fake.callsTo(paneWatchPath).find((call) => call.body.pane === "d");
    assert.ok(stream, "the cursor's stream on d is open");
    fake.emit(stream, { transcript: "t1", seq: "1", reset: true, items: [], state: { pane: workingPane("Bash") } });
    await until(t.signal, () => composer(container).placeholder.startsWith("Queue a message for"), "the shown composer's working placeholder");
    assert.equal(toneOf(composer(container)), "working");
    assert.equal(composer(container).placeholder, "Queue a message for archive. Claude Code takes it when it can");
    const hidden = [...container.querySelectorAll<HTMLTextAreaElement>('[aria-label="reader"] .reply[hidden] textarea')];
    const api = hidden.find((box) => box.placeholder === "Answer api");
    assert.equal(api !== undefined, true, "the api row's hidden composer still answers");
    assert.equal(api === undefined ? "" : toneOf(api), "waiting");
  }));

test("the pinned composer follows its own stream's pane while the cursor rests on another row", (t) =>
  withApp(t.signal, {}, async (container, fake) => {
    await until(t.signal, () => fake.callsTo(paneWatchPath).length === 1, "the cursor's stream");
    await nav.togglePin();
    await until(t.signal, () => fake.callsTo(paneWatchPath).length === 2, "the pinned stream");

    await nav.rowAt(1);
    assert.equal(cursorKey(container), "d");
    await until(t.signal, () => fake.callsTo(paneWatchPath).some((call) => call.body.pane === "d"), "the cursor's stream on d");
    const [, pinnedStream] = fake.callsTo(paneWatchPath);
    assert.equal(pinnedStream.body.pane, "a");
    fake.emit(pinnedStream, { transcript: "t1", seq: "1", reset: true, items: [], state: { pane: workingPane("Bash") } });
    await until(t.signal, () => pinnedComposer(container).placeholder.startsWith("Queue a message for"), "the pinned working placeholder");
    assert.equal(toneOf(pinnedComposer(container)), "working");
    assert.equal(pinnedComposer(container).placeholder, "Queue a message for api. Claude Code takes it when it can");
    assert.equal(toneOf(composer(container)), "done");
    assert.equal(composer(container).placeholder, "Message archive");
  }));

test("More pins the cursor's row in a second column that streams it while the cursor moves on", (t) =>
  withApp(t.signal, {}, async (container, fake) => {
    await until(t.signal, () => fake.callsTo(paneWatchPath).length === 1, "the cursor's stream");
    await nav.togglePin();
    await until(t.signal, () => fake.callsTo(paneWatchPath).length === 2, "the pinned stream");
    assert.ok(pinnedColumn(container), "the pinned column is shown");
    const [cursorStream, pinnedStream] = fake.callsTo(paneWatchPath);
    assert.equal(pinnedStream.body.pane, "a");
    fake.emit(pinnedStream, {
      transcript: "t1",
      seq: "1",
      reset: true,
      items: [{ kind: "reply", text: "pinned reply" }],
    });
    await until(t.signal, () => pinnedColumn(container)?.textContent?.includes("pinned reply") === true, "the pinned reply");

    await nav.rowAt(1);
    assert.equal(cursorKey(container), "d");
    await until(t.signal, () => fake.callsTo(paneWatchPath).some((call) => call.body.pane === "d"), "the cursor's stream on d");
    assert.equal(cursorStream.signal.aborted, true, "the cursor's stream on a was aborted");
    assert.equal(pinnedStream.signal.aborted, false, "the pinned stream on a stays open");
    assert.ok(pinnedColumn(container)?.textContent?.includes("api"), "the pinned column still names row a");
  }));

test("the pinned column's draft survives the cursor's moves, and Enter sends it to the pinned row only", (t) =>
  withApp(t.signal, {}, async (container, fake) => {
    await nav.togglePin();
    await until(t.signal, () => fake.callsTo(paneWatchPath).length === 2, "the pinned stream");
    await typeInto(pinnedComposer(container), "keep going");

    await nav.rowAt(1);
    assert.equal(cursorKey(container), "d");
    assert.equal(pinnedComposer(container).value, "keep going", "the draft survives the cursor's move");
    await act(() => {
      pinnedComposer(container).focus();
    });
    await pressIn(pinnedComposer(container), "Enter");
    await until(t.signal, () => fake.inbox.messages.length === 1, "the send");
    assert.deepEqual(sentTextIn(fake.inbox.messages[0]), { pane: "a", host: "box", text: "keep going" });
    await until(t.signal, () => pinnedComposer(container).value === "", "the sent draft cleared");
    assert.equal(fake.callsTo(markPanePath).length, 0, "the send writes no seen for the cursor's row");
  }));

test("Closing the pin removes the pinned column and aborts its stream, and the cursor's stream stays", (t) =>
  withApp(t.signal, {}, async (container, fake) => {
    await nav.togglePin();
    await until(t.signal, () => fake.callsTo(paneWatchPath).length === 2, "the pinned stream");
    const [cursorStream, pinnedStream] = fake.callsTo(paneWatchPath);

    await nav.togglePin();
    assert.equal(pinnedColumn(container) === null, true, "the pinned column is removed");
    assert.equal(pinnedStream.signal.aborted, true, "the pinned stream was aborted");
    assert.equal(cursorStream.signal.aborted, false, "the cursor's stream stays open");
  }));

test("leaving the page stops the pinned stream as well", (t) =>
  withApp(t.signal, {}, async (container, fake) => {
    await nav.togglePin();
    await until(t.signal, () => fake.callsTo(paneWatchPath).length === 2, "the pinned stream");
    const [, pinnedStream] = fake.callsTo(paneWatchPath);
    await act(() => {
      render(null, container);
    });
    assert.equal(pinnedStream.signal.aborted, true, "the pinned stream was aborted on unmount");
  }));

test("a pinned column's draft survives closing the pin and reopening it on the same row", (t) =>
  withApp(t.signal, {}, async (container, fake) => {
    fake.replies.set(pullPath, [{ text: "" }]);
    await nav.togglePin();
    await until(t.signal, () => fake.callsTo(paneWatchPath).length === 2, "the pinned stream");
    await act(() => {
      pinnedComposer(container).focus();
    });
    await typeInto(pinnedComposer(container), "half a thought");
    await pressIn(pinnedComposer(container), "Escape");
    assert.equal(document.activeElement === pinnedComposer(container), true);
    await nav.togglePin();
    assert.equal(pinnedColumn(container) === null, true, "the pin is closed");
    await nav.togglePin();
    assert.equal(cursorKey(container), "a");
    assert.equal(pinnedComposer(container).value, "half a thought", "the draft survived the close");
  }));

test("a failed send in the pinned column keeps its prompt id through a close and reopen", (t) =>
  withApp(t.signal, { rows: [paneRow, sessionRow] }, async (container, fake) => {
    await nav.rowAt(1);
    assert.equal(cursorKey(container), "s1");
    fake.inbox.refuseNext(new ConnectError("queue unreachable", Code.Unavailable));
    await nav.togglePin();
    assert.ok(pinnedColumn(container), "the pinned column is shown");
    await act(() => {
      pinnedComposer(container).focus();
    });
    await typeInto(pinnedComposer(container), "keep going");
    await pressIn(pinnedComposer(container), "Enter");
    await until(t.signal, () => fake.inbox.messages.length === 1, "the failed say");
    await until(t.signal, () => pinnedColumn(container)?.querySelector('.dock .inote') !== null, "the failed send's line");
    await act(() => {
      pinnedComposer(container).blur();
    });
    await nav.togglePin();
    await nav.togglePin();
    assert.equal(pinnedComposer(container).value, "keep going", "the draft survived the close");
    await pressIn(pinnedComposer(container), "Enter");
    await until(t.signal, () => fake.inbox.messages.length === 2, "the second say");
    const [first, second] = fake.inbox.messages.map(sayIn);
    assert.equal(second.text, "keep going");
    assert.equal(second.promptId, first.promptId, "the retry reused the prompt id");
  }));

const askRow = row({
  key: "a",
  label: "api",
  state: "waiting",
  question: JSON.stringify({
    questions: [
      {
        question: "Which fruit?",
        options: [
          { label: "Apple", description: "red" },
          { label: "Pear", description: "green" },
        ],
      },
    ],
  }),
  questionHash: "qh-2",
  changed: 300,
  seen: 100,
  unseen: true,
});

test("a waiting pane row shows its question's text, never its raw JSON, and a button click answers it", (t) =>
  withApp(t.signal, { rows: [askRow] }, async (container, fake) => {
    await until(t.signal, () => fake.callsTo(paneWatchPath).length === 1, "the pane stream");
    fake.emit(fake.callsTo(paneWatchPath)[0], { transcript: "t1", seq: "1", reset: true, items: [] });
    assert.equal(rowElement(container, "a").querySelector(".l2")?.textContent, "Which fruit?");
    await until(t.signal, () => container.querySelector(".ask") !== null, "the Ask");
    const reader = container.querySelector(".reader")?.textContent ?? "";
    assert.ok(reader.includes("Which fruit?"));
    for (const text of [container.querySelector(".l2")?.textContent ?? "", reader]) {
      assert.equal(text.includes("{"), false, "no raw JSON");
      assert.equal(text.includes('"questions"'), false, "no raw JSON key");
    }
    const options = container.querySelectorAll<HTMLButtonElement>(".ask .opts button.opt");
    assert.equal(options.length, 2);
    assert.ok(options[1].textContent?.includes("Pear"));
    await act(() => {
      options[1].click();
    });
    await until(t.signal, () => keysSent(fake).length === 1, "the answer");
    assert.deepEqual(keysSent(fake)[0], { pane: "a", host: "box", keys: ["2"], expectQuestion: "qh-2" });
  }));

test("a session row's reader draws the question its stream holds, and a button click answers by request id", (t) =>
  withApp(t.signal, { rows: [sessionRow] }, async (container, fake) => {
    await until(t.signal, () => fake.callsTo(sessionWatchPath).length === 1, "the session stream");
    fake.emit(fake.callsTo(sessionWatchPath)[0], {
      transcript: "t1",
      seq: "1",
      reset: true,
      items: [],
      state: { request: { id: "req-7", kind: "question", question: "Pick one", options: ["Yes", "No"] } },
    });
    await until(t.signal, () => container.querySelector(".ask") !== null, "the Ask");
    assert.ok(readerText(container).includes("Pick one"));
    const options = container.querySelectorAll<HTMLButtonElement>(".ask .opts button.opt");
    assert.equal(options.length, 2);
    await act(() => {
      options[0].click();
    });
    await until(t.signal, () => answersSent(fake).length === 1, "the answer");
    assert.deepEqual(answersSent(fake)[0], { id: "s1", requestId: "req-7", answer: "Yes" });
  }));

test("a click on the compaction rule shows its summary, and a second click hides it", (t) =>
  withApp(t.signal, { rows: [sessionRow] }, async (container, fake) => {
    await until(t.signal, () => fake.callsTo(sessionWatchPath).length === 1, "the session stream");
    fake.emit(fake.callsTo(sessionWatchPath)[0], {
      transcript: "t1",
      seq: "1",
      reset: true,
      items: [{ kind: "compaction", text: "the summary text", trigger: "auto", tokens: "611000" }],
    });
    await until(t.signal, () => container.querySelector(".reader .compaction button.rule") !== null, "the compaction rule");
    const rule = (): HTMLButtonElement => {
      const button = container.querySelector<HTMLButtonElement>(".reader .compaction button.rule");
      assert.ok(button, "the rule is a button");
      return button;
    };
    assert.equal(readerText(container).includes("the summary text"), false, "the summary is hidden at first");
    await act(() => {
      rule().click();
    });
    assert.equal(container.querySelector(".summary")?.textContent, "the summary text");
    await act(() => {
      rule().click();
    });
    assert.equal(container.querySelector(".summary") === null, true);
  }));

function clickEvent(): Event {
  return new Event("click", { bubbles: true, cancelable: true });
}

test("a click on a row moves the cursor to it, and the reader streams that row", (t) =>
  withApp(t.signal, {}, async (container, fake) => {
    await until(t.signal, () => fake.callsTo(paneWatchPath).length === 1, "the pane stream for a");
    const [first] = fake.callsTo(paneWatchPath);
    await act(() => {
      rowElement(container, "c").dispatchEvent(clickEvent());
    });
    assert.equal(cursorKey(container), "c");
    assert.equal(first.signal.aborted, true, "the stream for a was aborted");
    await until(t.signal, () => fake.callsTo(paneWatchPath).some((call) => call.body.pane === "c"), "the pane stream for c");
    await settle();
    assert.equal(fake.callsTo(markPanePath).length, 0, "a click alone writes no seen");
  }));

test("a double click on a row writes seen for that row, as Enter does for the cursor's row", (t) =>
  withApp(t.signal, {}, async (container, fake) => {
    const target = rowElement(container, "c");
    await act(() => {
      target.dispatchEvent(clickEvent());
      target.dispatchEvent(clickEvent());
      target.dispatchEvent(new Event("dblclick", { bubbles: true, cancelable: true }));
    });
    assert.equal(cursorKey(container), "c");
    await until(t.signal, () => fake.callsTo(markPanePath).length === 1, "the seen write");
    assert.deepEqual(fake.callsTo(markPanePath)[0].body, { pane: "c", host: "laptop" });
  }));

test("InboxTree: the list draws no view tabs, and the foot opens the archived view", (t) =>
  withApp(t.signal, {}, async (container) => {
    assertNone(container.querySelector(".views"), "the list draws no view tabs");
    assert.equal(container.querySelector(".inbox-rows")?.getAttribute("data-list"), "inbox");
    await nav.menuItem("Archived");
    assert.equal(container.querySelector(".inbox-rows")?.getAttribute("data-list"), "archived");
  }));

const linkedRows = fixture().map((item) =>
  item.key === "c" ? { ...item, label: "see https://example.com/notes", summary: "see https://example.com/notes" } : item,
);

test("a click or double click on a link in a row opens the link and moves nothing else", (t) =>
  withApp(t.signal, { rows: linkedRows }, async (container, fake) => {
    await until(t.signal, () => fake.callsTo(paneWatchPath).length === 1, "the pane stream for a");
    const link = rowElement(container, "c").querySelector("a");
    assert.ok(link, "row c shows its link");
    const click = clickEvent();
    await act(() => {
      link.dispatchEvent(click);
    });
    assert.equal(click.defaultPrevented, false, "the link keeps its default action");
    await act(() => {
      link.dispatchEvent(clickEvent());
      link.dispatchEvent(new Event("dblclick", { bubbles: true, cancelable: true }));
    });
    await settle();
    assert.equal(cursorKey(container), "a");
    assert.equal(fake.callsTo(paneWatchPath).length, 1, "no stream for c was opened");
    assert.equal(fake.callsTo(markPanePath).length, 0, "no seen was written");
  }));

test("a click on a link in the reader opens the link and moves the cursor nowhere", (t) =>
  withApp(t.signal, { rows: [paneRow, sessionRow] }, async (container, fake) => {
    await until(t.signal, () => fake.callsTo(paneWatchPath).length === 1, "the pane stream");
    fake.emit(fake.callsTo(paneWatchPath)[0], {
      transcript: "t1",
      seq: "1",
      reset: true,
      items: [{ kind: "reply", text: "read https://example.com/doc" }],
    });
    await until(t.signal, () => container.querySelector(".reader a") !== null, "the reader's link");
    const link = container.querySelector(".reader a");
    assert.ok(link);
    const click = clickEvent();
    await act(() => {
      link.dispatchEvent(click);
    });
    assert.equal(click.defaultPrevented, false, "the link keeps its default action");
    assert.equal(cursorKey(container), "a");
  }));

function readerHidden(container: HTMLElement): boolean {
  const reader = container.querySelector('section[aria-label="reader"]');
  assert.ok(reader, "the reader is rendered");
  return reader.hasAttribute("hidden");
}

// treeRows are the fixture rows, with d moved into a's project.
function treeRows(): Row[] {
  return fixture().map((item) => (item.key === "d" ? { ...item, project: "/work/api" } : item));
}

// endedTreeRows are the tree rows with d's conversation reported ended.
function endedTreeRows(): Row[] {
  return treeRows().map((item) => (item.key === "d" ? { ...item, ended: true } : item));
}

const treeHost = create(HostStatusResponseSchema, { host: "box" });

// dirCard is the project card the name names.
function dirCard(container: HTMLElement, name: string): HTMLElement {
  const card = container.querySelector<HTMLElement>(`section.dir[aria-label="${name}"]`);
  assert.ok(card, `the card ${name} is drawn`);
  return card;
}

// drawnKeys lists the key of each drawn conversation under root, in the order the page draws them. The rail's tiles, which a
// held card draws beside it, are left out.
function drawnKeys(root: ParentNode): string[] {
  return [...root.querySelectorAll("[data-key]")]
    .filter((element) => element.closest(".rail") === null)
    .map((element) => element.getAttribute("data-key") ?? "");
}

// chipNamed is the filter chip whose label reads label, or undefined when the head draws none.
function chipNamed(container: HTMLElement, label: string): HTMLButtonElement | undefined {
  return [...container.querySelectorAll<HTMLButtonElement>(".inbox-attn button")].find((chip) =>
    (chip.textContent ?? "").includes(label),
  );
}

// typeSearch sets the search field's text as typing does.
async function typeSearch(container: HTMLElement, text: string): Promise<void> {
  const input = container.querySelector<HTMLInputElement>(".inbox-search input");
  assert.ok(input, "the search field is open");
  await act(() => {
    input.value = text;
    input.dispatchEvent(new Event("input", { bubbles: true }));
  });
}

test("InboxTree: each project is a card named by its directory, holding its conversations in rank order", (t) =>
  withApp(t.signal, { rows: treeRows(), host: treeHost }, async (container) => {
    const cards = [...container.querySelectorAll("section.dir")].map((card) => card.getAttribute("aria-label"));
    assert.deepEqual(cards, ["api", "docs", "web"]);
    assert.deepEqual(drawnKeys(dirCard(container, "api")), ["a", "d"]);
    assert.deepEqual(drawnKeys(dirCard(container, "docs")), ["c"]);
    assert.deepEqual(drawnKeys(dirCard(container, "web")), ["b"]);
    assert.equal(dirCard(container, "api").querySelector(".path")?.textContent, "/work/api");
    assert.equal(dirCard(container, "docs").querySelector(".host-label.heading .name")?.textContent, "laptop", "a project on another host names it");
    assert.equal(dirCard(container, "api").querySelector(".host-label.heading .name")?.textContent, treeHost.host, "a project on the serving host names it too");
  }));

test("InboxTree: folding a project hides its conversations and its head says how many wait on you", (t) =>
  withApp(t.signal, { rows: treeRows(), host: treeHost }, async (container) => {
    await clickElement(dirCard(container, "api").querySelector(".fold") ?? container);
    assert.deepEqual(drawnKeys(dirCard(container, "api")), [], "the folded card draws no conversation");
    assert.equal(dirCard(container, "api").querySelector(".is-attention")?.textContent, "1 waiting");
    await clickElement(dirCard(container, "api").querySelector(".fold") ?? container);
    assert.deepEqual(drawnKeys(dirCard(container, "api")), ["a", "d"], "unfolded, the card draws its conversations again");
  }));

// partlyNewRows are the tree rows with a's waiting question seen, and an unseen working conversation e added to api. Under
// the new chip api keeps only e, while a still waits in api.
function partlyNewRows(): Row[] {
  return [
    ...treeRows().map((item) => (item.key === "a" ? { ...item, unseen: false, seen: item.changed } : item)),
    row({ key: "e", label: "fresh", project: "/work/api", state: "working", summary: "fresh", changed: 400, seen: 100, unseen: true }),
  ];
}

test("InboxTree: a folded project under the new chip says what waits in the whole project", (t) =>
  withApp(t.signal, { rows: partlyNewRows(), host: treeHost }, async (container) => {
    await clickElement(chipNamed(container, "new") ?? container);
    await clickElement(dirCard(container, "api").querySelector(".fold") ?? container);
    assert.deepEqual(drawnKeys(dirCard(container, "api")), [], "the folded card draws no conversation");
    assert.equal(dirCard(container, "api").querySelector(".is-attention")?.textContent, "1 waiting", "the new chip narrowed the folded count");
  }));

test("InboxTree: a folded project under a search says what waits in the whole project, not what the search keeps", (t) =>
  withApp(t.signal, { rows: partlyNewRows(), host: treeHost }, async (container) => {
    await clickElement(container.querySelector<HTMLElement>('button[aria-label="Search conversations"]') ?? container);
    await typeSearch(container, "fresh");
    await clickElement(dirCard(container, "api").querySelector(".fold") ?? container);
    assert.deepEqual(drawnKeys(dirCard(container, "api")), [], "the folded card draws no conversation");
    assert.equal(dirCard(container, "api").querySelector(".is-attention")?.textContent, "1 waiting", "the search narrowed the folded count");
  }));

test("InboxTree: a project's ended line opens to the conversations that ended", (t) =>
  withApp(t.signal, { rows: endedTreeRows(), host: treeHost }, async (container) => {
    assert.deepEqual(drawnKeys(dirCard(container, "api")), ["a"], "the ended conversation is behind the ended line");
    const line = dirCard(container, "api").querySelector<HTMLElement>(".fold-line");
    assert.equal(line?.textContent, "1 ended");
    await clickElement(line ?? container);
    assert.deepEqual(drawnKeys(dirCard(container, "api")), ["a", "d"]);
  }));

test("InboxTree: the chips count what waits and what is new, narrow the tree, and turn off when their count reaches zero", (t) =>
  withApp(t.signal, { rows: treeRows(), host: treeHost }, async (container, fake) => {
    const waiting = chipNamed(container, "waiting for you");
    const fresh = chipNamed(container, "new");
    assert.ok(waiting && fresh, "both chips draw while they count");
    await clickElement(waiting);
    assert.equal(chipNamed(container, "waiting for you")?.getAttribute("aria-pressed"), "true");
    assert.deepEqual([...container.querySelectorAll("section.dir")].map((card) => card.getAttribute("aria-label")), ["api"]);
    assert.deepEqual(drawnKeys(container), ["a"], "waiting narrows to the conversation that waits");
    await clickElement(waiting);
    await clickElement(chipNamed(container, "new") ?? container);
    assert.deepEqual([...container.querySelectorAll("section.dir")].map((card) => card.getAttribute("aria-label")), ["api", "docs"]);
    assert.deepEqual(drawnKeys(container), ["a", "c"], "new narrows to the unseen conversations");
    await mount(container, { rows: treeRows().map((row) => ({ ...row, state: "done", unseen: false, seen: row.changed })), now, clients: fake.clients, seen: fake.seen, host: treeHost });
    assert.equal(chipNamed(container, "waiting for you") === undefined, true, "the chip with no count is not drawn");
    assert.equal(chipNamed(container, "new") === undefined, true, "the chip with no count is not drawn");
    assert.deepEqual([...container.querySelectorAll("section.dir")].map((card) => card.getAttribute("aria-label")), ["api", "docs", "web"], "the narrowing turned off");
  }));

test("InboxTree: search from the head's control or from /, matching words, closes on esc, and says when nothing matches", (t) =>
  withApp(t.signal, { rows: treeRows(), host: treeHost }, async (container) => {
    await clickElement(container.querySelector<HTMLElement>('button[aria-label="Search conversations"]') ?? container);
    await typeSearch(container, "DOCS");
    assert.deepEqual([...container.querySelectorAll("section.dir")].map((card) => card.getAttribute("aria-label")), ["docs"]);
    assert.deepEqual(drawnKeys(container), ["c"], "a matching row keeps its project");
    const input = container.querySelector<HTMLInputElement>(".inbox-search input") ?? container;
    await pressIn(input, "Escape");
    assert.equal(container.querySelector(".inbox-search") === null, true, "esc closes the search");
    assert.equal(container.querySelectorAll("section.dir").length, 3, "esc clears it, so every project is drawn");
    await nav.control('button[aria-label="Search conversations"]');
    assert.ok(container.querySelector(".inbox-search input"), "/ opens the search");
    await typeSearch(container, "zzz");
    assert.equal(container.querySelectorAll("section.dir").length, 0);
    assert.match(container.querySelector(".blank")?.textContent ?? "", /Nothing matches/);
  }));

test("InboxTree: Archived opens from the foot, and its foot returns to the inbox", (t) =>
  withApp(t.signal, { rows: [...treeRows(), row({ key: "x", label: "old chat", project: "/work/api", state: "done", archived: true, archiveKind: "session", archiveId: "sess-x", changed: 5, seen: 5 })], host: treeHost }, async (container) => {
    assert.deepEqual(drawnKeys(container), ["a", "d", "c", "b"], "the inbox draws no archived conversation");
    await nav.menuItem("Archived");
    assert.equal(container.querySelector(".inbox-attn .name")?.textContent, "Archived");
    assert.deepEqual(drawnKeys(container), ["x"], "Archived draws the archived conversations");
    await clickElement(container.querySelector<HTMLElement>(".inbox-foot button") ?? container);
    assert.deepEqual(drawnKeys(container), ["a", "d", "c", "b"], "Back to the inbox draws the inbox");
  }));

test("InboxTree: the cursor walks the drawn conversations in tree order", (t) =>
  withApp(t.signal, { rows: treeRows(), host: treeHost }, async (container) => {
    const drawn = drawnKeys(container);
    assert.deepEqual(drawn, ["a", "d", "c", "b"]);
    assert.equal(cursorKeyOf(container), "a");
    for (const key of drawn.slice(1)) {
      await clickRow(container, key);
      assert.equal(cursorKeyOf(container), key);
    }
  }));

test("InboxTree: with a project's ended line open the cursor walks its ended conversations in tree order", (t) =>
  withApp(t.signal, { rows: endedTreeRows(), host: treeHost }, async (container) => {
    const line = [...dirCard(container, "api").querySelectorAll<HTMLElement>(".fold-line")].find(
      (item) => item.textContent === "1 ended",
    );
    assert.ok(line, "the api card draws its ended line");
    await clickElement(line);
    const drawn = drawnKeys(container);
    assert.deepEqual(drawn, ["a", "d", "c", "b"]);
    assert.equal(cursorKeyOf(container), "a");
    for (const key of drawn.slice(1)) {
      await nav.rowAt(1);
      assert.equal(cursorKeyOf(container), key);
    }
  }));

test("InboxTree: the inbox draws no Needs you or Just ended section and no need entry", (t) =>
  withApp(t.signal, { rows: treeRows(), host: treeHost }, async (container) => {
    assert.equal(container.querySelector(".b-sec") === null, true, "no section head is drawn");
    assert.equal(container.querySelector(".need") === null, true, "no need entry is drawn");
    assert.equal(container.textContent?.includes("Needs you"), false);
    assert.equal(container.textContent?.includes("Just ended"), false);
  }));

// cursorKeyOf is the key of the drawn entry the cursor rests on.
function cursorKeyOf(container: HTMLElement): string | null {
  return container.querySelector(".list [data-key].cur")?.getAttribute("data-key") ?? null;
}

test("TitleParts: a waiting pane with no question says in its second line that it waits on you, and draws its label once and no directory", (t) =>
  withApp(
    t.signal,
    {
      rows: [
        row({
          key: "w",
          label: "build green",
          project: "/work/web",
          state: "waiting",
          summary: "build green",
          changed: 300,
          seen: 300,
        }),
      ],
    },
    (container) => {
      const element = rowElement(container, "w");
      assert.equal(element.querySelector(".l2")?.textContent, "waits on you");
      assertNone(element.querySelector(".why"), "no second summary line");
      assertNone(element.querySelector(".title-dir"), "the row draws no directory");
      assert.equal(element.textContent?.split("build green").length, 2, "the label is drawn once");
    },
  ));

test("TitleParts: an inbox row draws its label as its title, and no directory, session id, pane id or hash", (t) =>
  withApp(
    t.signal,
    {
      rows: [
        row({
          key: "p",
          id: "%3",
          kind: "pane",
          label: "tidying imports",
          project: "/work/api",
          state: "waiting",
          question: "Ship it?",
          questionHash: "hash-of-question",
          summary: "tidying imports",
        }),
        row({
          key: "s",
          id: "0123456789abcdef",
          kind: "session",
          label: "Billing rounding plan",
          project: "/work/app",
          state: "working",
          conversationSummary: "reconciling invoices",
        }),
      ],
    },
    (container) => {
      const pane = rowElement(container, "p");
      assert.equal(pane.querySelector(".title")?.textContent, "tidying imports");
      assertNone(pane.querySelector(".title-dir"), "the pane draws no directory");
      const session = rowElement(container, "s");
      assert.equal(session.querySelector(".title")?.textContent, "Billing rounding plan");
      assertNone(session.querySelector(".title-dir"), "the session draws no directory");
      assert.equal(session.querySelector(".l2")?.textContent, "reconciling invoices", "a session keeps its summary as its second line");
      for (const [element, hidden] of [
        [pane, ["%3", "hash-of-question"]],
        [session, ["0123456789abcdef"]],
      ] as const) {
        for (const text of hidden) {
          assert.equal(element.textContent?.includes(text), false, `the row draws no ${text}`);
        }
      }
    },
  ));

test("TitleParts: a pane with no label and a session with an empty headline draw no title and no directory", (t) =>
  withApp(
    t.signal,
    {
      rows: [
        row({ key: "p", kind: "pane", project: "/work/api", label: "", summary: "", state: "working" }),
        row({ key: "s", kind: "session", project: "/work/app", label: "", state: "done" }),
      ],
    },
    (container) => {
      assertNone(rowElement(container, "p").querySelector(".title-dir"), "the pane draws no directory");
      assertNone(rowElement(container, "s").querySelector(".title-dir"), "the session draws no directory");
      assert.equal(rowElement(container, "p").querySelector(".title")?.textContent, "");
      assert.equal(rowElement(container, "s").querySelector(".title")?.textContent, "");
      assertNone(container.querySelector(".title-line"), "no row draws a line");
    },
  ));

test("TitleParts: a Sessions.List row with no label shows the word session as its title, with no directory", (t) =>
  withApp(
    t.signal,
    { rows: [row({ key: "n", kind: "session", project: "", label: "session", state: "done" })] },
    (container) => {
      const element = rowElement(container, "n");
      assert.equal(element.querySelector(".title")?.textContent, "session");
      assertNone(element.querySelector(".title-dir"), "a Sessions.List row has no directory");
    },
  ));

test("TitleParts: in the inbox no row draws a directory, and no display: none rule in style.css hides .title-dir", (t) =>
  withApp(
    t.signal,
    {
      rows: [
        row({ key: "p", kind: "pane", project: "/work/api", label: "building", summary: "building", state: "working" }),
        row({ key: "s", kind: "session", project: "/work/app", label: "Billing rounding plan", state: "working" }),
      ],
    },
    async (container) => {
      assert.equal(container.querySelector(".inbox-rows")?.getAttribute("data-list"), "inbox");
      assertNone(rowElement(container, "p").querySelector(".title-dir"), "the pane draws no directory");
      assertNone(rowElement(container, "s").querySelector(".title-dir"), "the session draws no directory");
      const css = readFileSync("web/src/style.css", "utf8").replace(/\/\*[\s\S]*?\*\//g, "");
      const hiding = [...css.matchAll(/([^{}]+)\{([^{}]*)\}/g)]
        .filter(([, selectors, declarations]) => /display\s*:\s*none/.test(declarations) && selectors.includes("title-dir"))
        .map(([, selectors]) => selectors.trim());
      assert.deepEqual(hiding, [], "no display: none rule targets .title-dir");
    },
  ));

// clickButton clicks the button in the scope whose text is the label, and lets Preact draw what the click changed.
async function clickButton(container: HTMLElement, scope: string, label: string): Promise<void> {
  const target = [...container.querySelectorAll<HTMLButtonElement>(`${scope} button`)].find(
    (button) => button.textContent === label,
  );
  assert.ok(target !== undefined, `no ${label} button in ${scope}`);
  await act(() => {
    target.dispatchEvent(new Event("click"));
  });
}

async function clickIn(element: Element): Promise<void> {
  await act(() => {
    element.dispatchEvent(clickEvent());
  });
}

test("a session's reader at its top asks Sessions.Older for the page before its oldest item, and draws the page above", (t) =>
  withApp(t.signal, { rows: [sessionRow] }, async (container, fake) => {
    await untilTurn(t.signal, () => fake.callsTo(sessionWatchPath).length === 1, "the session stream");
    const [stream] = fake.callsTo(sessionWatchPath);
    fake.replies.set(sessionOlderPath, [
      { items: [{ kind: "reply", text: "the session's earlier reply" }], oldest: "4", more: false },
    ]);
    fake.emit(stream, {
      transcript: "t1",
      seq: "9",
      reset: true,
      oldest: "9",
      items: [{ kind: "reply", text: "the session's reply" }],
    });
    await untilTurn(t.signal, () => fake.callsTo(sessionOlderPath).length === 1, "the older request");
    assert.deepEqual(fake.callsTo(sessionOlderPath)[0].body, { id: "s1", before: "9", limit: 100 });
    await untilTurn(t.signal, () => readerText(container).includes("the session's earlier reply"), "the older page");
    const text = readerText(container);
    assert.ok(text.indexOf("the session's earlier reply") < text.indexOf("the session's reply"), "the older page is drawn above");
  }));

test("App reports the cursor's pane and session to onViewing as the cursor moves", (t) => {
  const reported: Viewing[] = [];
  return withApp(t.signal, { rows: [paneRow, sessionRow], onViewing: (viewing) => reported.push(viewing) }, async (container) => {
    assert.equal(cursorKey(container), "a");
    assert.deepEqual(reported.at(-1), { case: "viewingPane", value: "a" }, "the cursor's pane is reported at mount");
    const atMount = reported.length;
    await nav.rowAt(1);
    assert.equal(cursorKey(container), "s1");
    assert.deepEqual(reported.at(-1), { case: "viewingSession", value: "s1" }, "a session row reports its session");
    assert.equal(reported.length, atMount + 1, "the move reports once");
  });
});

// newButton is the New button in the inbox head.
function newButton(container: HTMLElement): HTMLButtonElement {
  const found = container.querySelector<HTMLButtonElement>(".inbox-head button:not(.icon-only)");
  assert.ok(found, "the inbox head has a button");
  assert.equal(found.textContent, "New", "the head's button reads New");
  return found;
}

// pickerShown is whether the picker palette is open.
function pickerShown(container: HTMLElement): boolean {
  return container.querySelector('[role="dialog"][aria-label="New session"]') !== null;
}

// starterShown is whether the Starter is open.
function starterShown(container: HTMLElement): boolean {
  return container.querySelector('[role="dialog"][aria-label="Start a session"]') !== null;
}

// pickerInput is the palette's text box, which is drawn only while the palette is open.
function pickerInput(container: HTMLElement): HTMLInputElement {
  const input = container.querySelector<HTMLInputElement>('[role="dialog"][aria-label="New session"] input');
  assert.ok(input, "the palette's text box is drawn");
  return input;
}

// typePicker types text into the palette's text box.
async function typePicker(container: HTMLElement, text: string): Promise<void> {
  const input = pickerInput(container);
  await act(() => {
    input.value = text;
    input.dispatchEvent(new Event("input", { bubbles: true }));
  });
}

// pickerRows is the label of each row the palette lists, in order.
function pickerRows(container: HTMLElement): string[] {
  return [...container.querySelectorAll(".pick-row .t")].map((element) => element.textContent ?? "");
}

// pickerRow is the button of the palette's row at index, which the palette must list.
function pickerRow(container: HTMLElement, index: number): HTMLButtonElement {
  const found = container.querySelectorAll<HTMLButtonElement>(".pick-row")[index];
  assert.ok(found, `the palette lists row ${index}`);
  return found;
}

async function clickElement(element: Element): Promise<void> {
  await act(() => {
    element.dispatchEvent(clickEvent());
  });
}

test("PickerPalette: N typed in the composer or the filter does not open the palette", (t) =>
  withApp(t.signal, {}, async (container) => {
    await nav.control('button[aria-label="Search conversations"]');
    await press("N");
    assert.equal(pickerShown(container), false, "N typed in the filter does not open the palette");
    assert.equal(starterShown(container), false, "N typed in the filter does not open the Starter");
    assert.equal(filterInput(container).value, "");

    await act(() => composer(container).focus());
    await press("N");
    assert.equal(pickerShown(container), false, "N typed in the composer does not open the palette");
    assert.equal(starterShown(container), false, "N typed in the composer does not open the Starter");
  }));

test("PickerPalette: a pane Picker.Run answers takes the cursor once its row arrives in a later render", (t) =>
  withApp(t.signal, {}, async (container, fake) => {
    fake.replies.set(pickerAskPath, [
      { rows: [{ token: "tok-deploy", kind: "jump", pane: "%9", label: "deploy", note: "working" }] },
    ]);
    fake.replies.set(pickerRunPath, [{ pane: "%9" }]);
    await nav.control('button[aria-label="Find or start a session"]');
    await typePicker(container, "deploy");
    await pressIn(pickerInput(container), "Enter");
    await untilTurn(t.signal, () => pickerRows(container).length === 1, "the answer's row is listed");
    await clickElement(pickerRow(container, 0));
    await untilTurn(t.signal, () => !pickerShown(container), "the run closes the palette");
    assert.equal(cursorKey(container), "a", "the pane's row is not in the list yet");

    const deploy = row({ key: "pane:box:%9", id: "%9", label: "deploy", state: "working", changed: 500, seen: 500 });
    await mount(container, { rows: [...fixture(), deploy], now, clients: fake.clients, seen: fake.seen });
    assert.equal(cursorKey(container), "pane:box:%9");
  }));

// boxHost is the serving host the Starter offers: box, reachable and the only host listed.
const boxHost = create(HostStatusResponseSchema, { host: "box", hosts: [{ name: "box", reachable: true }] });

// starterOf is the Starter's dialog, which is drawn while the Starter is open.
function starterOf(container: HTMLElement): HTMLElement | null {
  return container.querySelector<HTMLElement>('[role="dialog"][aria-label="Start a session"]');
}

// starterField is the Starter's field with the label, which the Starter draws while it is open.
function starterField(container: HTMLElement, label: string): HTMLInputElement {
  const field = starterOf(container)?.querySelector<HTMLInputElement>(`[aria-label="${label}"]`);
  assert.ok(field, `the Starter has its ${label} field`);
  return field;
}

// typeStarterPrompt types text into the Starter's prompt field.
async function typeStarterPrompt(container: HTMLElement, text: string): Promise<void> {
  const field = starterField(container, "Prompt");
  await act(() => {
    field.value = text;
    field.dispatchEvent(new Event("input", { bubbles: true }));
  });
}

test("Starter: a started session streams immediately and keeps the cursor when its row arrives", (t) =>
  withApp(t.signal, { host: boxHost }, async (container, fake) => {
    fake.replies.set(startSessionPath, [{ id: "sess-new" }]);
    await clickElement(newButton(container));
    await typeStarterPrompt(container, "build the web page");
    await act(() => {
      const folder = starterField(container, "Folder");
      folder.value = "/work/web";
      folder.dispatchEvent(new Event("input", {bubbles:true}));
    });
    await clickButton(container, '[role="dialog"][aria-label="Start a session"]', "Start the session");
    await untilTurn(t.signal, () => starterOf(container) === null, "the start closes the Starter");
    await untilTurn(t.signal, () => fake.callsTo(sessionWatchPath).some(call => call.body.id === "sess-new"), "new session stream");
    assert.equal(fake.callsTo(proposePath).length, 0);
    assert.equal(cursorKey(container), "session:sess-new");

    const started = row({
      key: "session:sess-new",
      id: "sess-new",
      archiveId: "sess-new",
      kind: "session",
      label: "web",
      state: "working",
      changed: 500,
      seen: 500,
    });
    await mount(container, { rows: [...fixture(), started], now, clients: fake.clients, seen: fake.seen });
    assert.equal(cursorKey(container), "session:sess-new");
  }));

// letTurnsRun steps through a fixed run of turns inside act, so a write queued by a key has started before a test checks
// that none did. It reads no clock and arms no timer, unlike settle.
async function letTurnsRun(): Promise<void> {
  for (let round = 0; round < 50; round++) {
    await act(turn);
  }
}

// listDeployRow opens the palette, asks for deploy, and waits until the one row the answer holds is listed.
async function listDeployRow(signal: AbortSignal, container: HTMLElement, fake: FakeServer): Promise<void> {
  fake.replies.set(pickerAskPath, [
    { rows: [{ token: "tok-deploy", kind: "jump", pane: "%9", label: "deploy", note: "working" }] },
  ]);
  await nav.control('button[aria-label="Find or start a session"]');
  await typePicker(container, "deploy");
  await pressIn(pickerInput(container), "Enter");
  await untilTurn(signal, () => pickerRows(container).length === 1, "the answer's row is listed");
}

test("PickerPalette: Enter on a focused picker row is not defaultPrevented and writes no seen", (t) =>
  withApp(t.signal, {}, async (container, fake) => {
    await listDeployRow(t.signal, container, fake);
    await act(() => pickerRow(container, 0).focus());
    const enter = await pressIn(pickerRow(container, 0), "Enter");
    assert.equal(enter.defaultPrevented, false, "Enter on a picker row keeps its native activation");
    await letTurnsRun();
    assert.equal(fake.callsTo(markPanePath).length, 0, "Enter behind the palette writes no seen");
  }));

test("PickerPalette: j on a focused picker row leaves the list's cursor where it was", (t) =>
  withApp(t.signal, {}, async (container, fake) => {
    await listDeployRow(t.signal, container, fake);
    await act(() => pickerRow(container, 0).focus());
    assert.equal(cursorKey(container), "a");
    await pressIn(pickerRow(container, 0), "j");
    assert.equal(cursorKey(container), "a", "j behind the palette does not move the list's cursor");
  }));

test("PickerPalette: Enter on the focused New button is not defaultPrevented and writes no seen", (t) =>
  withApp(t.signal, {}, async (container, fake) => {
    await act(() => newButton(container).focus());
    const enter = await pressIn(newButton(container), "Enter");
    assert.equal(enter.defaultPrevented, false, "Enter on New keeps its native activation");
    await letTurnsRun();
    assert.equal(fake.callsTo(markPanePath).length, 0, "Enter on New writes no seen");
  }));

test("NewPanel: at 760px and wider App opens the panel titled New session, with its hint", (t) =>
  withApp(
    t.signal,
    {},
    async (container) => {
      await nav.control('button[aria-label="Find or start a session"]');
      const dialog = container.querySelector<HTMLElement>('[role="dialog"][aria-label="New session"]');
      assert.ok(dialog, "the New session dialog is drawn");
      assert.equal(dialog.className, "panel", "the dialog is a panel");
      assert.equal(dialog.querySelector("h2.t-title")?.textContent, "New session");
      assert.equal(dialog.querySelector(".head kbd") === null, true);
    },
    1024,
  ));

test("NewPanel: under 760px App opens the sheet titled New session, with no panel heading", (t) =>
  withApp(
    t.signal,
    {},
    async (container) => {
      await nav.control('button[aria-label="Find or start a session"]');
      const dialog = container.querySelector<HTMLElement>('[role="dialog"][aria-label="New session"]');
      assert.ok(dialog, "the New session dialog is drawn");
      assert.equal(dialog.className, "sheet", "the dialog is a sheet");
      assert.equal(dialog.querySelector(".sheet-head b")?.textContent, "New session");
      assertNone(dialog.querySelector("h2"), "a sheet has no heading");
    },
    600,
  ));

// listHidden is whether the inbox's list is hidden, which the narrow layout does while a page is drawn alone.
function listHidden(container: HTMLElement): boolean {
  const list = container.querySelector<HTMLElement>(".list");
  assert.ok(list, "the list is rendered");
  return list.hasAttribute("hidden");
}

// backButton is the reader's back button, the one that returns from a row's page.
function backButton(container: HTMLElement): HTMLButtonElement {
  const back = container.querySelector<HTMLButtonElement>('section[aria-label="reader"] button.back');
  assert.ok(back, "the reader has its back button");
  return back;
}

test("InboxTree: under 760px the inbox draws alone as the home page, with no row's page beside it", (t) =>
  withApp(
    t.signal,
    {},
    (container) => {
      assert.equal(listHidden(container), false, "the inbox is drawn");
      assert.equal(readerHidden(container), true, "no row's page is drawn beside the inbox");
    },
    600,
  ));

test("InboxTree: under 760px a row's page draws alone, and its Back returns to the inbox", (t) =>
  withApp(
    t.signal,
    {},
    async (container) => {
      await clickRow(container, "a");
      assert.equal(listHidden(container), true, "the opened row's page hides the inbox");
      assert.equal(readerHidden(container), false, "the opened row's page is drawn");
      await clickElement(backButton(container));
      assert.equal(listHidden(container), false, "Back draws the inbox again");
      assert.equal(readerHidden(container), true, "Back leaves no page beside the inbox");
      assert.equal(document.activeElement?.getAttribute("data-key"), "a", "Back puts the focus on the cursor's row");
    },
    600,
  ));

test("InboxTree: at 760px and wider the inbox stays beside a row's page, which draws from the start", (t) =>
  withApp(
    t.signal,
    {},
    async (container) => {
      assert.equal(listHidden(container), false, "the inbox is drawn");
      assert.equal(readerHidden(container), false, "the cursor's row page is drawn beside the inbox");
      await clickRow(container, "a");
      assert.equal(listHidden(container), false, "the inbox stays beside the page");
      assert.equal(readerHidden(container), false, "the page is drawn");
    },
    1024,
  ));

// archiveRows are the two rows the narrow archive tests archive: a waiting session row, three minutes older than now's
// four minutes, and a working one, each with its own archive id.
function archiveRows(): Row[] {
  return [
    row({
      key: "a",
      label: "tidepool work",
      project: "/work/tidepool",
      state: "waiting",
      changed: now - 240,
      seen: now - 240,
      archiveKind: "session",
      archiveId: "sess-a",
    }),
    row({
      key: "b",
      label: "bundling",
      project: "/work/web",
      state: "working",
      changed: now - 10,
      seen: now - 10,
      archiveKind: "session",
      archiveId: "sess-b",
    }),
  ];
}

// moreOf is the ⋯ button of the row under key.
function moreOf(container: HTMLElement, key: string): HTMLButtonElement {
  const more = rowElement(container, key).querySelector<HTMLButtonElement>(".more");
  assert.ok(more, `row ${key} has its More button`);
  return more;
}

// archiveFromMore opens the More of the row under key and chooses its Archive, in a sheet under 760px or a popover.
async function archiveFromMore(container: HTMLElement, key: string): Promise<void> {
  await clickElement(moreOf(container, key));
  await clickElement(menuItem(container, "Archive"));
}

// menuItem is the menu item, in a popover or a sheet, whose label is label.
function menuItem(container: HTMLElement, label: string): HTMLButtonElement {
  const item = [...container.querySelectorAll<HTMLButtonElement>(".menu-item")].find(
    (button) => button.querySelector("span")?.textContent === label,
  );
  assert.ok(item, `the menu has ${label}`);
  return item;
}

function sheetOf(container: HTMLElement): HTMLElement | null {
  return container.querySelector<HTMLElement>('section.sheet[role="dialog"]');
}

function toastOf(container: HTMLElement): HTMLElement | null {
  return container.querySelector<HTMLElement>(".toast");
}

function toastText(container: HTMLElement): string | null | undefined {
  return toastOf(container)?.querySelector(".grow")?.textContent;
}

test("InboxTree: under 760px More opens a sheet whose line is the row's project, state in words and age", (t) =>
  withApp(
    t.signal,
    { rows: archiveRows() },
    async (container) => {
      await clickElement(moreOf(container, "a"));
      const sheet = sheetOf(container);
      assert.ok(sheet, "More opens a sheet");
      assert.equal(sheet.querySelector(".sheet-head b")?.textContent, "tidepool work", "the sheet is titled with the row");
      assert.equal(sheet.querySelector(".sheet-head")?.lastChild?.textContent, "tidepool · waiting on you · 4m", "the sheet's line");
    },
    600,
  ));

test("InboxTree: under 760px Archive from a row's sheet archives that row and shows Undo, which unarchives it", (t) =>
  withApp(
    t.signal,
    { rows: archiveRows() },
    async (container, fake) => {
      await clickElement(moreOf(container, "a"));
      await clickElement(menuItem(container, "Archive"));
      await until(t.signal, () => fake.callsTo(archivePath).length === 1, "the Archive call");
      assert.deepEqual(fake.callsTo(archivePath)[0].body, { kind: "session", id: "sess-a" }, "Archive names the row");
      await until(t.signal, () => toastOf(container) !== null, "the toast");
      assert.equal(toastText(container), "Archived “tidepool work”.", "the toast names the row");
      await clickElement(toastButton(container));
      await until(t.signal, () => fake.callsTo(unarchivePath).length === 1, "the Unarchive call");
      assert.deepEqual(fake.callsTo(unarchivePath)[0].body, { kind: "session", id: "sess-a" }, "Undo names the same row");
      assert.equal(toastOf(container), null, "Undo takes the toast away");
      await until(t.signal, () => container.querySelector('[data-key="a"]') !== null, "the row back in the list");
    },
    600,
  ));

test("InboxTree: under 760px the archive toast goes five seconds after it shows, and a later archive restarts that count", (t) =>
  withApp(
    t.signal,
    { rows: archiveRows() },
    async (container, fake) => {
      await archiveFromMore(container, "a");
      await until(t.signal, () => toastText(container) === "Archived “tidepool work”.", "the first toast");
      fake.seen.advance(3000);
      await archiveFromMore(container, "b");
      await until(t.signal, () => toastText(container) === "Archived “bundling”.", "the second toast replaces the first");
      fake.seen.advance(4999);
      assert.equal(toastOf(container) !== null, true, "the toast stays under five seconds after the later archive");
      fake.seen.advance(1);
      await until(t.signal, () => toastOf(container) === null, "the toast goes five seconds after the later archive");
    },
    600,
  ));

test("InboxTree: at 760px and wider an archive shows no toast, and More opens the popover, not a sheet", (t) =>
  withApp(
    t.signal,
    { rows: archiveRows() },
    async (container, fake) => {
      await clickElement(moreOf(container, "a"));
      assert.equal(sheetOf(container), null, "More opens no sheet");
      assert.ok(container.querySelector(".row-menu-list"), "More opens the popover");
      await clickElement(menuItem(container, "Archive"));
      await until(t.signal, () => fake.callsTo(archivePath).length === 1, "the Archive call");
      await until(t.signal, () => container.querySelector('[data-key="a"]') === null, "the archived row leaves the list");
      assert.equal(toastOf(container), null, "no toast draws at 760px");
    },
    760,
  ));

// toastButton is the toast's action button.
function toastButton(container: HTMLElement): HTMLButtonElement {
  const button = toastOf(container)?.querySelector<HTMLButtonElement>("button");
  assert.ok(button, "the toast has its action button");
  return button;
}

// paneArchiveRow is a waiting pane row whose archive id is its session ID, which its own id does not hold.
function paneArchiveRow(): Row {
  return row({
    key: "pane:box:%3",
    id: "%3",
    kind: "pane",
    host: "box",
    label: "pane work",
    project: "/work/web",
    state: "waiting",
    changed: now - 240,
    seen: now - 240,
    archiveKind: "session",
    archiveId: "sess-p",
  });
}

test("InboxTree: under 760px Archive from a pane row's sheet archives the pane's session ID, and Undo unarchives that id", (t) =>
  withApp(
    t.signal,
    { rows: [paneArchiveRow()] },
    async (container, fake) => {
      assert.equal(cursorKey(container), "pane:box:%3", "the cursor rests on the pane row");
      await archiveFromMore(container, "pane:box:%3");
      await until(t.signal, () => fake.callsTo(archivePath).length === 1, "the Archive call");
      assert.deepEqual(fake.callsTo(archivePath)[0].body, { kind: "session", id: "sess-p" }, "Archive names the pane's archive id");
      await until(t.signal, () => toastText(container) === "Archived “pane work”.", "the toast");
      await clickElement(toastButton(container));
      await until(t.signal, () => fake.callsTo(unarchivePath).length === 1, "the Unarchive call");
      assert.deepEqual(fake.callsTo(unarchivePath)[0].body, { kind: "session", id: "sess-p" }, "Undo names the same id");
      await until(t.signal, () => container.querySelector('[data-key="pane:box:%3"]') !== null, "the row back in the list");
    },
    600,
  ));

test("InboxTree: under 760px Archive from a headless row's sheet archives it as headless by its id, and Undo unarchives the same", (t) =>
  withApp(
    t.signal,
    {
      rows: [
        row({
          key: "session:h-9",
          id: "h-9",
          kind: "session",
          label: "headless work",
          project: "/work/web",
          state: "waiting",
          changed: now - 240,
          seen: now - 240,
          archiveKind: "headless",
          archiveId: "h-9",
        }),
      ],
    },
    async (container, fake) => {
      assert.equal(cursorKey(container), "session:h-9", "the cursor rests on the headless row");
      await archiveFromMore(container, "session:h-9");
      await until(t.signal, () => fake.callsTo(archivePath).length === 1, "the Archive call");
      assert.deepEqual(fake.callsTo(archivePath)[0].body, { kind: "headless", id: "h-9" }, "Archive names the row's kind and id");
      await until(t.signal, () => toastText(container) === "Archived “headless work”.", "the toast");
      await clickElement(toastButton(container));
      await until(t.signal, () => fake.callsTo(unarchivePath).length === 1, "the Unarchive call");
      assert.deepEqual(fake.callsTo(unarchivePath)[0].body, { kind: "headless", id: "h-9" }, "Undo names the same kind and id");
    },
    600,
  ));
