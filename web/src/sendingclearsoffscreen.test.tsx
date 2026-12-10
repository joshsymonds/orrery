import assert from "node:assert/strict";
import { type TestContext, test } from "node:test";

import { render } from "preact";
import { act } from "preact/test-utils";

import { App } from "./app";
import { type createClients, createTransport } from "./client";
import { FakeInbox, clientsOver } from "./fakeinbox";
import type { Row } from "./rows";
import { mockTimers } from "./testclock";
import { installTestDom, removeTestDom, teardownOnce } from "./testdom";
import { turn, until as waitUntil } from "./testwait";

// A sent message that leaves the page once its delivered receipt and a conversation delta of its row have both arrived,
// with the held page holding only the newest items, or the queue holding the message, through a manual fake inbox: the
// Send of each message is held until the test answers it, and its receipt comes when the test hands it out. Each test's
// name carries the token SendingClearsOffScreen. Each test runs on a fake clock, so none waits on the real one.

const now = 1000;
const origin = "https://orrery.test";
const sessionWatchPath = "/orrery.v1.Sessions/WatchConversation";
const sentText = "keep going";

type Clients = ReturnType<typeof createClients>;

// Stream is one WatchConversation call the page opened, with the controller that feeds it while it stays open.
interface Stream {
  path: string;
  controller: ReadableStreamDefaultController<Uint8Array> | null;
}

// FakeServer serves the page's Inbox.Send through a manual FakeInbox, and each WatchConversation as a stream the test
// feeds through emit. Any other call is answered with an empty message.
class FakeServer {
  readonly streams: Stream[] = [];
  readonly inbox = new FakeInbox({ control: { say: () => ({}) }, panes: { sendText: () => ({}) } }, { manual: true });
  readonly clients: Clients;

  constructor() {
    this.clients = clientsOver(
      createTransport({ baseUrl: origin, fetch: (input, init) => this.fetch(input, init) }),
      this.inbox,
    );
  }

  private async fetch(input: RequestInfo | URL, init?: RequestInit): Promise<Response> {
    const path = new URL(new Request(input, init).url).pathname;
    if (path.endsWith("/WatchConversation")) {
      const stream: Stream = { path, controller: null };
      this.streams.push(stream);
      const body = new ReadableStream<Uint8Array>({
        start: (controller) => {
          stream.controller = controller;
        },
      });
      return new Response(body, { status: 200, headers: { "content-type": "application/connect+json" } });
    }
    return new Response("{}", { status: 200, headers: { "content-type": "application/json" } });
  }

  // emit sends one message down the most recently opened stream of path, the one the page reads now: a stream the page
  // stopped and opened again is not the one a delta reaches.
  emit(path: string, message: object): void {
    const open = this.streams.filter((candidate) => candidate.path === path && candidate.controller !== null);
    const stream = open[open.length - 1];
    if (stream?.controller == null) {
      throw new Error(`no stream to ${path} is open`);
    }
    const payload = new TextEncoder().encode(JSON.stringify(message));
    const bytes = new Uint8Array(5 + payload.byteLength);
    new DataView(bytes.buffer).setUint32(1, payload.byteLength);
    bytes.set(payload, 5);
    stream.controller.enqueue(bytes);
  }

  closeStreams(): void {
    for (const stream of this.streams) {
      stream.controller?.close();
      stream.controller = null;
    }
  }
}

// sessionRow is a working headless session, which the page sends to through Control.Say.
const sessionRow: Row = {
  putOff: false,
  tool: "",
  key: "s1",
  id: "s1",
  archiveId: "s1",
  kind: "session",
  label: "notes",
  project: "",
  host: "",
  state: "working",
  summary: "",
  question: "",
  questionHash: "",
  changed: 30,
  seen: 30,
  unseen: false,
  archived: false,
  archiveKind: "session",
};

// paneRow is a working pane on the host box, which the page sends to through Panes.SendText. The cursor rests on it
// first, since it is the first row.
const paneRow: Row = {
  putOff: false,
  tool: "",
  key: "a",
  id: "a",
  archiveId: "",
  kind: "pane",
  label: "api",
  project: "/work/app",
  host: "box",
  state: "working",
  summary: "",
  question: "",
  questionHash: "",
  changed: 300,
  seen: 300,
  unseen: false,
  archived: false,
  archiveKind: "none",
};

// until waits for check, one turn of the event loop at a time, so the renders it lets through are applied.
function until(signal: AbortSignal, check: () => boolean, what: string): Promise<void> {
  return waitUntil(signal, check, what, { step: () => act(turn) });
}

// mounted runs check over the App mounted on the rows and a fake server, on a fake clock. The App is unmounted and the
// DOM removed when the test ends, or as soon as its signal aborts first.
async function mounted(
  t: TestContext,
  rows: Row[],
  check: (container: HTMLElement, fake: FakeServer) => Promise<void>,
): Promise<void> {
  mockTimers(t, ["setTimeout"]);
  const window = installTestDom();
  const container = document.createElement("div");
  document.body.append(container);
  const fake = new FakeServer();
  const teardown = teardownOnce(t.signal, async () => {
    await act(() => {
      render(null, container);
    });
    fake.closeStreams();
    container.remove();
    await removeTestDom(window);
  });
  try {
    await act(() => {
      render(<App rows={rows} now={now} clients={fake.clients} />, container);
    });
    await check(container, fake);
  } finally {
    await teardown();
  }
}

async function press(key: string): Promise<void> {
  await act(() => {
    document.dispatchEvent(new KeyboardEvent("keydown", { key, cancelable: true }));
  });
}

async function pressIn(element: Element, key: string): Promise<void> {
  await act(() => {
    element.dispatchEvent(new KeyboardEvent("keydown", { key, bubbles: true, cancelable: true }));
  });
}

async function typeInto(box: HTMLTextAreaElement, text: string): Promise<void> {
  await act(() => {
    box.value = text;
    box.dispatchEvent(new Event("input", { bubbles: true }));
  });
}

// composer is the reply box the cursor's row shows.
function composer(container: HTMLElement): HTMLTextAreaElement {
  const box = container.querySelector<HTMLTextAreaElement>(".reply:not([hidden]) textarea");
  assert.ok(box, "the reader has a composer");
  return box;
}

// sendKeepGoing moves the cursor down to the session, which the page opens a stream for, presses i, types the text into
// the composer and sends it, and resolves the id the Send went under.
async function sendKeepGoing(signal: AbortSignal, container: HTMLElement, fake: FakeServer): Promise<string> {
  await press("j");
  await until(signal, () => fake.streams.some((stream) => stream.path === sessionWatchPath), "the session stream");
  await press("i");
  await typeInto(composer(container), sentText);
  await pressIn(composer(container), "Enter");
  await until(signal, () => fake.inbox.messages.length === 1, "the message's Send");
  return fake.inbox.messages[0].id;
}

// leaveComposer takes the focus off the reply box, so the keys that follow reach the page's keymap rather than the box.
async function leaveComposer(): Promise<void> {
  await act(() => {
    (document.activeElement as HTMLElement | null)?.blur();
  });
}

// sentAndCleared hands the Send of id its sent answer, and waits until the composer's draft has cleared.
async function sentAndCleared(
  signal: AbortSignal,
  container: HTMLElement,
  fake: FakeServer,
  id: string,
): Promise<void> {
  fake.inbox.sent(id);
  await until(signal, () => composer(container).value === "", "the sent draft cleared");
}

// sendingRows are the sending rows the cursor's reader draws.
function sendingRows(container: HTMLElement): Element[] {
  return Array.from(container.querySelectorAll('[aria-label="reader"] .reader .sending-row'));
}

// storedRows are the rows the cursor's reader draws for the owner's own prompts the conversation holds, as opposed to
// sending rows and the rules and lines of the conversation.
function storedRows(container: HTMLElement): Element[] {
  return Array.from(container.querySelectorAll('[aria-label="reader"] .reader > .t.owner-turn:not(.sending-row)'));
}

// trayRows are the rows of the queue tray the dock draws.
function trayRows(container: HTMLElement): Element[] {
  return Array.from(container.querySelectorAll(".tray .tray-row"));
}

// labelOf is the label of the block a row draws.
function labelOf(row: Element): string | null {
  return row.querySelector(".block .label")?.textContent ?? null;
}

// youWith are the YOU blocks the cursor's reader draws whose text holds words, sending or stored.
function youWith(container: HTMLElement, words: string): Element[] {
  return Array.from(container.querySelectorAll('[aria-label="reader"] .reader .block.you')).filter((block) =>
    (block.textContent ?? "").includes(words),
  );
}

// heldItems is a stream delta that resets the conversation to items.
function heldItems(items: object[]): object {
  return { transcript: "t1", seq: "1", reset: true, items };
}

// echo is a prompt item of text that the transcript holds with no message id, as the transcript echoes a sent message.
function echo(text: string): object {
  return { kind: "prompt", text, time: "100" };
}

// newestPage is the newest 30 items of a conversation that holds more than 30 after the message sent under id: none of
// them is the message's prompt, so a page holding only them has no prompt to clear the message by.
function newestPage(): object[] {
  return Array.from({ length: 30 }, (_, index) => echo(`a later message ${index + 1}`));
}

test("SendingClearsOffScreen: an entry sent while its row is shown leaves once its receipt and the first delta of the row's reopened stream arrive, though the page holds only the newest page without the prompt", (t) =>
  mounted(t, [paneRow, sessionRow], async (container, fake) => {
    const id = await sendKeepGoing(t.signal, container, fake);
    await sentAndCleared(t.signal, container, fake, id);
    assert.deepEqual(sendingRows(container).map(labelOf), ["SENDING"], "the row is marked SENDING after the sent answer");

    await leaveComposer();
    await press("k");
    await until(t.signal, () => sendingRows(container).length === 0, "the cursor moved to the pane");

    fake.inbox.deliver(id);
    await press("j");
    await until(
      t.signal,
      () => fake.streams.filter((stream) => stream.path === sessionWatchPath).length === 2,
      "the session stream opened again",
    );
    fake.emit(sessionWatchPath, heldItems(newestPage()));
    await until(
      t.signal,
      () => storedRows(container).some((row) => (row.textContent ?? "").includes("a later message 30")),
      "the newest page drawn",
    );

    assert.equal(sendingRows(container).length, 0, "no row draws as SENDING once the receipt and the delta have arrived");
    assert.equal(youWith(container, sentText).length, 0, "the message is drawn by no YOU block");
  }));

test("SendingClearsOffScreen: an entry whose receipt has not arrived still draws as SENDING after deltas arrive", (t) =>
  mounted(t, [paneRow, sessionRow], async (container, fake) => {
    const id = await sendKeepGoing(t.signal, container, fake);
    await sentAndCleared(t.signal, container, fake, id);

    fake.emit(sessionWatchPath, heldItems([echo("an earlier message")]));
    await until(t.signal, () => storedRows(container).length === 1, "the reset drawn");
    fake.emit(sessionWatchPath, { transcript: "t1", seq: "2", items: [echo("a later message")] });
    await until(t.signal, () => storedRows(container).length === 2, "the later delta drawn");

    assert.deepEqual(sendingRows(container).map(labelOf), ["SENDING"], "the row still draws as SENDING");
    assert.equal(sendingRows(container)[0]?.textContent, `SENDING${sentText}`, "the sending row says its label and its text");
    assert.equal(youWith(container, sentText).length, 1, "the message is drawn once, as the sending row");
  }));

test("SendingClearsOffScreen: a queued message the row's queue holds draws once, in the tray", (t) =>
  mounted(t, [paneRow, sessionRow], async (container, fake) => {
    const id = await sendKeepGoing(t.signal, container, fake);
    fake.inbox.queue(id);
    await until(t.signal, () => composer(container).value === "", "the queued draft left the box");

    fake.emit(sessionWatchPath, {
      transcript: "t1",
      seq: "1",
      items: [],
      queued: [{ promptId: id, text: sentText, state: "queued", waits: "start" }],
    });
    await until(
      t.signal,
      () => sendingRows(container).length === 0 && trayRows(container).length === 1,
      "the queued message drawn in the tray alone",
    );

    assert.equal(sendingRows(container).length, 0, "the queued message draws no SENDING row");
    assert.equal(youWith(container, sentText).length, 0, "the queued message draws no YOU block in the reader");
    assert.equal(
      trayRows(container).filter((row) => (row.textContent ?? "").includes(sentText)).length,
      1,
      "the queued message draws once, in the tray",
    );
  }));
