import * as nav from "./testnavigation";
import assert from "node:assert/strict";
import { test } from "node:test";

import { create } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { render } from "preact";
import { act } from "preact/test-utils";

import { answer, interrupt } from "./actions";
import { App } from "./app";
import { type createClients, createTransport } from "./client";
import type { Conversation } from "./conversation";
import { accepting, carried, clientsOver, FakeInbox } from "./fakeinbox";
import { ConversationStateSchema, OpenRequestSchema } from "./gen/orrery/v1/orrery_pb";
import type { Row } from "./rows";
import { installTestDom, removeTestDom, teardownOnce } from "./testdom";
import { settledFlag, turn, until as waitUntil } from "./testwait";

// Keys and a session's answer, sent through Inbox.Send by a fake server that serves nothing else a write sends: each other
// call is recorded by its path and answered with an empty message, so a test checks that no old call was made. Each test's
// name carries the token InboxSendWeb or ReceiptResolvesAnswerWeb.

const now = 1000;
const sendKeysPath = "/orrery.v1.Panes/SendKeys";
const answerPath = "/orrery.v1.Control/Answer";
const sessionWatchPath = "/orrery.v1.Sessions/WatchConversation";
const paneWatchPath = "/orrery.v1.Panes/WatchConversation";
// refusedWords is the Ask's note for an answer whose receipt failed.
const refusedWords = "Not answered: the question changed before your answer arrived. This is what it asks now.";
// The turns a test lets a write it started run to its end before it reads what was drawn.
const flushRounds = 10;

type Clients = ReturnType<typeof createClients>;

// Stream is one WatchConversation call the page opened, with the controller that feeds it while it stays open.
interface Stream {
  path: string;
  controller: ReadableStreamDefaultController<Uint8Array> | null;
}

// FakeServer serves the page's Inbox.Send through a FakeInbox. Every other call is recorded by its path and answered with an
// empty message, and each WatchConversation is a stream the test feeds through emit.
class FakeServer {
  // paths is the path of each call that is not an Inbox.Send, in order.
  readonly paths: string[] = [];
  readonly streams: Stream[] = [];
  readonly inbox: FakeInbox;
  readonly clients: Clients;

  constructor(manual: boolean) {
    this.inbox = new FakeInbox(accepting, { manual });
    this.clients = clientsOver(
      createTransport({ baseUrl: "https://orrery.test", fetch: (input, init) => this.fetch(input, init) }),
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
    this.paths.push(path);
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

// paneQuestion is a waiting pane's stored question, which offers two answers, Apple and Pear.
const paneQuestion = JSON.stringify({
  questions: [
    {
      question: "Which fruit?",
      options: [
        { label: "Apple", description: "red" },
        { label: "Pear", description: "green" },
      ],
    },
  ],
});

// paneRow is a waiting pane whose question offers the digits, on the host the page keys it through.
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
  state: "waiting",
  summary: "",
  question: paneQuestion,
  questionHash: "qh-1",
  changed: 300,
  seen: 100,
  unseen: true,
  archived: false,
  archiveKind: "none",
};

// sessionRow is a waiting headless session, whose open request its stream holds.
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
  state: "waiting",
  summary: "",
  question: "",
  questionHash: "",
  changed: 30,
  seen: 30,
  unseen: false,
  archived: false,
  archiveKind: "session",
};

// sessionConversation holds the open request of sessionRow, with two options.
const sessionConversation: Conversation = {
  transcript: "t1",
  seq: 1n,
  items: [],
  oldest: 0n,
  more: false,
  unfinished: [],
  queued: [],
  unsent: [],
  state: create(ConversationStateSchema, {
    request: create(OpenRequestSchema, { id: "req-7", kind: "question", question: "Pick one", options: ["Yes", "No"] }),
  }),
};

// requestStream is the session stream that holds the open request of sessionRow.
const requestStream = {
  transcript: "t1",
  seq: "1",
  reset: true,
  items: [],
  state: { request: { id: "req-7", kind: "question", question: "Pick one", options: ["Yes", "No"] } },
};

// serving runs check over a fake server that is manual, or answers each Send at once, and closes its streams when the test ends.
async function serving(
  signal: AbortSignal,
  manual: boolean,
  check: (fake: FakeServer) => Promise<void>,
): Promise<void> {
  const fake = new FakeServer(manual);
  const teardown = teardownOnce(signal, async () => {
    fake.closeStreams();
  });
  try {
    await check(fake);
  } finally {
    await teardown();
  }
}

// withApp mounts the App over a fake server in a fresh DOM, with rows, and runs check. The App is unmounted and the DOM removed
// when the test ends, or as soon as its signal aborts first.
async function withApp(
  signal: AbortSignal,
  rows: Row[],
  manual: boolean,
  check: (container: HTMLElement, fake: FakeServer) => Promise<void>,
): Promise<void> {
  const window = installTestDom();
  const container = document.createElement("div");
  document.body.append(container);
  const fake = new FakeServer(manual);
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
      render(<App rows={rows} now={now} clients={fake.clients} />, container);
    });
    await check(container, fake);
  } finally {
    await teardown();
  }
}

// until waits for check, one turn of the event loop at a time, so the renders it lets through are applied.
function until(signal: AbortSignal, check: () => boolean, what: string): Promise<void> {
  return waitUntil(signal, check, what, { step: () => act(turn) });
}

// flush lets the writes the page started run to their end, inside act, before a test reads what was drawn.
async function flush(): Promise<void> {
  for (let round = 0; round < flushRounds; round++) {
    await act(turn);
  }
}

// turns lets the writes a test started outside the page run to their end.
async function turns(): Promise<void> {
  for (let round = 0; round < flushRounds; round++) {
    await turn();
  }
}

// press sends one key to the document, as the keyboard does.
async function press(key: string): Promise<void> {
  await act(() => {
    document.dispatchEvent(new KeyboardEvent("keydown", { key, cancelable: true }));
  });
}

function askOf(container: HTMLElement): HTMLElement | null {
  return container.querySelector<HTMLElement>("section.ask");
}

// openPane waits for the pane stream the cursor's row opens, then sends it a reset with no items, so the pane's question draws
// its Ask.
async function openPane(signal: AbortSignal, container: HTMLElement, fake: FakeServer): Promise<void> {
  await until(signal, () => fake.streams.some((stream) => stream.path === paneWatchPath), "the pane stream");
  fake.emit(paneWatchPath, { transcript: "t1", seq: "1", reset: true, items: [] });
  await until(signal, () => askOf(container) !== null, "the Ask");
}

// askNote is the Ask's refusal note, or the empty string while no refusal is drawn.
function askNote(container: HTMLElement): string {
  return container.querySelector(".ask p.inote.error")?.textContent ?? "";
}

// alertTexts is the text of each error line the page draws.
function alertTexts(container: HTMLElement): string[] {
  return [...container.querySelectorAll('[role="alert"]')].map((element) => element.textContent ?? "");
}

test("InboxSendWeb: a key to a pane and a session's answer go through Inbox.Send, each with an id and a rising device_seq", (t) =>
  withApp(t.signal, [paneRow, sessionRow], false, async (container, fake) => {
    await openPane(t.signal, container, fake);
    await nav.answer(2);
    await until(t.signal, () => fake.inbox.messages.length === 1, "the key's Send");
    await nav.rowAt(1);
    await until(t.signal, () => fake.streams.some((stream) => stream.path === sessionWatchPath), "the session stream");
    fake.emit(sessionWatchPath, requestStream);
    await until(t.signal, () => askOf(container) !== null, "the Ask");
    await nav.answer(1);
    await until(t.signal, () => fake.inbox.messages.length === 2, "the answer's Send");

    const [key, reply] = fake.inbox.messages;
    assert.deepEqual(
      carried(fake.inbox.messages, "sendKeys"),
      [{ pane: "a", host: "box", keys: ["2"], expectQuestion: "qh-1" }],
      "the key is carried by its SendKeys body",
    );
    assert.deepEqual(carried(fake.inbox.messages, "answer"), [{ id: "s1", requestId: "req-7", answer: "Yes" }]);
    assert.notEqual(key.id, "", "the key has an id");
    assert.notEqual(reply.id, key.id, "the answer has its own id");
    assert.deepEqual([key.deviceSeq, reply.deviceSeq], [1n, 2n], "each send takes the next device_seq");
    assert.deepEqual(fake.paths.filter((path) => path === sendKeysPath || path === answerPath), [], "no old call is made");
  }));

test("ReceiptResolvesAnswerWeb: a key's answer resolves nothing on its sent receipt, and resolves once its receipt is delivered", (t) =>
  serving(t.signal, true, async (fake) => {
    const sending = answer(fake.clients, paneRow, null, 2);
    const resolved = settledFlag(sending);
    await until(t.signal, () => fake.inbox.messages.length === 1, "the key's Send");
    const [sent] = fake.inbox.messages;
    fake.inbox.sent(sent.id);
    await turns();
    assert.equal(resolved(), false, "the sent receipt resolves nothing");
    fake.inbox.deliver(sent.id);
    assert.equal(await sending, true, "the delivered receipt resolves the answer");
  }));

test("ReceiptResolvesAnswerWeb: a session's answer resolves nothing on its sent receipt, and resolves once its receipt is delivered", (t) =>
  serving(t.signal, true, async (fake) => {
    const sending = answer(fake.clients, sessionRow, sessionConversation, 1);
    const resolved = settledFlag(sending);
    await until(t.signal, () => fake.inbox.messages.length === 1, "the answer's Send");
    const [sent] = fake.inbox.messages;
    fake.inbox.sent(sent.id);
    await turns();
    assert.equal(resolved(), false, "the sent receipt resolves nothing");
    fake.inbox.deliver(sent.id);
    assert.equal(await sending, true, "the delivered receipt resolves the answer");
  }));

test("ReceiptResolvesAnswerWeb: a key whose receipt is delivered succeeds, and the Ask draws no refusal", (t) =>
  withApp(t.signal, [paneRow], false, async (container, fake) => {
    await openPane(t.signal, container, fake);
    await nav.answer(2);
    await until(t.signal, () => fake.inbox.messages.length === 1, "the key's Send");
    await flush();
    assert.equal(askNote(container), "", "no refusal is drawn");
    assert.deepEqual(alertTexts(container), [], "no error line is drawn");
  }));

test("ReceiptResolvesAnswerWeb: a session's answer whose receipt is delivered succeeds, and the Ask draws no refusal", (t) =>
  withApp(t.signal, [sessionRow], false, async (container, fake) => {
    await until(t.signal, () => fake.streams.some((stream) => stream.path === sessionWatchPath), "the session stream");
    fake.emit(sessionWatchPath, requestStream);
    await until(t.signal, () => askOf(container) !== null, "the Ask");
    await nav.answer(1);
    await until(t.signal, () => fake.inbox.messages.length === 1, "the answer's Send");
    await flush();
    assert.equal(askNote(container), "", "no refusal is drawn");
  }));

test("ReceiptResolvesAnswerWeb: a key whose receipt fails rejects with the receipt's reason", (t) =>
  serving(t.signal, true, async (fake) => {
    const failing = answer(fake.clients, paneRow, null, 2);
    await until(t.signal, () => fake.inbox.messages.length === 1, "the key's Send");
    fake.inbox.fail(fake.inbox.messages[0].id, Code.FailedPrecondition, "the pane is gone");
    await assert.rejects(failing, (error: unknown) => {
      const failure = ConnectError.from(error);
      assert.equal(failure.rawMessage, "the pane is gone");
      assert.equal(failure.code, Code.FailedPrecondition);
      return true;
    });
  }));

test("ReceiptResolvesAnswerWeb: a key whose receipt fails draws the Ask's refusal", (t) =>
  withApp(t.signal, [paneRow], true, async (container, fake) => {
    await openPane(t.signal, container, fake);
    await nav.answer(2);
    await until(t.signal, () => fake.inbox.messages.length === 1, "the key's Send");
    fake.inbox.fail(fake.inbox.messages[0].id, Code.FailedPrecondition, "the pane is gone");
    await until(t.signal, () => askNote(container) === refusedWords, "the Ask's refusal");
  }));

test("ReceiptResolvesAnswerWeb: a session's answer whose receipt fails rejects with the receipt's reason", (t) =>
  serving(t.signal, true, async (fake) => {
    const failing = answer(fake.clients, sessionRow, sessionConversation, 1);
    await until(t.signal, () => fake.inbox.messages.length === 1, "the answer's Send");
    fake.inbox.fail(fake.inbox.messages[0].id, Code.FailedPrecondition, "the session is gone");
    await assert.rejects(failing, (error: unknown) => {
      assert.equal(ConnectError.from(error).rawMessage, "the session is gone");
      return true;
    });
  }));

test("ReceiptResolvesAnswerWeb: a session's answer whose receipt fails draws the Ask's refusal", (t) =>
  withApp(t.signal, [sessionRow], true, async (container, fake) => {
    await until(t.signal, () => fake.streams.some((stream) => stream.path === sessionWatchPath), "the session stream");
    fake.emit(sessionWatchPath, requestStream);
    await until(t.signal, () => askOf(container) !== null, "the Ask");
    await nav.answer(1);
    await until(t.signal, () => fake.inbox.messages.length === 1, "the answer's Send");
    fake.inbox.fail(fake.inbox.messages[0].id, Code.FailedPrecondition, "the session is gone");
    await until(t.signal, () => askNote(container) === refusedWords, "the Ask's refusal");
  }));

test("ReceiptResolvesAnswerWeb: a key to a host that is away resolves as sent when queued, and draws the refusal when its receipt later fails", (t) =>
  withApp(t.signal, [{ ...paneRow, host: "den" }], true, async (container, fake) => {
    await openPane(t.signal, container, fake);
    await nav.answer(2);
    await until(t.signal, () => fake.inbox.messages.length === 1, "the key's Send");
    const id = fake.inbox.messages[0].id;
    fake.inbox.queue(id);
    await flush();
    assert.equal(askNote(container), "", "the queued key is no refusal");
    fake.inbox.fail(id, Code.Unavailable, "the host went away");
    await until(t.signal, () => askNote(container) === refusedWords, "the Ask's refusal after the later failure");
  }));

test("ReceiptResolvesAnswerWeb: Escape to a pane draws no line when its receipt is delivered", (t) =>
  withApp(t.signal, [{ ...paneRow, state: "working", question: "", questionHash: "" }], false, async (container, fake) => {
    await press("Escape");
    await until(t.signal, () => fake.inbox.messages.length === 1, "the Escape key's Send");
    await flush();
    assert.deepEqual(alertTexts(container), [], "a delivered Escape is no failure");
  }));

test("ReceiptResolvesAnswerWeb: Escape to a pane resolves none when its key is queued, and draws the interrupt line when the key later fails", (t) =>
  serving(t.signal, true, async (fake) => {
    let later = 0;
    const interrupting = interrupt(fake.clients, { ...paneRow, state: "working" }, () => {
      later += 1;
    });
    await until(t.signal, () => fake.inbox.messages.length === 1, "the Escape key's Send");
    const id = fake.inbox.messages[0].id;
    fake.inbox.queue(id);
    assert.deepEqual(await interrupting, [], "a queued Escape resolves none");
    fake.inbox.fail(id, Code.Unavailable, "the host went away");
    await turns();
    assert.equal(later, 1, "the later failure is told once");
  }));

