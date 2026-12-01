import assert from "node:assert/strict";
import { test } from "node:test";

import { create } from "@bufbuild/protobuf";
import { render } from "preact";
import { act } from "preact/test-utils";

import { App } from "./app";
import { createClients, createTransport } from "./client";
import { liveEpoch } from "./fixtures/clock";
import {
  HeadlessSessionSchema,
  type HeadlessSession,
  HostEntrySchema,
  type HostStatusResponse,
  HostStatusResponseSchema,
  type Pane,
  PaneSchema,
} from "./gen/orrery/v1/orrery_pb";
import { type Row, rowsFrom } from "./rows";
import { installTestDom, removeTestDom, teardownOnce } from "./testdom";
import { turn, until as waitUntil } from "./testwait";

// HostsOffline send: a send's answer shows on the dock. A SendText answered queued shows the queued note under the box, and
// one answered not queued shows none. A Say to a headless session on a host the page judges offline, refused by the
// server, names the host and when it was last heard, and keeps the draft. Each test's name carries the token
// HostsOffline send.

// now is the clock the app reads its times against, in unix seconds: the fixtures' live instant, so no test reads the wall
// clock or runs a timer of its own.
const now = Date.parse(liveEpoch) / 1000;

// serving is the host this server runs on, which answers; den is the host the rows run on, which was last heard three
// minutes before now and so does not answer.
const serving = "halyard";
const den = "den";
const heardSecondsAgo = 180;

const sendTextPath = "/orrery.v1.Panes/SendText";
const sayPath = "/orrery.v1.Control/Say";
const sentText = "keep going";
const serverMessage = "the engine refused the say";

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

// Failure is the Connect error a unary path answers with: its HTTP status, code and message.
interface Failure {
  status: number;
  code: string;
  message: string;
}

// Answers are what each unary path answers with: its reply, or else its failure. A path with neither answers {}.
interface Answers {
  replies: Record<string, object>;
  failures: Record<string, Failure>;
}

// Recording is the transport the app talks through, with every call it made in order. A stream it opens stays open
// with no message, as a conversation whose host does not answer gives.
interface Recording {
  calls: Call[];
  clients: ReturnType<typeof createClients>;
  callsTo(path: string): Call[];
}

function recording(answers: Answers): Recording {
  const calls: Call[] = [];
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
    const failure = answers.failures[path];
    if (failure !== undefined) {
      return new Response(JSON.stringify({ code: failure.code, message: failure.message }), {
        status: failure.status,
        headers: { "content-type": "application/json" },
      });
    }
    return new Response(JSON.stringify(answers.replies[path] ?? {}), {
      status: 200,
      headers: { "content-type": "application/json" },
    });
  };
  const clients = createClients(createTransport({ baseUrl: "https://orrery.test", fetch }));
  return { calls, clients, callsTo: (path) => calls.filter((call) => call.path === path) };
}

// until waits as escape.test.tsx's does: each round steps by turn inside act, so the renders it lets through apply.
function until(signal: AbortSignal, check: () => boolean, what: string): Promise<void> {
  return waitUntil(signal, check, what, { step: () => act(turn) });
}

// withApp mounts the app at a desk width over the rows and the host status given, answering the unary paths as answers
// say, in a fresh DOM, and runs check. The app is unmounted and the DOM removed when the test ends, or as soon as its
// signal aborts first.
async function withApp(
  signal: AbortSignal,
  rows: Row[],
  host: HostStatusResponse,
  answers: Answers,
  check: (container: HTMLElement, recorded: Recording) => Promise<void>,
): Promise<void> {
  const window = installTestDom();
  window.innerWidth = 1024;
  const container = document.createElement("div");
  document.body.append(container);
  const recorded = recording(answers);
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

// draftOf is the text in the cursor's dock box.
function draftOf(container: HTMLElement): string {
  const box = dockOf(container).querySelector("textarea");
  assert.ok(box !== null, "the dock draws its text box");
  return box.value;
}

// noteOf is the send note under the cursor's dock box, or '' when none is drawn.
function noteOf(container: HTMLElement): string {
  return reader(container).querySelector('.send p.inote[role="status"]')?.textContent ?? "";
}

// errorOf is the error line under the cursor's dock box, or '' when none is drawn.
function errorOf(container: HTMLElement): string {
  return reader(container).querySelector('.send p.inote[role="alert"]')?.textContent ?? "";
}

// sendFromDock types text into the cursor's dock and presses its Send, then waits for the call that sends it.
async function sendFromDock(
  signal: AbortSignal,
  container: HTMLElement,
  recorded: Recording,
  path: string,
): Promise<void> {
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
  await until(signal, () => recorded.callsTo(path).length === 1, `the call to ${path}`);
}

test("HostsOffline send: a SendText answered queued shows the queued note under the box, naming the host", (t) =>
  withApp(
    t.signal,
    rowsFrom([pane("%5")], []),
    status(),
    { replies: { [sendTextPath]: { queued: true } }, failures: {} },
    async (container, recorded) => {
      await sendFromDock(t.signal, container, recorded, sendTextPath);
      await until(t.signal, () => draftOf(container) === "", "the send to land and clear the box");
      assert.equal(noteOf(container), "Queued: it lands when den takes it.");
    },
  ));

test("HostsOffline send: a SendText answered not queued shows no queued note", (t) =>
  withApp(
    t.signal,
    rowsFrom([pane("%5")], []),
    status(),
    { replies: { [sendTextPath]: { queued: false } }, failures: {} },
    async (container, recorded) => {
      await sendFromDock(t.signal, container, recorded, sendTextPath);
      await until(t.signal, () => draftOf(container) === "", "the send to land and clear the box");
      assert.equal(noteOf(container), "", "no queued note is drawn");
    },
  ));

test("HostsOffline send: a Say refused as unavailable to a headless session on a host heard 3 min ago names the host and when it was last heard, and keeps the draft", (t) =>
  withApp(
    t.signal,
    rowsFrom([], [], [session("s-1")]),
    status(),
    {
      replies: {},
      failures: { [sayPath]: { status: 503, code: "unavailable", message: serverMessage } },
    },
    async (container, recorded) => {
      await sendFromDock(t.signal, container, recorded, sayPath);
      await until(t.signal, () => errorOf(container) !== "", "the refusal line");
      assert.equal(
        errorOf(container),
        "Not sent: den is offline, last heard 3 min ago. Your draft is kept; send again.",
      );
      assert.equal(draftOf(container), sentText, "the draft is kept");
      assert.equal(
        (container.textContent ?? "").includes(serverMessage),
        false,
        "the server's own message is not shown",
      );
    },
  ));
