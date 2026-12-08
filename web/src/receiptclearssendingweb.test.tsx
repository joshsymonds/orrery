import assert from "node:assert/strict";
import { type TestContext, test } from "node:test";

import { Code } from "@connectrpc/connect";
import { render } from "preact";
import { act } from "preact/test-utils";

import { App } from "./app";
import { type createClients, createTransport } from "./client";
import { dockLines } from "./dockwords";
import { FakeInbox, clientsOver } from "./fakeinbox";
import type { Row } from "./rows";
import { mockTimers } from "./testclock";
import { installTestDom, removeTestDom, teardownOnce } from "./testdom";
import { turn, until as waitUntil } from "./testwait";

// The page's sent message, its receipt and the conversation that holds its prompt, through a manual fake inbox: the
// Send of each message is held until the test answers it, and its receipt comes when the test hands it out. Each
// test's name carries the token ReceiptClearsSendingWeb. Each test runs on a fake clock, so none waits on the real one.

const now = 1000;
const origin = "https://orrery.test";
const sessionWatchPath = "/orrery.v1.Sessions/WatchConversation";
const paneWatchPath = "/orrery.v1.Panes/WatchConversation";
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

  // emit sends one message down the first open stream of path.
  emit(path: string, message: object): void {
    const stream = this.streams.find((candidate) => candidate.path === path && candidate.controller !== null);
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

// paneRow is a working pane on the host box, which the page sends to through Panes.SendText.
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

// alertText is the text of the refusal line the dock draws, or the empty string when none is drawn.
function alertText(container: HTMLElement): string {
  return container.querySelector('.send p.inote[role="alert"]')?.textContent ?? "";
}

// statusText is the text of the note the dock draws, or the empty string when none is drawn.
function statusText(container: HTMLElement): string {
  return container.querySelector('.send p.inote[role="status"]')?.textContent ?? "";
}

// heldItems is a stream delta that resets the conversation to items.
function heldItems(items: object[]): object {
  return { transcript: "t1", seq: "1", reset: true, items };
}

// echo is a prompt item of text that the transcript holds with no message id, as the transcript echoes a sent message.
function echo(text: string): object {
  return { kind: "prompt", text, time: "100" };
}

// promptWithId is a prompt item of text whose message is id: the conversation's own prompt for the message sent under
// id. It carries no prompt id, so only its message can match the row.
function promptWithId(text: string, id: string): object {
  return { kind: "prompt", text, time: "100", message: id };
}

// vocabulary lists each element of a row, the row included, as its tag and classes: the elements and classes the page
// draws for it.
function vocabulary(row: Element): string[] {
  return [row, ...Array.from(row.querySelectorAll("*"))].map((element) => `${element.tagName}.${element.className}`);
}

test("ReceiptClearsSendingWeb: the row stays marked SENDING after the sent answer, and after the transcript echoes its text with no receipt", (t) =>
  mounted(t, [paneRow], async (container, fake) => {
    await press("i");
    await typeInto(composer(container), sentText);
    await pressIn(composer(container), "Enter");
    await until(t.signal, () => fake.inbox.messages.length === 1, "the message's Send");
    await sentAndCleared(t.signal, container, fake, fake.inbox.messages[0].id);
    assert.deepEqual(
      sendingRows(container).map(labelOf),
      ["SENDING"],
      "the row is marked SENDING after the sent answer",
    );

    await until(t.signal, () => fake.streams.some((stream) => stream.path === paneWatchPath), "the pane stream");
    fake.emit(paneWatchPath, heldItems([echo(sentText)]));
    await until(t.signal, () => storedRows(container).length === 1, "the echo drawn as a row of its own");
    assert.deepEqual(
      sendingRows(container).map(labelOf),
      ["SENDING"],
      "the row is still marked SENDING after the echo with no receipt",
    );
  }));

test("ReceiptClearsSendingWeb: the mark goes on the delivered receipt, and the row draws as the owner's own row", (t) =>
  mounted(t, [paneRow, sessionRow], async (container, fake) => {
    const id = await sendKeepGoing(t.signal, container, fake);
    await sentAndCleared(t.signal, container, fake, id);
    fake.inbox.deliver(id);
    await until(t.signal, () => sendingRows(container).length === 0, "the mark goes");

    const [block] = youWith(container, sentText);
    assert.ok(block, "the row draws as a YOU block");
    assert.equal(labelOf(block), "YOU", "the row is labelled YOU");
    assert.equal(block.classList.contains("pending"), false, "the row is no longer pending");
  }));

test("ReceiptClearsSendingWeb: one row once the prompt with that message id arrives", (t) =>
  mounted(t, [paneRow, sessionRow], async (container, fake) => {
    const id = await sendKeepGoing(t.signal, container, fake);
    await sentAndCleared(t.signal, container, fake, id);
    fake.emit(sessionWatchPath, heldItems([promptWithId(sentText, id)]));
    await until(
      t.signal,
      () => storedRows(container).length === 1 && sendingRows(container).length === 0,
      "the stored prompt replaces the sending row",
    );

    assert.equal(youWith(container, sentText).length, 1, "one row holds the message");
  }));

test("ReceiptClearsSendingWeb: a failed receipt takes the row away, puts the text back after any text typed since, and shows the not-sent line", (t) =>
  mounted(t, [paneRow, sessionRow], async (container, fake) => {
    const id = await sendKeepGoing(t.signal, container, fake);
    await sentAndCleared(t.signal, container, fake, id);
    await typeInto(composer(container), "and then");
    fake.inbox.fail(id, Code.FailedPrecondition, "the session is not taking messages");
    await until(
      t.signal,
      () => alertText(container) !== "" && sendingRows(container).length === 0,
      "the row goes and the not-sent line is drawn",
    );

    assert.equal(
      composer(container).value,
      "and then\n\nkeep going",
      "the text is back in the box after the text typed since",
    );
    assert.equal(alertText(container), dockLines.sendRefused, "the not-sent line is drawn");
  }));

test("ReceiptClearsSendingWeb: a failed receipt leaves no id for the next send of the text to reuse", (t) =>
  mounted(t, [paneRow, sessionRow], async (container, fake) => {
    const id = await sendKeepGoing(t.signal, container, fake);
    await sentAndCleared(t.signal, container, fake, id);
    fake.inbox.fail(id, Code.FailedPrecondition, "the session is not taking messages");
    await until(t.signal, () => alertText(container) !== "", "the not-sent line");

    await pressIn(composer(container), "Enter");
    await until(t.signal, () => fake.inbox.messages.length === 2, "the second Send");
    assert.notEqual(fake.inbox.messages[1].id, id, "the text sent again mints a new id");
  }));

test("ReceiptClearsSendingWeb: a queued receipt shows the Queued line, and the row stays marked until its receipt is delivered", (t) =>
  mounted(t, [paneRow], async (container, fake) => {
    await press("i");
    await typeInto(composer(container), sentText);
    await pressIn(composer(container), "Enter");
    await until(t.signal, () => fake.inbox.messages.length === 1, "the message's Send");
    fake.inbox.queue(fake.inbox.messages[0].id);
    await until(t.signal, () => statusText(container) !== "", "the Queued line");

    assert.equal(statusText(container), dockLines.sendQueued("box"), "the Queued line is drawn");
    assert.deepEqual(sendingRows(container).map(labelOf), ["SENDING"], "the row stays marked SENDING");
  }));

test("ReceiptClearsSendingWeb: the sent row and the delivered row draw only the elements, classes and words the page draws today", (t) =>
  mounted(t, [paneRow, sessionRow], async (container, fake) => {
    const id = await sendKeepGoing(t.signal, container, fake);
    await sentAndCleared(t.signal, container, fake, id);
    fake.emit(sessionWatchPath, heldItems([echo("an earlier message")]));
    await until(t.signal, () => storedRows(container).length === 1, "the ordinary row drawn");
    const ordinary = vocabulary(storedRows(container)[0]);
    const controls = container.querySelectorAll(".send button").length;

    const [sent] = sendingRows(container);
    assert.ok(sent, "the sending row is drawn");
    assert.equal(sent.textContent, `SENDING${sentText}`, "the sending row says only its label and its text");
    assert.deepEqual(
      vocabulary(sent).filter((element) => !ordinary.includes(element)),
      ["DIV.t owner-turn sending-row", "DIV.block you you pending"],
      "the sending row draws an ordinary row's elements, and the sending mark",
    );

    fake.inbox.deliver(id);
    await until(t.signal, () => sendingRows(container).length === 0, "the mark goes");
    const [block] = youWith(container, sentText);
    assert.ok(block, "the delivered row draws");
    assert.deepEqual(
      vocabulary(block.closest(".t") ?? block).filter((element) => !ordinary.includes(element)),
      [],
      "the delivered row draws only an ordinary row's elements and classes",
    );
    assert.equal(block.closest(".t")?.textContent, `YOU${sentText}`, "the delivered row says only YOU and its text");
    assert.equal(container.querySelectorAll(".send button").length, controls, "no control is drawn");
  }));
