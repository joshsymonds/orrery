import assert from "node:assert/strict";
import { test } from "node:test";

import { render } from "preact";
import { act } from "preact/test-utils";

import { App } from "./app";
import { createClients, createTransport } from "./client";
import type { Address } from "./router";
import type { Row } from "./rows";
import { installTestDom, removeTestDom, teardownOnce } from "./testdom";

const now = 1000;

type Clients = ReturnType<typeof createClients>;

// What one test renders App over: the rows the poll holds, and the address the prop holds.
interface Setup {
  rows?: Row[];
  address?: Address;
}

// fakeFetch answers each unary call with an empty message and holds each stream open, so no call ends or retries during
// a test.
async function fakeFetch(input: RequestInfo | URL, init?: RequestInit): Promise<Response> {
  const path = new URL(new Request(input, init).url).pathname;
  if (path.endsWith("/WatchConversation")) {
    return new Response(new ReadableStream<Uint8Array>(), {
      status: 200,
      headers: { "content-type": "application/connect+json" },
    });
  }
  return new Response("{}", { status: 200, headers: { "content-type": "application/json" } });
}

function row(init: Partial<Row> & Pick<Row, "key">): Row {
  return {
    putOff: false,
    tool: "",
    id: init.key,
    kind: "pane",
    label: init.key,
    project: "/work/app",
    host: "box",
    state: "done",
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

// waitingRow is a session row that needs its answer, which the inbox draws first. The cursor rests on the
// first entry it draws, so a test's address is never the entry App shows with no address at all.
function waitingRow(): Row {
  return row({
    key: "session:s0",
    id: "s0",
    kind: "session",
    host: "",
    label: "waiting work",
    project: "/work/api",
    state: "waiting",
  });
}

// The waiting row, then a session row whose id is s1, and a pane row whose pane id is %3 on host box.
function rows(): Row[] {
  return [
    waitingRow(),
    row({ key: "session:s1", id: "s1", kind: "session", host: "", label: "auth work", project: "/work/api" }),
    row({ key: "pane:box:%3", id: "%3", kind: "pane", host: "box", label: "pane work", project: "/work/web" }),
  ];
}

// show renders App over the setup's rows, holding address as its prop.
function show(container: HTMLElement, clients: Clients, setup: Setup, address?: Address): Promise<void> {
  return act(() => {
    render(
      <App
        rows={setup.rows ?? []}
        now={now}
        clients={clients}
        address={address}
      />,
      container,
    );
  });
}

// withApp mounts App over a fake transport in a fresh DOM and runs check, which gets rerender to render App again with
// another address, and with the rows of next when given. App is unmounted and the DOM removed when the test
// ends, or as soon as signal aborts first.
async function withApp(
  signal: AbortSignal,
  setup: Setup,
  check: (container: HTMLElement, rerender: (address: Address, next?: Setup) => Promise<void>) => void | Promise<void>,
): Promise<void> {
  const window = installTestDom();
  const container = document.createElement("div");
  document.body.append(container);
  const clients = createClients(createTransport({ baseUrl: "https://orrery.test", fetch: fakeFetch }));
  const teardown = teardownOnce(signal, async () => {
    await act(() => {
      render(null, container);
    });
    container.remove();
    await removeTestDom(window);
  });
  try {
    await show(container, clients, setup, setup.address);
    await check(container, (address, next = setup) => show(container, clients, next, address));
  } finally {
    await teardown();
  }
}

// shownView is the view the list draws, which its rows name in data-list.
function shownView(container: HTMLElement): string | null {
  return container.querySelector(".inbox-rows")?.getAttribute("data-list") ?? null;
}

// cursorKey is the key of the entry the cursor rests on, or null when no entry is drawn as the cursor's.
function cursorKey(container: HTMLElement): string | null {
  return container.querySelector(".row.cur")?.getAttribute("data-key") ?? null;
}

// readerShown is whether the cursor's reader section is drawn.
function readerShown(container: HTMLElement): boolean {
  return container.querySelector('section[aria-label="reader"]:not([hidden])') !== null;
}

// The inbox is App's default view, so its test reaches it from the archived view. The archived view mounts on its own
// address.
test("InboxTree: an archived address with no entry shows the archived view", (t) =>
  withApp(t.signal, { rows: rows(), address: { view: "archived", entry: null } }, (container) => {
    assert.equal(shownView(container), "archived");
  }));

test("InboxTree: an inbox address with no entry shows the inbox from the archived view", (t) =>
  withApp(t.signal, { rows: rows(), address: { view: "archived", entry: null } }, async (container, rerender) => {
    assert.equal(shownView(container), "archived");
    await rerender({ view: "inbox", entry: null });
    assert.equal(shownView(container), "inbox");
  }));

test("HashRoute: a session address puts the cursor on that session's row and shows its reader", (t) =>
  withApp(
    t.signal,
    { rows: rows(), address: { view: "inbox", entry: { kind: "session", id: "s1" } } },
    (container) => {
      assert.equal(cursorKey(container), "session:s1");
      assert.equal(readerShown(container), true);
    },
  ));

test("HashRoute: a pane address with pane id %3 puts the cursor on that pane's row and shows its reader", (t) =>
  withApp(
    t.signal,
    { rows: rows(), address: { view: "inbox", entry: { kind: "pane", host: "box", pane: "%3" } } },
    (container) => {
      assert.equal(cursorKey(container), "pane:box:%3");
      assert.equal(readerShown(container), true);
    },
  ));

test("HashRoute: an address whose session the list does not hold yet opens once the rows arrive", (t) =>
  withApp(
    t.signal,
    { rows: [], address: { view: "inbox", entry: { kind: "session", id: "s1" } } },
    async (container, rerender) => {
      assert.equal(readerShown(container), false, "no row yet to open");
      await rerender({ view: "inbox", entry: { kind: "session", id: "s1" } }, { rows: rows() });
      assert.equal(cursorKey(container), "session:s1");
      assert.equal(readerShown(container), true);
    },
  ));

test("HashRoute: a rerender with a different address moves App to it", (t) =>
  withApp(t.signal, { rows: rows(), address: { view: "archived", entry: null } }, async (container, rerender) => {
    assert.equal(shownView(container), "archived");
    await rerender({ view: "inbox", entry: { kind: "session", id: "s1" } });
    assert.equal(shownView(container), "inbox");
    assert.equal(cursorKey(container), "session:s1");
  }));
