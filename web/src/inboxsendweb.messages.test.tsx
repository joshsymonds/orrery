import * as nav from "./testnavigation";
import assert from "node:assert/strict";
import { test, type TestContext } from "node:test";

import { create } from "@bufbuild/protobuf";
import { Code, ConnectError, createRouterTransport, type HandlerContext, type Interceptor } from "@connectrpc/connect";
import { render } from "preact";
import { act } from "preact/test-utils";

import { App } from "./app";
import { fieldReading } from "./fieldreading";
import { createClients } from "./client";
import { deviceStorageKey } from "./device";
import { dockLines } from "./dockwords";
import { FakeInbox } from "./fakeinbox";
import {
  type ClientMessage,
  Inbox,
  InboxSendResponseSchema,
  type InboxSendResponse,
  MessageReceiptSchema,
  ReceiptState,
} from "./gen/vada/v1/inbox_pb";
import { Events, Panes, Sessions } from "./gen/vada/v1/vada_pb";
import type { Row } from "./rows";
import { installTestDom, removeTestDom, teardownOnce } from "./testdom";
import { turn, until as waitUntil } from "./testwait";

// The page's messages to a session and to a pane, sent through Inbox.Send of a fake server whose router serves that call
// and none of the old calls, Control.Say and Panes.SendText. Each test's name carries the token InboxSendWeb.

const now = 1000;
const uuid = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/;
const oldCalls = ["vada.v1.Control/Say", "vada.v1.Panes/SendText"];

// Served is the fake server a test mounts the App over: the clients it makes its calls through, the messages the inbox
// received, and each Connect procedure the page called, in order.
interface Served {
  clients: ReturnType<typeof createClients>;
  inbox: FakeInbox;
  procedures: string[];
}

// quiet is a stream that sends no message and stays open until its call aborts, as a quiet host's conversation does.
async function* quiet(_request: unknown, context: HandlerContext): AsyncGenerator<never, void> {
  await new Promise<void>((resolve) => {
    if (context.signal.aborted) {
      resolve();
    } else {
      context.signal.addEventListener("abort", () => resolve(), { once: true });
    }
  });
}

// serve makes the fake server. Its router serves Inbox.Send through the fake inbox, or through answer when a test gives
// one, and the streams the App reads, and no other call. The server carries each say and send-text in process, as it
// carries them to its own Say and SendText, so the inbox answers them at once.
function serve(answer?: (message: ClientMessage) => InboxSendResponse | Promise<InboxSendResponse>, storage: Storage | null = null): Served {
  const inbox = new FakeInbox({ control: { say: () => ({}) }, panes: { sendText: () => ({}) } });
  const procedures: string[] = [];
  const record: Interceptor = (next) => (request) => {
    procedures.push(`${request.service.typeName}/${request.method.name}`);
    return next(request);
  };
  const transport = createRouterTransport(
    (router) => {
      if (answer === undefined) {
        inbox.register(router);
      } else {
        router.service(Inbox, {
          send: (request) => {
            if (request.message === undefined) {
              throw new ConnectError("the send names no message", Code.InvalidArgument);
            }
            return answer(request.message);
          },
        });
      }
      router.service(Sessions, { watchConversation: quiet });
      router.service(Panes, { watchConversation: quiet });
      router.service(Events, { watch: quiet });
    },
    { transport: { interceptors: [record] } },
  );
  const clients = createClients(transport, { storage, clock: { now: () => 0 } });
  inbox.attach(clients.outbox);
  return { clients, inbox, procedures };
}

// sentTextOf is the pane, host and text of the send-text a message carries, which the test asserts it is.
function sentTextOf(message: ClientMessage): { pane: string; host: string; text: string } {
  assert.ok(message.body.case === "sendText", "the message is a send_text");
  const { pane, host, text } = message.body.value;
  return { pane, host, text };
}

// sayOf is the id, text and prompt id of the say a message carries, which the test asserts it is.
function sayOf(message: ClientMessage): { id: string; text: string; promptId: string } {
  assert.ok(message.body.case === "say", "the message is a say");
  const { id, text, promptId } = message.body.value;
  return { id, text, promptId };
}

// row is a synthetic row over the given fields. Its changed and seen times are equal, so it reads as seen and arms no
// seen dwell.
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

const paneRow = row({ key: "a", label: "api", state: "working", changed: 300, seen: 300 });
const sessionRow = row({
  key: "s1",
  id: "s1",
  archiveId: "s1",
  kind: "session",
  label: "notes",
  project: "",
  host: "",
  state: "working",
  changed: 30,
  seen: 30,
});

// until waits as escape.test.tsx's does: each round steps by turn inside act, so the renders it lets through apply. It
// reads no clock and arms no timer.
function until(signal: AbortSignal, check: () => boolean, what: string): Promise<void> {
  return waitUntil(signal, check, what, { step: () => act(turn) });
}

// withApp mounts the App over the rows and the fake server in a fresh DOM and runs check. The App is unmounted and the
// DOM removed when the test ends, or as soon as its signal aborts first.
async function withApp(
  signal: AbortSignal,
  rows: Row[],
  check: (container: HTMLElement, served: Served) => Promise<void>,
  answer?: (message: ClientMessage) => InboxSendResponse,
): Promise<void> {
  const window = installTestDom();
  const container = document.createElement("div");
  document.body.append(container);
  const served = serve(answer);
  const teardown = teardownOnce(signal, async () => {
    await act(() => {
      render(null, container);
    });
    container.remove();
    await removeTestDom(window);
  });
  try {
    await act(() => {
      render(<App rows={rows} now={now} clients={served.clients} />, container);
    });
    await check(container, served);
  } finally {
    await teardown();
  }
}

// pressIn sends a key to the element.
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

function cursorKey(container: HTMLElement): string | null {
  return container.querySelector(".row.cur")?.getAttribute("data-key") ?? null;
}

test("InboxSendWeb: a message to a session and one to a pane each go through Inbox.Send with an id and a rising device_seq, and no old call is made", (t) =>
  withApp(t.signal, [paneRow, sessionRow], async (container, served) => {

    await typeInto(composer(container), "keep going");
    await pressIn(composer(container), "Enter");
    await until(t.signal, () => served.inbox.messages.length === 1, "the message to the pane");
    await until(t.signal, () => composer(container).value === "", "the sent draft cleared");

    await act(() => {
      composer(container).blur();
    });
    await nav.rowAt(1);
    assert.equal(cursorKey(container), "s1", "the cursor moves to the session");

    await typeInto(composer(container), "and then");
    await pressIn(composer(container), "Enter");
    await until(t.signal, () => served.inbox.messages.length === 2, "the message to the session");

    const [toPane, toSession] = served.inbox.messages;
    assert.deepEqual(sentTextOf(toPane), { pane: "a", host: "box", text: "keep going" });
    assert.deepEqual(sayOf(toSession), { id: "s1", text: "and then", promptId: toSession.id });
    assert.match(toPane.id, uuid, "the pane's message carries an id");
    assert.match(toSession.id, uuid, "the session's message carries an id");
    assert.ok(toSession.deviceSeq > toPane.deviceSeq, "the device_seq rises from one message to the next");
    assert.deepEqual(
      served.procedures.filter((procedure) => oldCalls.includes(procedure)),
      [],
      "no old call is made",
    );
  }));

test("InboxSendWeb: the same text sent again after Send got no answer carries the same id", (t) =>
  withApp(t.signal, [sessionRow], async (container, served) => {
    served.inbox.refuseNext(new ConnectError("no answer", Code.Unavailable));

    await typeInto(composer(container), "keep going");
    await pressIn(composer(container), "Enter");
    await until(t.signal, () => container.querySelector(".dock .inote") !== null, "the unanswered send's note");
    assert.equal(composer(container).value, "keep going", "the draft is kept");

    await pressIn(composer(container), "Enter");
    await until(t.signal, () => served.inbox.messages.length === 2, "the repeat send");
    const [first, repeat] = served.inbox.messages;
    assert.equal(repeat.id, first.id, "the repeat carries the same id");
    assert.equal(repeat.deviceSeq, first.deviceSeq, "the repeat carries the same device_seq");
    assert.deepEqual(sayOf(repeat), sayOf(first), "the repeat says the same text to the same session");
  }));

test("InboxSendWeb: a Send that answers its message failed shows the refusal line and keeps the draft", (t) =>
  withApp(
    t.signal,
    [sessionRow],
    async (container) => {

      await typeInto(composer(container), "keep going");
      await pressIn(composer(container), "Enter");
      await until(t.signal, () => container.querySelector('.send p.inote[role="alert"]') !== null, "the refusal line");
      assert.equal(container.querySelector('.send p.inote[role="alert"]')?.textContent, dockLines.sendRefused);
      assert.equal(composer(container).value, "keep going", "the draft is kept");
    },
    (message) =>
      create(InboxSendResponseSchema, {
        receipt: create(MessageReceiptSchema, {
          id: message.id,
          state: ReceiptState.FAILED,
          code: "failed_precondition",
          reason: "the session is not taking messages",
        }),
      }),
  ));

const words = "  keep going\nexactly  ";

// Each load creates a new App and outbox. Only the device's browser storage survives.
function restartable(t: TestContext, field = false) {
  const win = installTestDom();
  const root = document.createElement("div");
  document.body.append(root);
  t.after(async () => {
    await act(() => render(null, root));
    await removeTestDom(win);
  });
  const messages: ClientMessage[] = [];
  async function load(device = "first", row = sessionRow, answer?: Parameters<typeof serve>[0]) {
    await act(() => render(null, root));
    window.localStorage.setItem(deviceStorageKey, device);
    const { clients } = serve((message) => {
      messages.push(message);
      if (answer) return answer(message);
      throw new ConnectError("response lost", Code.DeadlineExceeded);
    }, window.localStorage);
    await act(() => render(<App rows={[row]} now={now} clients={clients}
      fieldThread={field ? fieldReading("profile", row.id, "copy", true) : undefined} />, root));
    return clients;
  }
  const box = () => composer(root);
  const send = async (text?: string) => {
    if (text !== undefined) await typeInto(box(), text);
    await pressIn(box(), "Enter");
    await act(turn);
  };
  return { load, messages, box, send, root };
}

test("Say restart while Send is in flight restores only its device and session and retries explicitly", async (t) => {
  const { load, messages, box, send } = restartable(t);
  await load("first", sessionRow, () => new Promise(() => {}));
  await send(words);
  assert.equal(messages.length, 1);
  await load("second");
  assert.equal(box().value, "");
  await load("first", { ...sessionRow, id: "other", key: "other" });
  assert.equal(box().value, "");
  await load("first", sessionRow, ({ id }) =>
    create(InboxSendResponseSchema, { receipt: { id, state: ReceiptState.DELIVERED } }),
  );
  assert.equal(messages.length, 1, "no load sends a message");
  assert.equal(box().value, words);
  await send();
  assert.deepEqual(messages[1], messages[0]);
  assert.equal(box().value, "");
  await load();
  assert.equal(box().value, "");
  await send(words);
  assert.notEqual(messages[2].id, messages[0].id);
  assert.equal(messages[2].deviceSeq, 2n);
});

test("Say restart after timeout keeps identity until a matching final receipt", async (t) => {
  const { load, messages, box, send } = restartable(t);
  await load();
  await send(words);
  const clients = await load();
  await send(words);
  assert.deepEqual(messages[1], messages[0]);
  const receipts = new FakeInbox();
  receipts.attach(clients.outbox);
  await act(async () => receipts.deliver("unrelated"));
  assert.equal(box().value, words);
  await act(async () => receipts.deliver(messages[0].id));
  await act(turn);
  assert.equal(box().value, "");
  await send(words);
  assert.notEqual(messages[2].id, messages[0].id);
});

test("Say restart forgets a canceled draft and a changed body gets its own id", async (t) => {
  const { load, messages, box, send } = restartable(t);
  await load();
  await send(words);
  await load();
  assert.equal(box().value, words);
  await send(words.trim());
  assert.notEqual(messages[1].id, messages[0].id);
  await typeInto(box(), "");
  await load();
  assert.equal(box().value, "");
  assert.equal(messages.length, 2);
  await send(words.trim());
  assert.notEqual(messages[2].id, messages[1].id);
});

test("Say restart keeps a SENT message through its failed receipt without overwriting new input", async (t) => {
  const { load, messages, box, send, root } = restartable(t);
  await load("first", sessionRow, ({ id }) =>
    create(InboxSendResponseSchema, { receipt: { id, state: ReceiptState.SENT } }),
  );
  await send(words);
  assert.equal(box().value, "");
  const clients = await load();
  assert.equal(messages.length, 1);
  assert.equal(box().value, "");
  await typeInto(box(), "next");
  const receipts = new FakeInbox();
  receipts.attach(clients.outbox);
  await act(async () => receipts.fail(messages[0].id, Code.FailedPrecondition, "refused"));
  assert.equal(box().value, "next\n\n" + words);
  assert.equal(root.querySelector(".dock .inote")?.textContent, dockLines.sendRefused);
  await send(words);
  assert.notEqual(messages[1].id, messages[0].id);
});

test("Say restart checks a still SENT message under its original id until delivery", async (t) => {
  const { load, messages, send, box } = restartable(t);
  await load("first", sessionRow, ({ id }) =>
    create(InboxSendResponseSchema, { receipt: { id, state: ReceiptState.SENT } }),
  );
  await send(words);
  await load("first", sessionRow, ({ id }) =>
    create(InboxSendResponseSchema, { receipt: { id, state: ReceiptState.DELIVERED } }),
  );
  await send(words);
  assert.deepEqual(messages[1], messages[0]);
  assert.equal(box().value, "");
  await send(words);
  assert.notEqual(messages[2].id, messages[0].id);
});

test("Say delivery before Send answers clears only the unchanged draft", async (t) => {
  const { load, messages, send, box } = restartable(t);
  const clients = await load("first", sessionRow, () => new Promise(() => {}));
  await send(words);
  const receipts = new FakeInbox();
  receipts.attach(clients.outbox);
  await act(async () => receipts.deliver(messages[0].id));
  await act(turn);
  assert.equal(box().value, "");
  await load();
  assert.equal(box().value, "");
});


test("Field retains identical drafts independently across a late receipt, switches and remount", async t => {
  const win = installTestDom();
  const container = document.createElement("div");
  document.body.append(container);
  const sent: ClientMessage[] = [];
  let finish!: () => void;
  const waiting = new Promise<void>(resolve => { finish = resolve; });
  const { clients } = serve(async message => {
    sent.push(message);
    await waiting;
    return create(InboxSendResponseSchema, { receipt: { id:message.id, state:ReceiptState.DELIVERED } });
  });
  const other = {...sessionRow,key:"s2",id:"s2",archiveId:"s2"};
  const draw = async (item: Row) => {
    await act(() => {
      render(<App key={item.id} clients={clients} now={now} rows={[item]} restoredRow={item}
        fieldThread={fieldReading("profile", item.id, "copy", true)} />, container);
    });
  };
  try {
    await draw(sessionRow);
    assert.ok(!container.querySelector(".inbox"));
    await typeInto(composer(container), "same");
    await pressIn(composer(container), "Enter");
    await until(t.signal, () => sent.length === 1, "A sends");
    assert.equal(fieldReading("profile",sessionRow.id,"copy",true).pane.draft,"same");
    await draw(other);
    await typeInto(composer(container), "same");
    finish();
    await act(turn);
    await draw(sessionRow);
    assert.equal(composer(container).value, "");
    await draw(other);
    assert.equal(composer(container).value, "same");
    assert.equal(fieldReading("different", other.id, "copy", true).pane.draft, "");
    assert.deepEqual(sent.map(m => sayOf(m).id), ["s1"]);
  } finally {
    finish();
    await act(() => render(null, container));
    container.remove();
    await removeTestDom(win);
  }
});

test("Field keeps a retyped identical draft after delivery and reload", async t => {
  const { load, messages, send, box } = restartable(t, true);
  const clients = await load("first", sessionRow, () => new Promise(() => {}));
  await send(words);
  await until(t.signal, () => messages.length === 1, "send");
  await typeInto(box(), "edited");
  await typeInto(box(), words);
  const receipts = new FakeInbox();
  receipts.attach(clients.outbox);
  await act(async () => receipts.deliver(messages[0].id));
  await act(turn);
  assert.equal(box().value, words);
  await load();
  assert.equal(box().value, words);
});

test("Field reload retries the original request until an edit detaches it", async t => {
  const { load, messages, send } = restartable(t, true);
  await load();
  await send(words);
  await until(t.signal, () => messages.length === 1, "send");
  const journal = window.sessionStorage;
  const device = window.localStorage;
  assert.ok(!Object.keys(device).some(key => key.startsWith("vada.say.")));
  assert.ok(Object.keys(journal).some(key => key.startsWith("vada.say.")));
  const next = restartable(t, true);
  Object.defineProperty(window, "sessionStorage", { value: journal });
  Object.defineProperty(window, "localStorage", { value: device });
  await next.load();
  assert.equal(next.box().value, words);
  await next.send();
  await until(t.signal, () => next.messages.length === 1, "retry");
  assert.deepEqual(next.messages[0], messages[0]);
  await next.load();
  await typeInto(next.box(), "edited");
  await typeInto(next.box(), words);
  await next.send();
  await until(t.signal, () => next.messages.length === 2, "edited send");
  assert.notEqual(next.messages[1].id, messages[0].id);
});

test("Field saves the caret at input and the latest range on blur", async t => {
  const { load, box } = restartable(t, true);
  await load();
  await typeInto(box(), words);
  await load();
  assert.equal(box().selectionStart, words.length);
  box().setSelectionRange(1, 3, "backward");
  box().blur();
  await load();
  assert.deepEqual([box().selectionStart, box().selectionEnd, box().selectionDirection], [1, 3, "backward"]);
});

test("Field warns while a draft cannot be saved and recovers on the next edit", async t => {
  const { load, box, root } = restartable(t, true);
  const storage = window.sessionStorage;
  let full = true;
  Object.defineProperty(window, "sessionStorage", { value: {
    getItem: (key: string) => storage.getItem(key),
    setItem(key: string, value: string) {
      if (full) throw new Error("quota");
      storage.setItem(key, value);
    },
  }});
  await load();
  await typeInto(box(), words);
  assert.match(root.textContent ?? "", /Draft not saved/);
  await load();
  assert.equal(box().value, words);
  full = false;
  await typeInto(box(), "saved");
  assert.match(root.textContent ?? "", /Saved in Chats/);
});

test("restoring a SENT Field message leaves the previous reading position intact", async t => {
  const { load, send, messages, box } = restartable(t, true);
  await load("first", sessionRow, ({ id }) =>
    create(InboxSendResponseSchema, { receipt: { id, state: ReceiptState.SENT } }),
  );
  await send(words);
  await until(t.signal, () => messages.length === 1 && box().value === "", "accepted");
  const reading = () => fieldReading("profile", sessionRow.id, "copy", true);
  const anchor = { entry: "earlier", offset: -14 };
  reading().onReading(anchor);
  await load();
  assert.deepEqual(reading().pane.anchor, anchor);
  assert.equal(messages.length, 1);
});
