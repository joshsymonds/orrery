import assert from "node:assert/strict";
import { test, type TestContext } from "node:test";

import { act } from "preact/test-utils";

import { createClients, createTransport } from "./client";
import { start } from "./main";
import type { SeenWindow } from "./seen";
import { mockTimers } from "./testclock";
import { assertNone, installTestDom, removeTestDom, teardownOnce } from "./testdom";
import { turn, until } from "./testwait";

const panesPath = "/orrery.v1.Panes/List";
const sessionsPath = "/orrery.v1.Sessions/List";
const epicsPath = "/orrery.v1.Epics/List";
const inboxListPath = "/orrery.v1.Inbox/List";
const inboxTakePath = "/orrery.v1.Inbox/Take";
const inboxAckPath = "/orrery.v1.Inbox/Ack";
// nowSeconds is the page's instant in unix seconds, which the fake clock is set to.
const nowSeconds = 1_800_000_000;
// pollMs is the page's poll, as main.tsx's default: sixty seconds of the clock is twelve of its ticks.
const pollMs = 5_000;
// retryMs is how long a failed Inbox.List waits before it is read again.
const retryMs = 1_000;
const wideWidth = 1024;
// inputLapseMs is how long after its last input the page stops being present, as seen.ts counts it.
const inputLapseMs = 31_000;

// FakeServer answers the page's calls and counts each one by path as it arrives. Inbox.List answers with the alerts it
// is given. Inbox.Take streams the items the test sends, and Inbox.Ack records the alert ids of each report of alerts
// seen. The lists the page reads answer empty, and any other path answers 404.
interface FakeServer {
  fetch: typeof globalThis.fetch;
  calls: Map<string, number>;
  listed: object[];
  // The controller of the open Inbox.Take stream, or null before the page opens it and after it is aborted.
  take: ReadableStreamDefaultController<Uint8Array> | null;
  // The seq of the last item sent on Inbox.Take.
  seq: number;
  // The alert ids of each Inbox.Ack that reported alerts seen, in the order the page sent them.
  acks: string[][];
}

function fakeServer(listed: object[]): FakeServer {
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
    listed,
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

// listenerSet is the listeners added for each event type, which emit calls in the order they were added.
function listenerSet() {
  const byType = new Map<string, Set<() => void>>();
  return {
    add(type: string, listener: () => void) {
      const set = byType.get(type) ?? new Set<() => void>();
      set.add(listener);
      byType.set(type, set);
    },
    remove(type: string, listener: () => void) {
      byType.get(type)?.delete(listener);
    },
    emit(type: string) {
      for (const listener of [...(byType.get(type) ?? [])]) {
        listener();
      }
    },
  };
}

// FakeWindow is the window the page reads its presence from: a document whose visibility and focus the test sets, and
// the input the test gives, which reaches the listeners the page added to the document.
interface FakeWindow {
  win: SeenWindow;
  // setVisibility makes the document visible or hidden, and tells the page as a visibilitychange does.
  setVisibility(visibility: "visible" | "hidden"): void;
  // setFocus makes the window focused or not, and tells the page as a focus or a blur does.
  setFocus(focused: boolean): void;
  // input gives the page input, as the owner's keys or pointer do.
  input(): void;
}

function fakeWindow(): FakeWindow {
  const page = { visibilityState: "visible", focused: true };
  const onDocument = listenerSet();
  const onWindow = listenerSet();
  const win: SeenWindow = {
    document: {
      get visibilityState() {
        return page.visibilityState;
      },
      hasFocus: () => page.focused,
      addEventListener: (type, listener) => onDocument.add(type, listener),
      removeEventListener: (type, listener) => onDocument.remove(type, listener),
    },
    addEventListener: (type, listener) => onWindow.add(type, listener),
    removeEventListener: (type, listener) => onWindow.remove(type, listener),
  };
  return {
    win,
    setVisibility(visibility) {
      page.visibilityState = visibility;
      onDocument.emit("visibilitychange");
    },
    setFocus(focused) {
      page.focused = focused;
      onWindow.emit(focused ? "focus" : "blur");
    },
    input() {
      onDocument.emit("keydown");
    },
  };
}

// alertJson is an alert as the inbox holds it and sends it: under id, keyed by key as the inbox writes a key, titled
// title, and raised at time in unix seconds. Its block names the block it opens on, or none.
function alertJson(id: string, key: string, title: string, time: number, block = ""): object {
  return { id, key, state: "done", title, body: `${title} body`, block, time: String(time) };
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

// withPage starts the page over a fake server and a fake window in a fresh DOM, runs check with its root, the server and
// the window, and stops the page and removes the DOM however check ends. The test has mocked its timers before it calls
// withPage.
async function withPage(
  t: TestContext,
  listed: object[],
  check: (root: HTMLElement, server: FakeServer, fake: FakeWindow) => Promise<void>,
): Promise<void> {
  const window = installTestDom();
  window.happyDOM.setViewport({ width: wideWidth, height: 800 });
  const root = document.createElement("div");
  const server = fakeServer(listed);
  const fake = fakeWindow();
  const stop = start(root, clientsFor(server), pollMs, retryMs, fake.win);
  const teardown = teardownOnce(t.signal, async () => {
    stop();
    await removeTestDom(window);
  });
  try {
    await check(root, server, fake);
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

// centreRows are the flat rows the notice centre draws, newest first.
function centreRows(root: HTMLElement): HTMLElement[] {
  return [...root.querySelectorAll<HTMLElement>("section.ncentre .notice.flat")];
}

// bellCount reads the unread count the head bell draws, or "" when it draws none.
function bellCount(root: HTMLElement): string {
  return root.querySelector('.inbox-head .end button[aria-label="Notices"] .n.new')?.textContent ?? "";
}

// bell is the head bell, which opens the notice centre.
function bell(root: HTMLElement): HTMLElement | null {
  return root.querySelector<HTMLElement>('.inbox-head .end button[aria-label="Notices"]');
}

const web = alertJson("web", "pane:box:%2", "web finished", nowSeconds - 120);
const backup = alertJson("backup", "alert:backup", "backup failed", nowSeconds - 300);
const plan = alertJson("plan", "epic:launch", "launch needs an answer", nowSeconds - 60, "question");

test("AlertSeenWeb: active use never acknowledges a newly arrived alert or draws a popup", (t) => {
  mockTimers(t, ["setTimeout", "setInterval", "Date"]);
  t.mock.timers.setTime(nowSeconds * 1000);
  return withPage(t, [], async (root, server, fake) => {
    await waitFor(t, () => server.take !== null, "the inbox stream");
    await act(() => { fake.input(); });
    sendAlert(server, web);
    sendAlert(server, plan);
    await waitFor(t, () => bellCount(root) === "2", "both alerts in the bell");
    await act(() => { fake.input(); });
    await settleTurns();
    assertNone(root.querySelector(".notices"));
    assert.deepEqual(server.acks, []);
    await press(bell(root));
    await waitFor(t, () => centreRows(root).length === 2, "the centre lists both alerts");
    assert.ok(centreRows(root).every(row => row.classList.contains("unread")));
    assert.deepEqual(server.acks, []);
  });
});

test("AlertSeenWeb: an alert drawn while the page is hidden is not acked", (t) => {
  mockTimers(t, ["setTimeout", "setInterval", "Date"]);
  t.mock.timers.setTime(nowSeconds * 1000);
  return withPage(t, [], async (root, server, fake) => {
    await waitFor(t, () => server.take !== null, "the inbox stream");
    await act(() => {
      fake.input();
    });
    await act(() => {
      fake.setVisibility("hidden");
    });
    sendAlert(server, web);
    await waitFor(t, () => bellCount(root) === "1", "the unread alert in the bell");
    await settleTurns();
    assert.deepEqual(server.acks, [], "an alert drawn while the page was hidden was acked");
  });
});

test("AlertSeenWeb: an alert drawn while the window is not focused is not acked", (t) => {
  mockTimers(t, ["setTimeout", "setInterval", "Date"]);
  t.mock.timers.setTime(nowSeconds * 1000);
  return withPage(t, [], async (root, server, fake) => {
    await waitFor(t, () => server.take !== null, "the inbox stream");
    await act(() => {
      fake.setFocus(false);
    });
    await act(() => {
      fake.input();
    });
    sendAlert(server, web);
    await waitFor(t, () => bellCount(root) === "1", "the unread alert in the bell");
    await settleTurns();
    assert.deepEqual(server.acks, [], "an alert drawn while the window was not focused was acked");
  });
});

test("AlertSeenWeb: an alert drawn with no input in the last 30 seconds is not acked", (t) => {
  mockTimers(t, ["setTimeout", "setInterval", "Date"]);
  t.mock.timers.setTime(nowSeconds * 1000);
  return withPage(t, [], async (root, server, fake) => {
    await waitFor(t, () => server.take !== null, "the inbox stream");
    await act(() => {
      fake.input();
    });
    await act(() => {
      t.mock.timers.tick(inputLapseMs);
    });
    sendAlert(server, web);
    await waitFor(t, () => bellCount(root) === "1", "the unread alert in the bell");
    await settleTurns();
    assert.deepEqual(server.acks, [], "an alert drawn with no input in 30 seconds was acked");
  });
});

test("AlertSeenWeb: returning to the page leaves alerts unread", (t) => {
  mockTimers(t, ["setTimeout", "setInterval", "Date"]);
  t.mock.timers.setTime(nowSeconds * 1000);
  return withPage(t, [], async (root, server, fake) => {
    await waitFor(t, () => server.take !== null, "the inbox stream");
    await act(() => {
      fake.setVisibility("hidden");
    });
    sendAlert(server, web);
    await waitFor(t, () => bellCount(root) === "1", "the unread alert in the bell");
    await settleTurns();
    assert.deepEqual(server.acks, [], "an alert drawn while hidden was acked before presence began");
    await act(() => {
      fake.setVisibility("visible");
    });
    await settleTurns();
    assert.deepEqual(server.acks, [], "the page became visible with no input, and acked the drawn alert");
    await act(() => {
      fake.input();
      fake.input();
    });
    await settleTurns();
    assert.equal(bellCount(root), "1");
    assertNone(root.querySelector(".notices"));
    assert.deepEqual(server.acks, []);
  });
});

test("AlertSeenWeb: a click on a centre row acks only its alert seen, and opening the centre acks none", (t) => {
  mockTimers(t, ["setTimeout", "setInterval", "Date"]);
  t.mock.timers.setTime(nowSeconds * 1000);
  return withPage(t, [web, backup], async (root, server) => {
    await waitFor(t, () => bellCount(root) === "2", "the bell's count of the listed alerts");
    await press(bell(root));
    await waitFor(t, () => centreRows(root).length === 2, "the centre's two rows");
    assert.deepEqual(server.acks, [], "opening the centre acked an alert");
    await press(centreRows(root)[1] ?? null);
    await waitFor(t, () => server.acks.length === 1, "the Ack the centre row's click sent");
    assert.deepEqual(server.acks, [["backup"]], "a centre row's click acked other than its alert");
    assert.equal(bellCount(root), "1", "the bell still counts the alert the click acked");
  });
});

test("AlertSeenWeb: Mark all read sends a seen Ack for each unread alert", (t) => {
  mockTimers(t, ["setTimeout", "setInterval", "Date"]);
  t.mock.timers.setTime(nowSeconds * 1000);
  return withPage(t, [web, backup], async (root, server) => {
    await waitFor(t, () => bellCount(root) === "2", "the bell's count of the listed alerts");
    await press(bell(root));
    await waitFor(t, () => centreRows(root).length === 2, "the centre's two rows");
    const markAll = [...root.querySelectorAll<HTMLElement>("section.ncentre button")].find(
      (button) => button.textContent === "Mark all read",
    );
    await press(markAll ?? null);
    await waitFor(t, () => server.acks.length === 1, "the Ack Mark all read sent");
    assert.deepEqual(server.acks, [["web", "backup"]], "Mark all read did not ack each unread alert");
    assert.equal(bellCount(root), "", "the bell still counts the alerts Mark all read marked");
  });
});

test("AlertSeenWeb: a cleared item from Take takes the centre row's unread mark and the bell's count, without a reload", (t) => {
  mockTimers(t, ["setTimeout", "setInterval", "Date"]);
  t.mock.timers.setTime(nowSeconds * 1000);
  return withPage(t, [web, backup], async (root, server) => {
    await waitFor(t, () => bellCount(root) === "2", "the bell's count of the listed alerts");
    await press(bell(root));
    await waitFor(t, () => centreRows(root).length === 2, "the centre's two rows");
    sendCleared(server, "backup");
    await waitFor(
      t,
      () => bellCount(root) === "1",
      "the cleared alert out of the bell's count",
    );
    assertNone(root.querySelector(".notices"));
    assert.deepEqual(
      centreRows(root).map((row) => row.classList.contains("unread")),
      [true, false],
      "the centre still marks the cleared alert unread",
    );
    assert.equal(server.calls.get(inboxListPath), 1, "the page listed the inbox again to take the cleared alert");
  });
});
