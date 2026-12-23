import assert from "node:assert/strict";
import { test, type TestContext } from "node:test";

import { act } from "preact/test-utils";

import { createClients, createTransport } from "./client";
import { start } from "./main";
import { mockTimers } from "./testclock";
import { until } from "./testwait";
import { installTestDom, removeTestDom, teardownOnce } from "./testdom";

const panesListPath = "/orrery.v1.Panes/List";
const sessionsListPath = "/orrery.v1.Sessions/List";
const panesWatchPath = "/orrery.v1.Panes/WatchConversation";
const inboxListPath = "/orrery.v1.Inbox/List";
const inboxTakePath = "/orrery.v1.Inbox/Take";
const inboxAckPath = "/orrery.v1.Inbox/Ack";
const apiRow = "pane:box:%1";
const webRow = "pane:box:%2";
const alertKey = "five-hour-alert";
// clockSeconds is the page's instant in unix seconds, which the age test sets on the mocked clock.
const clockSeconds = 1_800_000_000;
// A poll interval far longer than any test waits, so the rows load once, when the page starts.
const longPollMs = 60_000;
// The pause before a refused Ack is sent again, short so the tests' waits stay well inside their deadline.
const retryMs = 5;

// Synthetic panes, both waiting and both read. The api pane changed last, so the list shows it first.
const panesBody = {
  panes: [
    {
      id: "%1",
      host: "box",
      session: "work",
      label: "api",
      cwd: "/work/api",
      state: "waiting",
      summary: "",
      question: "",
      claudeSession: "claude-1",
      changed: "40",
      seen: "40",
    },
    {
      id: "%2",
      host: "box",
      session: "work",
      label: "web",
      cwd: "/work/web",
      state: "waiting",
      summary: "",
      question: "",
      claudeSession: "claude-1",
      changed: "30",
      seen: "30",
    },
  ],
};

// FakeServer answers the page's lists from the fixtures above and holds the Inbox.Take stream open for a test to send
// items into. It records the alert ids of each Inbox.Ack that reports alerts seen, one list per Ack, counts the
// Inbox.List calls and the pane streams the page opened.
interface FakeServer {
  fetch: typeof globalThis.fetch;
  // The controller of the open Inbox.Take stream, or null before the page opens it and after it is aborted.
  take: ReadableStreamDefaultController<Uint8Array> | null;
  // The alert ids of each Ack that reported alerts seen, in the order the page sent them.
  acks: string[][];
  lists: number;
  paneStreams: number;
  // While set, Inbox.Ack answers with a server error.
  seenFails: boolean;
}

function fakeServer(): FakeServer {
  const server: FakeServer = {
    fetch: async (input, init) => {
      const request = new Request(input, init);
      const path = new URL(request.url).pathname;
      if (path === panesListPath) {
        return json(panesBody);
      }
      if (path === sessionsListPath || path === "/orrery.v1.Sessions/ListHeadless") {
        return json({ sessions: [], seq: "0" });
      }
      if (path === inboxTakePath) {
        const stream = new ReadableStream<Uint8Array>({
          start: (controller) => {
            server.take = controller;
          },
        });
        // The abort is heard on the signal the transport passed: a Request's own signal stops following it once the
        // garbage collector takes the Request.
        const signal = init?.signal ?? request.signal;
        signal.addEventListener(
          "abort",
          () => {
            server.take?.error(signal.reason);
            server.take = null;
          },
          { once: true },
        );
        return new Response(stream, { status: 200, headers: { "content-type": "application/connect+json" } });
      }
      if (path === inboxListPath) {
        server.lists++;
        return json({ alerts: [] });
      }
      if (path === inboxAckPath) {
        // An Ack that acknowledges items through a seq names no alerts, and is not a seen report.
        const body = (await request.json()) as { alerts?: { alertId?: string }[] };
        if (body.alerts !== undefined) {
          server.acks.push(body.alerts.map((ack) => ack.alertId ?? ""));
        }
        if (server.seenFails) {
          return new Response(JSON.stringify({ code: "internal", message: "ack detail" }), {
            status: 500,
            headers: { "content-type": "application/json" },
          });
        }
        return json({});
      }
      if (path === panesWatchPath) {
        server.paneStreams++;
      }
      return new Response("{}", { status: 404, headers: { "content-type": "application/json" } });
    },
    take: null,
    acks: [],
    lists: 0,
    paneStreams: 0,
    seenFails: false,
  };
  return server;
}

function json(body: unknown): Response {
  return new Response(JSON.stringify(body), { status: 200, headers: { "content-type": "application/json" } });
}

function clientsFor(server: FakeServer): ReturnType<typeof createClients> {
  return createClients(createTransport({ baseUrl: "https://orrery.test", fetch: server.fetch }));
}

// itemSeq numbers the items the tests send on the inbox stream, in the order they are sent.
let itemSeq = 0;

// alertMessage is the Inbox.Take item that raises the alert id under key, as the inbox writes a key, titled title, in
// state.
function alertMessage(id: string, key: string, title: string, state = "done"): object {
  itemSeq++;
  return { seq: String(itemSeq), alert: { id, key, state, title, body: `${title} body`, time: String(clockSeconds) } };
}

// clearedMessage is the Inbox.Take item that clears the alert id, so the page takes it off the stack.
function clearedMessage(id: string): object {
  itemSeq++;
  return { seq: String(itemSeq), cleared: { id, reason: "resolved", seen: "0" } };
}

// sendItem writes one item onto the open Inbox.Take stream.
function sendItem(server: FakeServer, message: object): void {
  if (server.take === null) {
    throw new Error("the inbox stream is not open");
  }
  server.take.enqueue(envelope(0, message));
}

// envelope frames one Connect message: a flag byte, a 4-byte big-endian length, and the JSON payload.
function envelope(flag: number, message: object): Uint8Array {
  const payload = new TextEncoder().encode(JSON.stringify(message));
  const bytes = new Uint8Array(5 + payload.byteLength);
  bytes[0] = flag;
  new DataView(bytes.buffer).setUint32(1, payload.byteLength);
  bytes.set(payload, 5);
  return bytes;
}

function openCentre(root: HTMLElement) {
  const bell = root.querySelector<HTMLElement>('.inbox-head button[aria-label="Notices"]');
  assert.ok(bell);
  bell.click();
}

function rowOf(root: HTMLElement, title: string): HTMLElement | undefined {
  return [...root.querySelectorAll<HTMLElement>(".ncentre button.notice")].find(
    row => row.querySelector(".b")?.textContent === title + " body");
}

function clickRowControl(root: HTMLElement, title: string): boolean {
  const row = rowOf(root, title);
  row?.click();
  return !!row;
}

// clickRow clicks the list row under key, which moves the cursor to it. It reports whether such a row was drawn.
function clickRow(root: HTMLElement, key: string): boolean {
  const row = root.querySelector(`[data-key="${key}"]`);
  if (row === null) {
    return false;
  }
  row.dispatchEvent(new Event("click", { bubbles: true }));
  return true;
}

// settle is the wait between checks in a test whose timers are mocked. It awaits act, which applies the renders the page
// has queued, and waits on no timer, so the mocked clock stays where the test put it.
function settle(): Promise<void> {
  return act(() => {});
}

// settleTurns awaits settle a fixed number of times, so a request the page has sent reaches the fake server before the
// test looks at what the server recorded.
async function settleTurns(): Promise<void> {
  for (let turn = 0; turn < 50; turn++) {
    await settle();
  }
}

// advance moves the mocked clock forward by ms and flushes the renders its timers cause.
async function advance(t: TestContext, ms: number): Promise<void> {
  await act(() => {
    t.mock.timers.tick(ms);
  });
}

// isCursored reports whether the list row under key is the cursor's row.
function isCursored(root: HTMLElement, key: string): boolean {
  return root.querySelector(`[data-key="${key}"]`)?.getAttribute("aria-current") === "true";
}

// errorTexts reads the page's error lines.
function errorTexts(root: HTMLElement): string[] {
  return [...root.querySelectorAll(".error")].map((element) => element.textContent ?? "");
}

// lineDrawn reports whether the list draws the row under key.
function lineDrawn(root: HTMLElement, key: string): boolean {
  return root.querySelector(`[data-key="${key}"]`) !== null;
}

// withPage starts a page over a fake server in a fresh DOM, waits until its list, its cursor's pane stream and its
// inbox stream are up, runs check, and stops the page. The pane stream opens from an effect declared after the
// cursor's own effect, so once it is open the cursor has settled and a click lands on the cursor the page holds.
// step is the wait between the checks; a test whose timers are mocked passes settle, since the default wait is a timer.
async function withPage(
  signal: AbortSignal,
  check: (root: HTMLElement, server: FakeServer) => Promise<void>,
  step?: () => Promise<void>,
): Promise<void> {
  const window = installTestDom();
  const root = document.createElement("div");
  const server = fakeServer();
  const stop = start(root, clientsFor(server), longPollMs, retryMs);
  // The page is stopped and the DOM removed when the test ends, or as soon as signal aborts if it times out first, so
  // the page never runs on into the next test (see teardownOnce).
  const teardown = teardownOnce(signal, async () => {
    stop();
    await removeTestDom(window);
  });
  try {
    if (step === undefined) {
      await until(signal, () => isCursored(root, apiRow), "the api row under the cursor");
      await until(signal, () => server.paneStreams === 1, "the api pane's stream");
    } else {
      // The cursor and the pane stream are opened from effects, which a mocked timer holds back, so a test with mocked
      // timers waits for the list to draw and for the inbox stream alone.
      await until(signal, () => lineDrawn(root, apiRow), "the api row in the list", { step });
    }
    await until(signal, () => server.take !== null, "the inbox stream", { step });
    await check(root, server);
  } finally {
    await teardown();
  }
}

test("NoticeCentre: Open on a pane notice reports its alert seen and moves the cursor to that pane's row", (t) =>
  withPage(t.signal, async (root, server) => {
    openCentre(root);
    sendItem(server, alertMessage("web", webRow, "web needs you"));
    await until(t.signal, () => rowOf(root, "web needs you") !== undefined, "the notice in the centre");
    assert.equal(clickRowControl(root, "web needs you"), true, "no Open control for the notice");
    await until(t.signal, () => server.acks.length === 1, "the Ack the click sent");
    assert.deepEqual(server.acks, [["web"]]);
    await until(t.signal, () => isCursored(root, webRow), "the cursor on the web row");
    assert.equal(isCursored(root, apiRow), false, "the cursor is still on the api row");
  }));

test("NoticeCentre: Open the conversation on a waiting pane notice reports its alert seen and moves the cursor to that pane's row", (t) =>
  withPage(t.signal, async (root, server) => {
    openCentre(root);
    sendItem(server, alertMessage("web", webRow, "web needs you", "waiting"));
    await until(t.signal, () => rowOf(root, "web needs you") !== undefined, "the notice in the centre");
    assert.equal(clickRowControl(root, "web needs you"), true, "no Open the conversation control for the notice");
    await until(t.signal, () => server.acks.length === 1, "the Ack the click sent");
    assert.deepEqual(server.acks, [["web"]]);
    await until(t.signal, () => isCursored(root, webRow), "the cursor on the web row");
    assert.equal(isCursored(root, apiRow), false, "the cursor is still on the api row");
  }));

test("NoticeCentre: an alert notice has no open control, and opening it reports it seen and moves nothing", (t) =>
  withPage(t.signal, async (root, server) => {
    assert.equal(clickRow(root, webRow), true, "no row for the web pane");
    await until(t.signal, () => isCursored(root, webRow), "the cursor on the web row");
    openCentre(root);
    sendItem(server, alertMessage("limit", `alert:${alertKey}`, "limit reached"));
    await until(t.signal, () => rowOf(root, "limit reached") !== undefined, "the alert in the centre");
    assert.equal(clickRowControl(root, "limit reached"), true);
    await until(t.signal, () => server.acks.length === 1, "the Ack the click sent");
    assert.deepEqual(server.acks, [["limit"]]);
    assert.equal(isCursored(root, webRow), true, "the cursor left the web row");
    assert.equal(isCursored(root, apiRow), false, "the cursor moved to the api row");
  }));

test("NoticeCentre: a refused Ack is sent again, and the click still moves the cursor without a page error", (t) => {
  mockTimers(t, ["setTimeout"]);
  return withPage(
    t.signal,
    async (root, server) => {
      server.seenFails = true;
      openCentre(root);
      sendItem(server, alertMessage("web", webRow, "web needs you"));
      await until(t.signal, () => rowOf(root, "web needs you") !== undefined, "the notice in the centre", { step: settle });
      assert.equal(clickRowControl(root, "web needs you"), true, "no Open control for the notice");
      await until(t.signal, () => server.acks.length === 1, "the Ack the click sent", { step: settle });
      await until(t.signal, () => isCursored(root, webRow), "the cursor on the web row", { step: settle });
      // The refused Ack is kept and sent again once the reader's retry delay has passed on the mocked clock.
      await advance(t, 1000);
      await until(t.signal, () => server.acks.length >= 2, "the refused Ack sent again", { step: settle });
      assert.ok(server.acks.every((ids) => ids.join() === "web"), "a refused Ack names another alert");
      assert.deepEqual(errorTexts(root), []);
    },
    settle,
  );
});

test("NoticeBell: an alert taken from the inbox stream draws without listing the inbox again", (t) =>
  withPage(t.signal, async (root, server) => {
    await until(t.signal, () => server.lists >= 1, "the load-time List");
    openCentre(root);
    sendItem(server, alertMessage("web", webRow, "web needs you"));
    await until(t.signal, () => rowOf(root, "web needs you") !== undefined, "the notice in the centre");
    assert.equal(server.lists, 1, "the inbox was listed again for an alert taken from the stream");
  }));

test("NoticeBell: an alert cleared on the inbox stream loses its unread mark without listing the inbox again", (t) =>
  withPage(t.signal, async (root, server) => {
    openCentre(root);
    sendItem(server, alertMessage("web", webRow, "web needs you"));
    await until(t.signal, () => rowOf(root, "web needs you") !== undefined, "the alert in the centre");
    sendItem(server, clearedMessage("web"));
    await until(t.signal, () => rowOf(root, "web needs you")?.classList.contains("unread") === false, "the cleared alert");
    assert.equal(server.lists, 1);
  }));

test("NoticeCentre: a notice for a pane the list does not hold reports its alert seen and moves the cursor nowhere", (t) =>
  withPage(t.signal, async (root, server) => {
    assert.ok(isCursored(root, apiRow));
    openCentre(root);
    sendItem(server, alertMessage("gone", "pane:box:%9", "gone needs you"));
    await until(t.signal, () => rowOf(root, "gone needs you") !== undefined, "the notice in the centre");
    assert.equal(clickRowControl(root, "gone needs you"), true, "no control for the notice");
    await until(t.signal, () => server.acks.length === 1, "the Ack the click sent");
    assert.deepEqual(server.acks, [["gone"]]);
    openCentre(root);
    sendItem(server, alertMessage("limit", `alert:${alertKey}`, "limit reached"));
    await until(t.signal, () => rowOf(root, "limit reached") !== undefined, "a later notice, drawn after the click");
    assert.ok(isCursored(root, apiRow));
  }));
