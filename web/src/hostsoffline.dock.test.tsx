import assert from "node:assert/strict";
import { test } from "node:test";

import { create, toJson } from "@bufbuild/protobuf";
import { render } from "preact";
import { act } from "preact/test-utils";

import { App } from "./app";
import { createClients, createTransport } from "./client";
import { accepting, carried, clientsOver, FakeInbox, inboxSendPath, sentJson } from "./fakeinbox";
import { liveEpoch } from "./fixtures/clock";
import {
  HeadlessSessionSchema,
  type HeadlessSession,
  HostEntrySchema,
  type HostStatusResponse,
  HostStatusResponseSchema,
  type Pane,
  PaneSchema,
  SayRequestSchema,
  SendTextRequestSchema,
} from "./gen/orrery/v1/orrery_pb";
import { type Row, rowsFrom } from "./rows";
import { installTestDom, removeTestDom, teardownOnce } from "./testdom";
import { turn, until as waitUntil } from "./testwait";

// HostsOffline dock: a conversation on a host that does not answer draws its dock as a live one does, with its text box,
// Send, quick keys, queue and Interrupt, and no does-not-answer line. Each test's name carries the token HostsOffline dock.

// now is the clock the app reads its times against, in unix seconds: the fixtures' live instant, so no test reads the wall
// clock or runs a timer of its own.
const now = Date.parse(liveEpoch) / 1000;

// serving is the host this server runs on, which answers; den is the host the rows run on, which was last heard three
// minutes before now and so does not answer.
const serving = "halyard";
const den = "den";
const heardSecondsAgo = 180;

const pullPath = "/orrery.v1.Panes/PullQueued";
const interruptPath = "/orrery.v1.Control/Interrupt";
const sentText = "keep going";

// status is the host status the app reads: the serving host, which answers, and den, whose last hearing was 3 minutes ago.
function status(): HostStatusResponse {
  return create(HostStatusResponseSchema, {
    host: serving,
    stats: [],
    hosts: [
      create(HostEntrySchema, { name: serving, reachable: true, heard: BigInt(now) }),
      create(HostEntrySchema, { name: den, reachable: false, heard: BigInt(now - heardSecondsAgo) }),
    ],
  });
}

// pane is an invented working pane on den, running in a directory with a Claude session.
function pane(id: string): Pane {
  return create(PaneSchema, {
    id,
    host: den,
    session: "work",
    cwd: "/srv/den/app",
    claudeSession: `claude-${id}`,
    state: "working",
    summary: `pane ${id}`,
    changed: BigInt(now - 60),
    seen: BigInt(now - 60),
  });
}

// session is an invented working headless session on den.
function session(id: string): HeadlessSession {
  return create(HeadlessSessionSchema, {
    id,
    host: den,
    dir: "/srv/den/app",
    headline: `session ${id}`,
    state: "working",
    changed: BigInt(now - 60),
    seen: BigInt(now - 60),
  });
}

// Call is one request the app made: its path, and its body as JSON.
interface Call {
  path: string;
  body: Record<string, unknown>;
}

// Recording is the transport the app talks through, with every call it made in order, and the inbox its messages are
// sent through. A stream it opens stays open with no message, as a conversation whose host does not answer gives. Each
// unary path answers with its reply here, else with {}.
interface Recording {
  calls: Call[];
  // inbox serves the page's Inbox.Send, which carries each message and key the page sends.
  inbox: FakeInbox;
  clients: ReturnType<typeof createClients>;
  callsTo(path: string): Call[];
}

const replies: Record<string, object> = {
  [pullPath]: { text: "" },
  [interruptPath]: { texts: [] },
};

function recording(): Recording {
  const calls: Call[] = [];
  // Each Inbox.Send the page makes is recorded among the calls, in order, as Inbox.Send with its JSON.
  const inbox = new FakeInbox(
    {
      control: { ...accepting.control, say: () => ({}) },
      panes: { ...accepting.panes, sendText: () => ({}) },
    },
    {
      onSend: (message) => {
        calls.push({ path: inboxSendPath, body: sentJson(message) });
      },
    },
  );
  const fetch = async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
    const request = new Request(input, init);
    const path = new URL(request.url).pathname;
    if (path.endsWith("/WatchConversation")) {
      calls.push({ path, body: {} });
      return new Response(new ReadableStream<Uint8Array>(), {
        status: 200,
        headers: { "content-type": "application/connect+json" },
      });
    }
    const bytes = new Uint8Array(await request.arrayBuffer());
    calls.push({ path, body: bytes.byteLength === 0 ? {} : JSON.parse(new TextDecoder().decode(bytes)) });
    return new Response(JSON.stringify(replies[path] ?? {}), {
      status: 200,
      headers: { "content-type": "application/json" },
    });
  };
  const clients = clientsOver(createTransport({ baseUrl: "https://orrery.test", fetch }), inbox);
  return { calls, inbox, clients, callsTo: (path) => calls.filter((call) => call.path === path) };
}

// until waits as escape.test.tsx's does: each round steps by turn inside act, so the renders it lets through apply.
function until(signal: AbortSignal, check: () => boolean, what: string): Promise<void> {
  return waitUntil(signal, check, what, { step: () => act(turn) });
}

// withApp mounts the app at a desk width over the rows and the host status given, in a fresh DOM, and runs check. The app
// is unmounted and the DOM removed when the test ends, or as soon as its signal aborts first.
async function withApp(
  signal: AbortSignal,
  rows: Row[],
  host: HostStatusResponse,
  check: (container: HTMLElement, recorded: Recording) => Promise<void>,
): Promise<void> {
  const window = installTestDom();
  window.innerWidth = 1024;
  const container = document.createElement("div");
  document.body.append(container);
  const recorded = recording();
  const teardown = teardownOnce(signal, async () => {
    await act(() => {
      render(null, container);
    });
    container.remove();
    await removeTestDom(window);
  });
  try {
    await act(() => {
      render(<App rows={rows} now={now} clients={recorded.clients} host={host} />, container);
    });
    await check(container, recorded);
  } finally {
    await teardown();
  }
}

// reader is the cursor's reader column, which holds the title row, the reader and the dock of the row it shows.
function reader(container: HTMLElement): HTMLElement {
  const column = container.querySelector<HTMLElement>('section[aria-label="reader"]');
  assert.ok(column !== null, "the cursor's reader is drawn");
  return column as HTMLElement;
}

// dockOf is the dock the cursor's row draws under its reader.
function dockOf(container: HTMLElement): HTMLElement {
  const dock = reader(container).querySelector<HTMLElement>(".send .dock");
  assert.ok(dock !== null, "the dock is drawn");
  return dock as HTMLElement;
}

// interruptOf is the state line's Interrupt control of a dock, or null when the dock draws none.
function interruptOf(dock: HTMLElement): HTMLButtonElement | null {
  const buttons = dock.querySelectorAll<HTMLButtonElement>(".statebar .end button");
  return Array.from(buttons).find((button) => (button.textContent ?? "").startsWith("Interrupt")) ?? null;
}

// queueTexts is the text of each message in the cursor's queue above its box, oldest first.
function queueTexts(container: HTMLElement): string[] {
  return Array.from(
    reader(container).querySelectorAll(".send .tray-row .text"),
    (text) => text.textContent ?? "",
  );
}

async function press(key: string): Promise<void> {
  await act(() => {
    document.dispatchEvent(new KeyboardEvent("keydown", { key, cancelable: true }));
  });
}

// sendFromDock types text into the cursor's dock and presses its Send, then waits for the message that sends it.
async function sendFromDock(signal: AbortSignal, container: HTMLElement, recorded: Recording): Promise<void> {
  const dock = dockOf(container);
  const box = dock.querySelector("textarea");
  const send = dock.querySelector<HTMLButtonElement>('button[aria-label="send"]');
  assert.ok(box !== null && send !== null, "the dock draws its text box and Send");
  await act(() => {
    box.value = sentText;
    box.dispatchEvent(new Event("input", { bubbles: true }));
  });
  await act(() => {
    send.click();
  });
  await until(signal, () => recorded.inbox.messages.length === 1, "the message sent through Inbox.Send");
}

test("HostsOffline dock: an offline working pane's conversation draws its dock's text box, Send and Interrupt, with no does-not-answer line", (t) =>
  withApp(t.signal, rowsFrom([pane("%5")], []), status(), async (container) => {
    const dock = dockOf(container);
    assert.ok(dock.querySelector("textarea") !== null, "the dock draws its text box");
    assert.ok(dock.querySelector('button[aria-label="send"]') !== null, "the dock draws Send");
    assert.ok(interruptOf(dock) !== null, "the dock draws Interrupt");
    assert.equal((container.textContent ?? "").includes("does not answer"), false, "no does-not-answer line is drawn");
  }));

test("HostsOffline dock: an offline working headless session's conversation draws its dock's text box, Send and Interrupt, with no does-not-answer line", (t) =>
  withApp(t.signal, rowsFrom([], [], [session("s-1")]), status(), async (container) => {
    const dock = dockOf(container);
    assert.ok(dock.querySelector("textarea") !== null, "the dock draws its text box");
    assert.ok(dock.querySelector('button[aria-label="send"]') !== null, "the dock draws Send");
    assert.ok(interruptOf(dock) !== null, "the dock draws Interrupt");
    assert.equal((container.textContent ?? "").includes("does not answer"), false, "no does-not-answer line is drawn");
  }));

test("HostsOffline dock: the quick keys of an offline working pane act as on a live one: i takes the box, and Escape pulls its queued input back and sends the Escape key", (t) =>
  withApp(t.signal, rowsFrom([pane("%5")], []), status(), async (container, recorded) => {
    await press("i");
    assert.equal(document.activeElement === dockOf(container).querySelector("textarea"), true, "i takes the text box");
    await press("Escape");
    await until(t.signal, () => carried(recorded.inbox.messages, "sendKeys").length === 1, "the Escape key");
    assert.equal(recorded.callsTo(pullPath).length, 1, "the queued input is pulled back first");
    assert.deepEqual(carried(recorded.inbox.messages, "sendKeys"), [{ pane: "%5", host: den, keys: ["Escape"] }]);
  }));

test("HostsOffline dock: Escape on an offline working headless session interrupts it through Control.Interrupt", (t) =>
  withApp(t.signal, rowsFrom([], [], [session("s-1")]), status(), async (_container, recorded) => {
    await press("Escape");
    await until(t.signal, () => recorded.callsTo(interruptPath).length === 1, "the interrupt");
    assert.deepEqual(recorded.callsTo(interruptPath)[0].body, { id: "s-1" });
    assert.equal(carried(recorded.inbox.messages, "sendKeys").length, 0, "a session is not sent the Escape key");
  }));

test("HostsOffline dock: Send on an offline working pane sends its text as a send_text through Inbox.Send and draws it in the queue", (t) =>
  withApp(t.signal, rowsFrom([pane("%5")], []), status(), async (container, recorded) => {
    await sendFromDock(t.signal, container, recorded);
    const body = recorded.inbox.messages[0].body;
    assert.ok(body.case === "sendText", "the message is a send_text");
    assert.deepEqual(toJson(SendTextRequestSchema, body.value), { pane: "%5", host: den, text: sentText });
    assert.deepEqual(queueTexts(container), [sentText], "the message is drawn in the queue");
  }));

test("HostsOffline dock: Send on an offline working headless session sends its text as a say through Inbox.Send and draws it in the queue", (t) =>
  withApp(t.signal, rowsFrom([], [], [session("s-1")]), status(), async (container, recorded) => {
    await sendFromDock(t.signal, container, recorded);
    const message = recorded.inbox.messages[0];
    assert.ok(message.body.case === "say", "the message is a say");
    assert.deepEqual(toJson(SayRequestSchema, message.body.value), { id: "s-1", text: sentText, promptId: message.id });
    assert.deepEqual(queueTexts(container), [sentText], "the message is drawn in the queue");
  }));
