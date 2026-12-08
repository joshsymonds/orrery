import assert from "node:assert/strict";
import { test, type TestContext } from "node:test";

import { act } from "preact/test-utils";

import { createClients, createTransport } from "./client";
import { start } from "./main";
import { mockTimers } from "./testclock";
import { installTestDom, removeTestDom, teardownOnce } from "./testdom";
import { turn, until } from "./testwait";

const panesPath = "/orrery.v1.Panes/List";
const sessionsPath = "/orrery.v1.Sessions/List";
const epicsPath = "/orrery.v1.Epics/List";
const inboxListPath = "/orrery.v1.Inbox/List";
const inboxTakePath = "/orrery.v1.Inbox/Take";
const inboxAckPath = "/orrery.v1.Inbox/Ack";
// The four Notices calls the page no longer makes.
const noticesPaths = ["Watch", "List", "Seen", "ReadAll"].map((method) => `/orrery.v1.Notices/${method}`);
// nowSeconds is the page's instant in unix seconds, which the fake clock is set to.
const nowSeconds = 1_800_000_000;
// pollMs is the page's poll, as main.tsx's default: sixty seconds of the clock is twelve of its ticks.
const pollMs = 5_000;
// retryMs is how long a failed Inbox.List waits before it is read again.
const retryMs = 1_000;
const wideWidth = 1024;

// Setup is what a test starts the page over: the alerts Inbox.List answers with, and whether that list fails.
interface Setup {
  listed?: object[];
  listFails?: boolean;
}

// FakeServer answers the page's calls and counts each one by path as it arrives. Inbox.List answers with the alerts it
// is given, or a server error while listFails is set. Inbox.Take streams the items the test sends, and Inbox.Ack records
// the alert ids of each report of alerts seen. The lists the page reads answer empty, and any other path answers 404.
interface FakeServer {
  fetch: typeof globalThis.fetch;
  calls: Map<string, number>;
  listed: object[];
  listFails: boolean;
  // The controller of the open Inbox.Take stream, or null before the page opens it and after it is aborted.
  take: ReadableStreamDefaultController<Uint8Array> | null;
  // The seq of the last item sent on Inbox.Take.
  seq: number;
  // The alert ids of each Inbox.Ack that reported alerts seen, in the order the page sent them.
  acks: string[][];
}

function fakeServer(setup: Setup): FakeServer {
  const server: FakeServer = {
    fetch: async (input, init) => {
      const request = new Request(input, init);
      const path = new URL(request.url).pathname;
      server.calls.set(path, (server.calls.get(path) ?? 0) + 1);
      if (path === panesPath) {
        return json({ panes: [] });
      }
      if (path === sessionsPath) {
        return json({ sessions: [], seq: "0" });
      }
      if (path === epicsPath) {
        return json({ epics: [] });
      }
      if (path === inboxListPath) {
        if (server.listFails) {
          return new Response(JSON.stringify({ code: "internal", message: "list detail" }), {
            status: 500,
            headers: { "content-type": "application/json" },
          });
        }
        return json({ alerts: server.listed });
      }
      if (path === inboxTakePath) {
        const stream = new ReadableStream<Uint8Array>({
          start: (controller) => {
            server.take = controller;
          },
        });
        // The abort is heard on the signal the transport passed, not on the Request built from it.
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
      if (path === inboxAckPath) {
        // An Ack that acknowledges items through a seq names no alerts, and is not a report of alerts seen.
        const body = (await request.json()) as { alerts?: { alertId?: string }[] };
        if (body.alerts !== undefined) {
          server.acks.push(body.alerts.map((ack) => ack.alertId ?? ""));
        }
        return json({});
      }
      return new Response("{}", { status: 404, headers: { "content-type": "application/json" } });
    },
    calls: new Map(),
    listed: setup.listed ?? [],
    listFails: setup.listFails ?? false,
    take: null,
    seq: 0,
    acks: [],
  };
  return server;
}

function json(body: unknown): Response {
  return new Response(JSON.stringify(body), { status: 200, headers: { "content-type": "application/json" } });
}

function clientsFor(server: FakeServer): ReturnType<typeof createClients> {
  return createClients(createTransport({ baseUrl: "https://orrery.test", fetch: server.fetch }));
}

// alertJson is an alert as the inbox holds it and sends it: under id, keyed by key as the inbox writes a key, titled
// title, and raised at time in unix seconds.
function alertJson(id: string, key: string, title: string, time: number): object {
  return { id, key, state: "done", title, body: `${title} body`, block: "", time: String(time) };
}

// sendAlert writes one alert onto the open Inbox.Take stream as the next item.
function sendAlert(server: FakeServer, alert: object): void {
  sendItem(server, { alert });
}

// sendCleared writes the item that clears the alert id onto the open Inbox.Take stream as the next item.
function sendCleared(server: FakeServer, id: string): void {
  sendItem(server, { cleared: { id, reason: "resolved", seen: "0" } });
}

function sendItem(server: FakeServer, item: object): void {
  if (server.take === null) {
    throw new Error("the inbox stream is not open");
  }
  server.seq++;
  server.take.enqueue(envelope(0, { seq: String(server.seq), ...item }));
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

// withPage starts the page over a fake server in a fresh DOM, runs check with its root and the server, and stops the
// page and removes the DOM however check ends. The test has mocked its timers before it calls withPage.
async function withPage(
  t: TestContext,
  setup: Setup,
  check: (root: HTMLElement, server: FakeServer) => Promise<void>,
): Promise<void> {
  const window = installTestDom();
  window.happyDOM.setViewport({ width: wideWidth, height: 800 });
  const root = document.createElement("div");
  const server = fakeServer(setup);
  const stop = start(root, clientsFor(server), pollMs, retryMs);
  const teardown = teardownOnce(t.signal, async () => {
    stop();
    await removeTestDom(window);
  });
  try {
    await check(root, server);
  } finally {
    await teardown();
  }
}

// waitFor waits, one turn at a time, until check holds, so the renders the page makes on the way are applied and no timer
// runs but the mocked clock's.
function waitFor(t: TestContext, check: () => boolean, what: string): Promise<void> {
  return until(t.signal, check, what, { step: () => act(turn) });
}

// settleTurns lets the page's work settle: each turn applies the renders and answers the page's calls make.
async function settleTurns(): Promise<void> {
  for (let turns = 0; turns < 50; turns++) {
    await act(turn);
  }
}

// press dispatches a click on the element, and lets Preact draw what the click changed.
async function press(element: HTMLElement | null): Promise<void> {
  if (element === null) {
    throw new Error("the element to press is drawn");
  }
  await act(() => {
    element.dispatchEvent(new Event("click", { bubbles: true }));
  });
}

// stackRows are the rows the stack draws, in order.
function stackRows(root: HTMLElement): HTMLElement[] {
  return [...root.querySelectorAll<HTMLElement>(".notices > .notice")];
}

// stackBodies are the bodies of the stack's rows, in order, each row's body being its first line.
function stackBodies(root: HTMLElement): string[] {
  return stackRows(root).map((row) => row.querySelector(".b")?.textContent ?? "");
}

// centreRows are the flat rows the notice centre draws, newest first.
function centreRows(root: HTMLElement): HTMLElement[] {
  return [...root.querySelectorAll<HTMLElement>("section.ncentre .notice.flat")];
}

// centreBodies are the bodies of the notice centre's rows, in order.
function centreBodies(root: HTMLElement): string[] {
  return centreRows(root).map((row) => row.querySelector(".b")?.textContent ?? "");
}

// bellCount reads the unread count the head bell draws, or "" when it draws none.
function bellCount(root: HTMLElement): string {
  return root.querySelector('.inbox-head .end button[aria-label="Notices"] .n.new')?.textContent ?? "";
}

// bell is the head bell, which opens the notice centre.
function bell(root: HTMLElement): HTMLElement | null {
  return root.querySelector<HTMLElement>('.inbox-head .end button[aria-label="Notices"]');
}

// stackMore is the stack's "N more in Notices" link, or null when it draws none.
function stackMore(root: HTMLElement): HTMLElement | null {
  return root.querySelector<HTMLElement>("button.notices-more");
}

// centreOpen reports whether the notice centre is drawn.
function centreOpen(root: HTMLElement): boolean {
  return root.querySelector("section.ncentre") !== null;
}

// centreFailure is the failed-read line the notice centre draws, or "" when it draws none.
function centreFailure(root: HTMLElement): string {
  return root.querySelector('section.ncentre [role="alert"]')?.textContent ?? "";
}

const web = alertJson("web", "pane:box:%2", "web finished", nowSeconds - 120);
const backup = alertJson("backup", "alert:backup", "backup failed", nowSeconds - 300);

test("AlertInboxWeb: the stack, the bell and the centre are drawn from what Inbox.List and Inbox.Take answer", (t) => {
  mockTimers(t, ["setTimeout", "setInterval", "Date"]);
  t.mock.timers.setTime(nowSeconds * 1000);
  return withPage(t, { listed: [web, backup] }, async (root, server) => {
    await waitFor(t, () => server.take !== null, "the inbox stream");
    await waitFor(t, () => bellCount(root) === "2", "the bell's count of the listed alerts");
    sendCleared(server, "backup");
    sendAlert(server, alertJson("limit", "alert:five-hour", "limit reached", nowSeconds - 60));
    sendAlert(server, alertJson("disk", "alert:disk-full", "disk nearly full", nowSeconds - 30));
    sendAlert(server, alertJson("api", "pane:box:%1", "api needs you", nowSeconds - 20));
    await waitFor(
      t,
      () => stackRows(root).length === 3 && stackMore(root) !== null && bellCount(root) === "4",
      "the stack, its more link and the bell's count",
    );
    assert.deepEqual(
      stackBodies(root),
      ["web finished body", "limit reached body", "disk nearly full body"],
      "the stack draws the first three alerts on it, in the order they arrived",
    );
    assert.equal(stackMore(root)?.textContent, "1 more in Notices", "the link counts the alert past the three rows");
    assert.equal(bellCount(root), "4", "the bell counts the unread alerts, the cleared one left out");

    await press(bell(root));
    await waitFor(t, () => centreOpen(root) && centreRows(root).length === 5, "the centre's five rows");
    assert.deepEqual(
      centreBodies(root),
      ["api needs you body", "disk nearly full body", "limit reached body", "web finished body", "backup failed body"],
      "the centre draws every alert, newest first",
    );
    assert.deepEqual(
      centreRows(root).map((row) => row.classList.contains("unread")),
      [true, true, true, true, false],
      "the centre marks each unread alert, and the cleared one reads",
    );
  });
});

test("AlertInboxWeb: the page calls none of Notices.Watch, List, Seen or ReadAll, and reads Inbox.List once and Inbox.Take once", (t) => {
  mockTimers(t, ["setTimeout", "setInterval", "Date"]);
  t.mock.timers.setTime(nowSeconds * 1000);
  return withPage(t, { listed: [web] }, async (root, server) => {
    await waitFor(t, () => stackRows(root).length === 1, "the listed alert in the stack");
    await waitFor(t, () => server.take !== null, "the inbox stream");
    await settleTurns();
    for (const path of noticesPaths) {
      assert.equal(server.calls.get(path) ?? 0, 0, `the page called ${path}`);
    }
    assert.equal(server.calls.get(inboxListPath), 1, "the page listed the inbox once");
    assert.equal(server.calls.get(inboxTakePath), 1, "the page opened one Inbox.Take stream");
  });
});

test("AlertInboxWeb: no Inbox.List call as the clock passes 60 seconds", (t) => {
  mockTimers(t, ["setTimeout", "setInterval", "Date"]);
  t.mock.timers.setTime(nowSeconds * 1000);
  return withPage(t, { listed: [web, backup] }, async (root, server) => {
    await waitFor(t, () => bellCount(root) === "2", "the bell's count of the listed alerts");
    const listsBefore = server.calls.get(inboxListPath);
    const panesBefore = server.calls.get(panesPath) ?? 0;
    await act(() => {
      t.mock.timers.tick(60_000);
    });
    await settleTurns();
    assert.ok((server.calls.get(panesPath) ?? 0) > panesBefore, "the page's poll ran while the clock passed 60 seconds");
    assert.equal(server.calls.get(inboxListPath), listsBefore, "the page listed the inbox again as the clock passed 60 seconds");
  });
});

test("AlertInboxWeb: a failed Inbox.List says so in the centre, and is read again after the retry delay until one answers", (t) => {
  mockTimers(t, ["setTimeout", "setInterval", "Date"]);
  t.mock.timers.setTime(nowSeconds * 1000);
  return withPage(t, { listed: [web], listFails: true }, async (root, server) => {
    await waitFor(t, () => server.calls.get(inboxListPath) === 1, "the first Inbox.List");
    await waitFor(t, () => bell(root) !== null, "the head bell");
    await press(bell(root));
    await waitFor(t, () => centreFailure(root) === "The notices could not be read.", "the centre's failed note");
    assert.equal(centreRows(root).length, 0, "the centre drew rows from a list that failed");
    server.listFails = false;
    await act(() => {
      t.mock.timers.tick(retryMs);
    });
    await waitFor(t, () => centreRows(root).length === 1, "the listed alert once the list answers");
    assert.equal(centreFailure(root), "", "the centre still says the list failed after it answered");
    assert.equal(server.calls.get(inboxListPath), 2, "the failed list was read again once");
    await act(() => {
      t.mock.timers.tick(60_000);
    });
    await settleTurns();
    assert.equal(server.calls.get(inboxListPath), 2, "the list was read again after it answered");
  });
});

test("AlertInboxWeb: Dismiss on a stack row sends Inbox.Ack for its alert, and the bell's count drops by it", (t) => {
  mockTimers(t, ["setTimeout", "setInterval", "Date"]);
  t.mock.timers.setTime(nowSeconds * 1000);
  return withPage(t, { listed: [web] }, async (root, server) => {
    await waitFor(t, () => bellCount(root) === "1", "the bell's count of the listed alert");
    const dismiss = stackRows(root)[0]?.querySelector<HTMLElement>(".acts > button.quiet") ?? null;
    await press(dismiss);
    await waitFor(t, () => server.acks.length === 1, "the Ack the Dismiss sent");
    assert.deepEqual(server.acks, [["web"]], "the Ack names the dismissed alert");
    assert.equal(bellCount(root), "", "the bell still counts the dismissed alert");
    assert.deepEqual(stackBodies(root), [], "the dismissed alert stayed on the stack");
  });
});

test("AlertInboxWeb: Mark all read sends Inbox.Ack for each unread alert and leaves the stack as it is", (t) => {
  mockTimers(t, ["setTimeout", "setInterval", "Date"]);
  t.mock.timers.setTime(nowSeconds * 1000);
  return withPage(t, { listed: [web, backup] }, async (root, server) => {
    await waitFor(t, () => bellCount(root) === "2", "the bell's count of the listed alerts");
    await press(bell(root));
    await waitFor(t, () => centreRows(root).length === 2, "the centre's two rows");
    const markAll = [...root.querySelectorAll<HTMLElement>("section.ncentre button")].find(
      (button) => button.textContent === "Mark all read",
    );
    await press(markAll ?? null);
    await waitFor(t, () => server.acks.length === 1, "the Ack Mark all read sent");
    assert.deepEqual(server.acks, [["web", "backup"]], "Mark all read names each unread alert, newest first");
    assert.equal(bellCount(root), "", "the bell still counts the alerts Mark all read marked");
    assert.deepEqual(stackBodies(root), ["web finished body", "backup failed body"], "Mark all read left the stack as it was");
  });
});
