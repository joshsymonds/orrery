import * as nav from "./testnavigation";
import assert from "node:assert/strict";
import { type TestContext, test } from "node:test";

import { create } from "@bufbuild/protobuf";
import { render } from "preact";
import { act } from "preact/test-utils";

import { emptyBook, listAlerts } from "./alertbook";
import { App } from "./app";
import { createClients, createTransport } from "./client";
import { type Alert, AlertSchema } from "./gen/orrery/v1/inbox_pb";
import { type Address, formatAddress } from "./router";
import type { Row } from "./rows";
import { mockTimers } from "./testclock";
import { installTestDom, removeTestDom, teardownOnce } from "./testdom";
import { turn, until } from "./testwait";

const now = 1000;

// wideWidth is the window the tests run at, past the 760px the wide layout starts at, where a row's page draws beside the
// inbox from the start. narrowWidth is a window under 760px: there an opened row's page draws alone, and the list's keys
// still move the cursor, as the tests that open a row and press a key check.
const wideWidth = 1024;
const narrowWidth = 700;

type Clients = ReturnType<typeof createClients>;

// Report is one address App reported: its hash, and whether it pushed or replaced the entry it shows.
type Report = [string, "push" | "replace"];

// Setup is what one test renders App over: the rows the poll holds, the alerts the page holds, and the
// address the prop holds.
interface Setup {
  rows?: Row[];
  alerts?: Alert[];
  address?: Address;
  // width is the window's width: the wide window unless the test runs narrow.
  width?: number;
}

// Shown is what a test's check reads: the DOM App draws into, the reports App has made, and a render of App over
// another setup, on the same clients and DOM.
interface Shown {
  container: HTMLElement;
  reports: Report[];
  rerender: (next: Setup) => Promise<void>;
}

// fakeFetch answers each unary call with an empty message, and holds each WatchConversation stream open.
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

// session is a session row of the api project, whose id is the session's id.
function session(id: string, init: Partial<Row> = {}): Row {
  return row({ key: `session:${id}`, id, kind: "session", host: "", project: "/work/api", ...init });
}

// historyRows are the rows the tests share, in the inbox order: s0 to s3 in the api project, by key since none has a start,
// then the pane in the web project. From any of these rows a cursor key reaches another row.
function historyRows(): Row[] {
  return [
    session("s0", { label: "waiting work", state: "waiting" }),
    session("s1", { label: "auth work", unseen: true, changed: 300 }),
    session("s3", { label: "docs work", unseen: true, changed: 250 }),
    session("s2", { label: "build work", state: "working", changed: 200 }),
    row({ key: "pane:box:%3", id: "%3", kind: "pane", host: "box", label: "pane work", project: "/work/web" }),
  ];
}

const inboxAddress = "#/inbox";

// show renders App over the setup, with onAddress recording each address it reports.
function show(container: HTMLElement, clients: Clients, setup: Setup, reports: Report[]): Promise<void> {
  return act(() => {
    render(
      <App
        rows={setup.rows ?? []}
        now={now}
        clients={clients}
        alerts={listAlerts(emptyBook, setup.alerts ?? [])}
        address={setup.address}
        onAddress={(address, mode) => {
          reports.push([formatAddress(address), mode]);
        }}
      />,
      container,
    );
  });
}

// withApp mounts App in a fresh DOM over a fake transport, and runs check. The timers App arms run on the mocked clock,
// so a test advances none of them. App is unmounted and the DOM removed when the test ends.
async function withApp(t: TestContext, setup: Setup, check: (shown: Shown) => void | Promise<void>): Promise<void> {
  mockTimers(t, ["setTimeout"]);
  const window = installTestDom();
  window.happyDOM.setViewport({ width: setup.width ?? wideWidth, height: 800 });
  const container = document.createElement("div");
  document.body.append(container);
  const transport = createTransport({ baseUrl: "https://orrery.test", fetch: fakeFetch });
  const clients = createClients(transport);
  const reports: Report[] = [];
  const teardown = teardownOnce(t.signal, async () => {
    await act(() => {
      render(null, container);
    });
    container.remove();
    await removeTestDom(window);
  });
  try {
    await show(container, clients, setup, reports);
    await check({ container, reports, rerender: (next) => show(container, clients, next, reports) });
  } finally {
    await teardown();
  }
}

// press sends one keydown to the document, as a key press does, and lets Preact draw what it changed.
async function press(key: string): Promise<void> {
  await act(() => {
    document.dispatchEvent(new KeyboardEvent("keydown", { key, cancelable: true }));
  });
}

// unfocus takes the focus off the focused element, so the list's keys reach the list again. A click or Enter on a row
// focuses its reply box, and the keys would type into it.
async function unfocus(): Promise<void> {
  await act(() => {
    if (document.activeElement instanceof HTMLElement) {
      document.activeElement.blur();
    }
  });
}

// click clicks the first element the selector names whose text is text, when one is given, and lets Preact draw what
// the click changed. Then it unfocuses, as a click that focuses a reply box leaves the keys to the list.
async function click(container: HTMLElement, selector: string, text?: string): Promise<void> {
  const target = [...container.querySelectorAll<HTMLElement>(selector)].find(
    (element) => text === undefined || element.textContent?.trim() === text,
  );
  assert.ok(target !== undefined, `no ${selector} reads ${text ?? "anything"}`);
  await act(() => {
    target.dispatchEvent(new Event("click", { bubbles: true, cancelable: true }));
  });
  await unfocus();
}

// typeFilter types text into the list's filter, as its input event does.
async function typeFilter(container: HTMLElement, text: string): Promise<void> {
  // The field opens with / and takes the focus; typing leaves it unfocused, as typing into a drawn field does.
  const opened = container.querySelector(".inbox-search input") === null;
  if (opened) {
    await nav.control('button[aria-label="Search conversations"]');
  }
  await act(() => {
    const input = container.querySelector<HTMLInputElement>(".inbox-search input");
    assert.ok(input, "the filter input is drawn");
    input.value = text;
    input.dispatchEvent(new Event("input", { bubbles: true }));
    if (opened) {
      input.blur();
    }
  });
}

// cursorKey is the key of the entry the cursor rests on.
function cursorKey(container: HTMLElement): string | null {
  return container.querySelector(".row.cur")?.getAttribute("data-key") ?? null;
}

// Former shortcuts must leave history untouched.
const cursorPresses: string[][] = [["j"], ["k"], ["g", "g"], ["G"], ["w"], ["n"], ["e"]];

// cursorModes presses each cursor key once, and returns the mode of each address they report, in order.
async function cursorModes(reports: Report[]): Promise<string[]> {
  const from = reports.length;
  for (const keys of cursorPresses) {
    for (const key of keys) {
      await press(key);
    }
  }
  return reports.slice(from).map(([, mode]) => mode);
}

test("HashRoute: a row click pushes its address, and cursor keys leave it alone", (t) =>
  withApp(t, { rows: historyRows(), width: narrowWidth }, async ({ container, reports }) => {
    await click(container, '[data-key="session:s1"]');
    assert.deepEqual(reports, [["#/inbox/session/s1", "push"]]);
    assert.deepEqual(await cursorModes(reports), []);
  }));

test("HashRoute: a click on a row under 760px pushes the address it opens, and the next click pushes", (t) =>
  withApp(t, { rows: historyRows(), width: narrowWidth }, async ({ container, reports }) => {
    await click(container, '[data-key="session:s0"]');
    assert.deepEqual(reports, [["#/inbox/session/s0", "push"]], "the click opens the row, so its address pushes");
    await nav.rowAt(1);
    assert.deepEqual(reports.slice(1), [["#/inbox/session/s1", "push"]]);
  }));

test("HashRoute: a notice pushes the address of its row, and cursor keys are inert", (t) =>
  withApp(
    t,
    {
      rows: historyRows(),
      alerts: [
        create(AlertSchema, {
          id: "auth",
          key: "session:s1",
          state: "open",
          title: "auth work needs you",
          body: "",
        }),
      ],
    },
    async ({ container, reports }) => {
      await click(container, '.inbox-head button[aria-label="Notices"]');
      await click(container, ".ncentre .notice.flat");
      assert.deepEqual(reports, [["#/inbox/session/s1", "push"]]);
      assert.deepEqual(await cursorModes(reports), []);
    },
  ));

test("HashRoute: the foot's Archived and Back to the inbox push their views, and cursor keys are inert", (t) =>
  withApp(t, { rows: historyRows(), width: narrowWidth }, async ({ container, reports }) => {
    await click(container, '[data-key="session:s1"]');
    await click(container, ".inbox-foot button", "Archived");
    assert.deepEqual(reports.slice(1), [["#/archived", "push"]]);
    await click(container, ".inbox-foot button", "Back to the inbox");
    assert.deepEqual(reports.slice(2), [["#/inbox/session/s0", "push"]]);
    assert.deepEqual(await cursorModes(reports), []);
  }));

test("HashRoute: a bare load with its rows arriving records nothing", (t) =>
  withApp(t, { rows: [] }, async ({ reports, rerender }) => {
    await rerender({ rows: historyRows() });
    assert.deepEqual(reports, []);
  }));

test("HashRoute: an applied address prop records nothing, and the next click pushes", (t) =>
  withApp(
    t,
    { rows: historyRows(), width: narrowWidth, address: { view: "inbox", entry: { kind: "session", id: "s1" } } },
    async ({ container, reports }) => {
      assert.deepEqual(reports, []);
      assert.equal(cursorKey(container), "session:s1");
      await nav.rowAt(1);
      assert.deepEqual(reports, [["#/inbox/session/s2", "push"]]);
    },
  ));

test("HashRoute: an applied address with no entry, on the order already shown, records nothing and the next click pushes", (t) =>
  withApp(t, { rows: historyRows() }, async ({ reports, rerender }) => {
    await rerender({ rows: historyRows(), address: { view: "inbox", entry: null } });
    assert.deepEqual(reports, [], "the applied order is not reported");
    await nav.rowAt(1);
    assert.deepEqual(reports, [["#/inbox/session/s1", "push"]]);
  }));

test("HashRoute: h and filtering before navigation leave the initial address alone", (t) =>
  withApp(t, { rows: historyRows() }, async ({ container, reports }) => {
    await press("h");
    assert.deepEqual(reports, [], "h changes no address at the inbox");
    await typeFilter(container, "auth");
    assert.deepEqual(reports, [], "filtering before navigation leaves the address alone");
  }));

test("HashRoute: an address prop echoing the one App reported records nothing, and a later click pushes", (t) =>
  withApp(t, { rows: historyRows(), width: narrowWidth }, async ({ container, reports, rerender }) => {
    await click(container, '[data-key="session:s1"]');
    await nav.rowAt(1);
    assert.deepEqual(reports, [
      ["#/inbox/session/s1", "push"],
      ["#/inbox/session/s2", "push"],
    ]);
    await rerender({ rows: historyRows(), address: { view: "inbox", entry: { kind: "session", id: "s2" } } });
    assert.equal(reports.length, 2, "the echo reports nothing");
    await nav.rowAt(-1);
    assert.deepEqual(reports.slice(2), [["#/inbox/session/s1", "push"]]);
    assert.equal(cursorKey(container), "session:s1");
  }));

test("HashRoute: an address whose entry is pending records nothing until the entry arrives", (t) =>
  withApp(
    t,
    { rows: [], width: narrowWidth, address: { view: "inbox", entry: { kind: "session", id: "s1" } } },
    async ({ container, reports, rerender }) => {
      assert.deepEqual(reports, [], "nothing while the entry is pending");
      const address: Address = { view: "inbox", entry: { kind: "session", id: "s1" } };
      await rerender({ rows: historyRows(), address });
      assert.deepEqual(reports, [], "nothing once the entry arrives and is applied");
      assert.equal(cursorKey(container), "session:s1");
      await nav.rowAt(1);
      assert.deepEqual(reports, [["#/inbox/session/s2", "push"]]);
    },
  ));

// archivableRows are historyRows with s0 given the archive kind a session row has, so its More menu archives it.
function archivableRows(): Row[] {
  return [
    session("s0", { label: "waiting work", state: "waiting", archiveKind: "session", archiveId: "s0" }),
    ...historyRows().slice(1),
  ];
}

test("HashRoute: a filter that hides an opened entry drops the open, and clearing it does not move the cursor", (t) =>
  withApp(
    t,
    { rows: historyRows(), address: { view: "inbox", entry: null } },
    async ({ container, reports, rerender }) => {
      await typeFilter(container, "waiting");
      await rerender({ rows: historyRows() });
      const address: Address = { view: "inbox", entry: { kind: "session", id: "s1" } };
      await rerender({ rows: historyRows(), address });
      assert.equal(cursorKey(container), "session:s0", "the cursor stays on its row");
      assert.deepEqual(reports, [["#/inbox/session/s0", "replace"]], "the shown address replaces");
      await typeFilter(container, "");
      assert.equal(cursorKey(container), "session:s0", "clearing the filter does not move the cursor to s1");
      await nav.rowAt(1);
      assert.deepEqual(reports.slice(1), [["#/inbox/session/s1", "push"]], "the next cursor key pushes");
      await nav.rowAt(1);
      assert.deepEqual(reports.slice(2), [["#/inbox/session/s2", "push"]], "the click after it pushes");
    },
  ));

test("HashRoute: an opened row a landed archive marked archived drops the open, and the next click reports", (t) => {
  const rows = archivableRows();
  return withApp(t, { rows }, async ({ container, reports, rerender }) => {
    await click(container, '[data-key="session:s0"] button[aria-label="more"]');
    await click(container, '[data-key="session:s0"] .row-menu-list button', "Archive");
    const gone = () => container.querySelector('[data-key="session:s0"]') === null;
    await until(t.signal, gone, "the row leaving", { step: () => act(turn) });
    assert.equal(cursorKey(container), null);
    assert.deepEqual(reports.at(-1), [inboxAddress, "replace"]);
    const before = reports.length;
    const address: Address = { view: "inbox", entry: { kind: "session", id: "s0" } };
    await rerender({ rows, address });
    assert.equal(cursorKey(container), null, "the reader stays empty");
    assert.deepEqual(reports.slice(before), [[inboxAddress, "replace"]], "the shown address replaces");
    await click(container, '[data-key="session:s2"]');
    assert.deepEqual(reports.slice(before + 1), [["#/inbox/session/s2", "push"]], "the next click pushes");
  });
});

test("HashRoute: an address under archived naming an archived row opens it and records nothing", (t) => {
  const rows = [...historyRows(), session("s9", { label: "old work", archived: true })];
  return withApp(t, { rows }, async ({ container, reports, rerender }) => {
    const address: Address = { view: "archived", entry: { kind: "session", id: "s9" } };
    await rerender({ rows, address });
    assert.equal(cursorKey(container), "session:s9", "the archived row is opened");
    assert.deepEqual(reports, [], "the applied address records nothing");
  });
});

// listHiddenIn is whether the inbox's list is hidden, which the narrow layout does while a page is drawn alone.
function listHiddenIn(container: HTMLElement): boolean {
  const list = container.querySelector(".list");
  assert.ok(list, "the list is rendered");
  return list.hasAttribute("hidden");
}

// readerHiddenIn is whether the reader is hidden.
function readerHiddenIn(container: HTMLElement): boolean {
  const reader = container.querySelector('section[aria-label="reader"]');
  assert.ok(reader, "the reader is rendered");
  return reader.hasAttribute("hidden");
}

test("HashRoute: under 760px the page's Back pushes the inbox's address, which names no row", (t) =>
  withApp(t, { rows: historyRows(), width: narrowWidth }, async ({ container, reports }) => {
    await click(container, '[data-key="session:s1"]');
    assert.deepEqual(reports, [["#/inbox/session/s1", "push"]]);
    await click(container, 'section[aria-label="reader"] button.back');
    assert.equal(listHiddenIn(container), false, "Back draws the inbox");
    assert.deepEqual(reports.slice(1), [[inboxAddress, "push"]], "Back reports the inbox's address");
  }));

test("HashRoute: under 760px a popped inbox address draws the inbox alone, and records nothing", (t) =>
  withApp(
    t,
    { rows: historyRows(), width: narrowWidth, address: { view: "inbox", entry: { kind: "session", id: "s1" } } },
    async ({ container, reports, rerender }) => {
      assert.equal(listHiddenIn(container), true, "the applied row's page draws alone");
      const before = reports.length;
      await rerender({ rows: historyRows(), address: { view: "inbox", entry: null } });
      assert.equal(listHiddenIn(container), false, "the popped inbox address draws the list");
      assert.equal(readerHiddenIn(container), true, "the popped inbox address leaves no page beside it");
      assert.deepEqual(reports.slice(before), [], "the applied address records nothing");
    },
  ));
