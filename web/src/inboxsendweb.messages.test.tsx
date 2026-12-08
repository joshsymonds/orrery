import assert from "node:assert/strict";
import { test } from "node:test";

import { create } from "@bufbuild/protobuf";
import { Code, ConnectError, createRouterTransport, type HandlerContext, type Interceptor } from "@connectrpc/connect";
import { render } from "preact";
import { act } from "preact/test-utils";

import { App } from "./app";
import { createClients } from "./client";
import { dockLines } from "./dockwords";
import { FakeInbox } from "./fakeinbox";
import {
  type ClientMessage,
  Inbox,
  InboxSendResponseSchema,
  type InboxSendResponse,
  MessageReceiptSchema,
  ReceiptState,
} from "./gen/orrery/v1/inbox_pb";
import { Events, Panes, Sessions } from "./gen/orrery/v1/orrery_pb";
import type { Row } from "./rows";
import { installTestDom, removeTestDom, teardownOnce } from "./testdom";
import { turn, until as waitUntil } from "./testwait";

// The page's messages to a session and to a pane, sent through Inbox.Send of a fake server whose router serves that call
// and none of the old calls, Control.Say and Panes.SendText. Each test's name carries the token InboxSendWeb.

const now = 1000;
const uuid = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/;
const oldCalls = ["orrery.v1.Control/Say", "orrery.v1.Panes/SendText"];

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
function serve(answer?: (message: ClientMessage) => InboxSendResponse): Served {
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
  const clients = createClients(transport, { storage: null, clock: { now: () => 0 } });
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

// press sends a key to the document, where the App reads its keys.
async function press(key: string): Promise<void> {
  await act(() => {
    document.dispatchEvent(new KeyboardEvent("keydown", { key, cancelable: true }));
  });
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
    await press("i");
    await typeInto(composer(container), "keep going");
    await pressIn(composer(container), "Enter");
    await until(t.signal, () => served.inbox.messages.length === 1, "the message to the pane");
    await until(t.signal, () => composer(container).value === "", "the sent draft cleared");

    await act(() => {
      composer(container).blur();
    });
    await press("j");
    assert.equal(cursorKey(container), "s1", "the cursor moves to the session");
    await press("i");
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
    await press("i");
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
      await press("i");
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
