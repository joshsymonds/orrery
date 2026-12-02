import assert from "node:assert/strict";
import { type TestContext, test } from "node:test";

import { render } from "preact";
import { act } from "preact/test-utils";

import { App } from "./app";
import { createClients, createTransport } from "./client";
import type { Row } from "./rows";
import { mockTimers } from "./testclock";
import { assertNone, installTestDom, removeTestDom, teardownOnce } from "./testdom";

// InboxMoveQuiet: a list answer that moves conversations, to another project, behind an ended line or to Archived, draws
// no toast at any width. Each test mounts App over invented rows in a fresh DOM and reads the DOM.

const now = 1000;
// wideWidth is past the 760px the wide layout starts at, and narrowWidth is under it.
const wideWidth = 1024;
const narrowWidth = 600;
// layoutWidth is the width the wide layout starts at: a window at 760px is wide.
const layoutWidth = 760;
const widgets = "/home/owner/code/widgets";
const gadgets = "/home/owner/code/gadgets";

// session is a headless session row of the widgets directory, which a list answer gives as done, neither ended nor
// archived, unless the init says otherwise.
function session(id: string, init: Partial<Row> = {}): Row {
  return {
    key: `session:${id}`,
    id,
    archiveId: id,
    kind: "session",
    label: `${id} work`,
    project: widgets,
    host: "",
    state: "done",
    summary: "",
    question: "",
    questionHash: "",
    tool: "",
    putOff: false,
    changed: 0,
    seen: 0,
    unseen: false,
    archived: false,
    archiveKind: "headless",
    ...init,
  };
}

// The rows the tests answer with, each invented. tide is first, so the cursor rests on it until another entry is chosen.
const tide = session("a", { label: "Tide table cache", changed: 400 });
const lamp = session("b", { label: "Lamp reshuffle", changed: 300 });
const rota = session("c", { label: "Rota export", changed: 200 });

interface Call {
  path: string;
  body: unknown;
}

// fakeFetch answers each unary call with an empty message and records it, and holds each WatchConversation stream open, as
// the reader of an open conversation follows it.
function fakeFetch(calls: Call[]): (input: RequestInfo | URL, init?: RequestInit) => Promise<Response> {
  return async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
    const request = new Request(input, init);
    const path = new URL(request.url).pathname;
    if (path.endsWith("/WatchConversation")) {
      return new Response(new ReadableStream<Uint8Array>(), {
        status: 200,
        headers: { "content-type": "application/connect+json" },
      });
    }
    const bytes = new Uint8Array(await request.arrayBuffer());
    calls.push({ path, body: bytes.byteLength === 0 ? {} : JSON.parse(new TextDecoder().decode(bytes)) });
    return new Response("{}", { status: 200, headers: { "content-type": "application/json" } });
  };
}

// show renders App over the rows a list answer carries, into container, and lets Preact draw what it changed.
function show(container: HTMLElement, clients: ReturnType<typeof createClients>, rows: Row[]): Promise<void> {
  return act(() => {
    render(<App rows={rows} now={now} clients={clients} host={null} onAddress={() => {}} />, container);
  });
}

interface Shown {
  container: HTMLElement;
  calls: Call[];
  // rerender draws App over the rows a later list answer carries.
  rerender: (rows: Row[]) => Promise<void>;
  // tick moves the fake clock forward, and lets Preact draw what its timers changed.
  tick: (ms: number) => Promise<void>;
}

// withApp mounts App over the rows in a fresh DOM, at the window's width, with its timers on the fake clock, and runs check.
// App is unmounted and the DOM removed when the test ends.
async function withApp(t: TestContext, width: number, rows: Row[], check: (shown: Shown) => Promise<void>): Promise<void> {
  mockTimers(t, ["setTimeout"]);
  const window = installTestDom();
  window.happyDOM.setViewport({ width, height: 800 });
  const container = document.createElement("div");
  document.body.append(container);
  const calls: Call[] = [];
  const clients = createClients(createTransport({ baseUrl: "https://orrery.test", fetch: fakeFetch(calls) }));
  const teardown = teardownOnce(t.signal, async () => {
    await act(() => {
      render(null, container);
    });
    container.remove();
    await removeTestDom(window);
  });
  try {
    await show(container, clients, rows);
    await check({
      container,
      calls,
      rerender: (next) => show(container, clients, next),
      tick: (ms) =>
        act(() => {
          t.mock.timers.tick(ms);
        }),
    });
  } finally {
    await teardown();
  }
}

// The answers that move lamp: to another project, behind its project's ended line, and to Archived.
const movedLamps: readonly (readonly [string, Row])[] = [
  ["to another project", { ...lamp, project: gadgets }],
  ["behind its ended line", { ...lamp, ended: true }],
  ["to Archived", { ...lamp, archived: true }],
];

for (const [width, band] of [
  [narrowWidth, "under 760px"],
  [layoutWidth, "at 760px"],
  [wideWidth, "over 760px"],
] as const) {
  for (const [where, moved] of movedLamps) {
    test(`InboxMoveQuiet: an answer that moves a row ${where} draws no toast ${band}`, (t) =>
      withApp(t, width, [tide, lamp], async ({ container, rerender }) => {
        await rerender([tide, moved]);
        assertNone(container.querySelector(".toast"), `a move ${where} drew a toast ${band}`);
      }));
  }
}

test("InboxMoveQuiet: an answer that moves several rows draws no toast", (t) =>
  withApp(t, wideWidth, [tide, lamp, rota], async ({ container, rerender }) => {
    await rerender([tide, { ...lamp, project: gadgets }, { ...rota, project: gadgets }]);
    assertNone(container.querySelector(".toast"), "the moves drew a toast");
  }));
