import assert from "node:assert/strict";
import { test, type TestContext } from "node:test";

import { create } from "@bufbuild/protobuf";
import { render } from "preact";
import { act } from "preact/test-utils";

import { type AlertBook, emptyBook, endHere, listAlerts, markSeen } from "./alertbook";
import { App } from "./app";
import { createTransport } from "./client";
import { accepting, clientsOver, FakeInbox } from "./fakeinbox";
import { type Alert, AlertSchema } from "./gen/orrery/v1/inbox_pb";
import type { Row } from "./rows";
import { mockTimers } from "./testclock";
import { assertNone, installTestDom, removeTestDom, teardownOnce } from "./testdom";
import { until } from "./testwait";

const wideWidth = 1024;
const narrowWidth = 700;
const webTime = 1_800_000_000;
// now is the page's instant in unix seconds, a minute after the newest notice.
const now = webTime + 60;
const diskAlertKey = "disk-full";
const alertKey = "backup";

// Seen is one report the page made that alerts were seen: their ids, and whether they left the stack with it.
interface Seen {
  ids: string[];
  leave: boolean;
}

// FakeServer answers the page's calls and records them: each request's path and body, in order, and each report of
// seen alerts the page made through onAlertsSeen. Every call answers an empty object, and an event stream stays open
// until its call aborts.
interface FakeServer {
  fetch: typeof globalThis.fetch;
  requests: { path: string; body: string }[];
  // inbox serves the page's Inbox.Send, which carries each key the page sends.
  inbox: FakeInbox;
  seen: Seen[];
}

function fakeServer(): FakeServer {
  const server: FakeServer = {
    fetch: async (input, init) => {
      const request = new Request(input, init);
      const path = new URL(request.url).pathname;
      server.requests.push({ path, body: await request.clone().text() });
      if (path.endsWith("/WatchConversation") || path.endsWith("/Watch")) {
        return new Response(new ReadableStream<Uint8Array>({ start() {} }), {
          status: 200,
          headers: { "content-type": "application/connect+json" },
        });
      }
      return json({});
    },
    requests: [],
    inbox: new FakeInbox(accepting),
    seen: [],
  };
  return server;
}

function json(body: unknown): Response {
  return new Response(JSON.stringify(body), { status: 200, headers: { "content-type": "application/json" } });
}

// alertOf is an alert with id, under key as the inbox writes a key, titled title and raised at time in unix seconds. It is
// in state, and read when read is true, which sets its seen time.
function alertOf(id: string, key: string, title: string, time: number, state = "done", read = false): Alert {
  return create(AlertSchema, {
    id,
    key,
    state,
    title,
    body: `${title} body`,
    time: BigInt(time),
    seen: read ? BigInt(time) : 0n,
  });
}

// readOnly is an alert book of one alert, which is read.
function readOnly(): Alert[] {
  return [alertOf("web", "pane::b", "web finished", webTime, "done", true)];
}

// listed is the notice centre's alerts: an unread pane alert, an unread alert, and a read pane alert.
function listed(): Alert[] {
  return [
    alertOf("web", "pane::b", "web finished", webTime),
    alertOf("disk", `alert:${diskAlertKey}`, "disk nearly full", webTime - 120),
    alertOf("docs", "pane::c", "docs failed", webTime - 300, "done", true),
  ];
}

// stackedAlerts are the alerts the page's stack holds, one per pane and one for the alert. The docs and api alerts are
// read, so two alerts count as unread: the web finished one and the disk one.
function stackedAlerts(): Alert[] {
  return [
    alertOf("web", "pane::b", "web finished", webTime),
    alertOf("docs", "pane::c", "docs failed", webTime - 300, "done", true),
    alertOf("disk", `alert:${diskAlertKey}`, "disk nearly full", webTime - 120),
    alertOf("api", "pane::a", "api needs you", webTime - 60, "waiting", true),
  ];
}

// rows are two conversations in the api directory, one waiting, and one in docs, all seen, so no dwell timer runs.
function rows(): Row[] {
  return [
    row({
      key: "a",
      label: "api one",
      state: "waiting",
      question: "Ship it?",
      questionHash: "hash-a",
      changed: 300,
      seen: 300,
      archiveKind: "session",
      archiveId: "sess-a",
    }),
    row({ key: "b", label: "api two", changed: 200, seen: 200 }),
    row({ key: "c", label: "docs", project: "/work/docs", state: "done", changed: 150, seen: 150 }),
  ];
}

function row(init: Partial<Row> & Pick<Row, "key">): Row {
  return {
    tool: "",
    id: init.key,
    kind: "pane",
    label: init.key,
    project: "/work/api",
    host: "",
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
    putOff: false,
    ...init,
  };
}

// rowsWith is the page's rows with the row under key changed by changed.
function rowsWith(key: string, changed: Partial<Row>): Row[] {
  return rows().map((item) => (item.key === key ? { ...item, ...changed } : item));
}

interface Setup {
  width: number;
  // alerts is the alert inbox the page holds, which the stack and the notice centre are drawn from. It is listed() when
  // none is given.
  alerts?: Alert[];
  rows?: Row[];
  // alertsFailed is whether the latest read of the alert inbox failed, which the notice centre says.
  alertsFailed?: boolean;
}

// withDesk mounts App at the setup's width over a fake server in a fresh DOM, and runs check with its container and the
// server. App is unmounted and the DOM removed when the test ends, or as soon as signal aborts first.
async function withDesk(
  signal: AbortSignal,
  setup: Setup,
  check: (container: HTMLElement, server: FakeServer) => void | Promise<void>,
): Promise<void> {
  const window = installTestDom();
  window.happyDOM.setViewport({ width: setup.width, height: 800 });
  const container = document.createElement("div");
  document.body.append(container);
  const server = fakeServer();
  const clients = clientsOver(createTransport({ baseUrl: "https://orrery.test", fetch: server.fetch }), server.inbox);
  // The page holds the alert book, and a report of seen alerts is applied to it and drawn, as main.tsx applies it.
  let book: AlertBook = listAlerts(emptyBook, setup.alerts ?? listed());
  const draw = () => {
    render(
      <App
        rows={setup.rows ?? rows()}
        now={now}
        clients={clients}
        alerts={book}
        alertsFailed={setup.alertsFailed ?? false}
        onAlertsSeen={onAlertsSeen}
      />,
      container,
    );
  };
  function onAlertsSeen(ids: string[], leave: boolean): void {
    server.seen.push({ ids, leave });
    book = markSeen(book, ids);
    if (leave) {
      book = endHere(book, ids);
    }
    draw();
  }
  const teardown = teardownOnce(signal, async () => {
    await act(() => {
      render(null, container);
    });
    container.remove();
    await removeTestDom(window);
  });
  try {
    await act(() => {
      draw();
    });
    await act(() => {});
    await check(container, server);
  } finally {
    await teardown();
  }
}

// one returns the element under root that matches selector, which must be there.
function one(root: ParentNode, selector: string): HTMLElement {
  const found = root.querySelector<HTMLElement>(selector);
  if (found === null) {
    throw new Error(`no element matches ${selector}`);
  }
  return found;
}

// press dispatches a click on the element, and lets Preact draw what the click changed.
async function press(element: Element | null | undefined): Promise<void> {
  if (!element) {
    throw new Error("the element to press is drawn");
  }
  await act(() => {
    element.dispatchEvent(new Event("click", { bubbles: true }));
  });
}

// rail is the inbox rail, which must be drawn.
function rail(container: HTMLElement): HTMLElement {
  return one(container, "nav.rail.start");
}

// headBell is the bell in the inbox head, which must be drawn.
function headBell(container: HTMLElement): HTMLElement {
  return one(container, '.inbox-head .end button[aria-label="Notices"]');
}

// railBell is the Notices tile on the rail, which must be drawn.
function railBell(container: HTMLElement): HTMLElement {
  return one(rail(container), 'button[aria-label="Notices"]');
}

// labelOf names a rail child: its aria-label when it has one, else its class.
function labelOf(element: Element): string {
  return element.getAttribute("aria-label") ?? element.className;
}

// centre is the notice centre, when it is drawn.
function centre(container: HTMLElement): HTMLElement | null {
  return container.querySelector<HTMLElement>("section.ncentre");
}

// centreDrawn reports whether the centre is drawn. The tests assert on this flag and not on the element: a failed
// assertion on an element prints the page's DOM, which is far too large to print.
function centreDrawn(container: HTMLElement): boolean {
  return centre(container) !== null;
}

// centreRows are the rows the centre draws, in order.
function centreRows(container: HTMLElement): HTMLElement[] {
  return [...container.querySelectorAll<HTMLElement>("section.ncentre button.notice")];
}

// markAllOf is the centre's Mark all read control, when it is drawn.
function markAllOf(container: HTMLElement): HTMLElement | undefined {
  return Array.from(container.querySelectorAll<HTMLElement>("section.ncentre button")).find(
    (button) => button.textContent === "Mark all read",
  );
}

// buttonNamed finds the button under root whose text is label, when one is drawn.
function buttonNamed(root: ParentNode, label: string): HTMLElement | undefined {
  return Array.from(root.querySelectorAll<HTMLElement>("button")).find((button) => button.textContent === label);
}

// buttonLabels are the texts of the buttons under root, in order. The tests assert on these and not on the elements, since
// a failed assertion on an element prints the page's DOM.
function buttonLabels(root: ParentNode): string[] {
  return Array.from(root.querySelectorAll<HTMLElement>("button"), (button) => button.textContent ?? "");
}

// stackRowOf finds the stack's row whose body is body, which the fixtures give each notice as "<title> body".
function stackRowOf(container: HTMLElement, body: string): HTMLElement | undefined {
  return [...container.querySelectorAll<HTMLElement>(".notices > .notice")].find(
    (element) => element.querySelector(".b")?.textContent === body,
  );
}

// bellCount reads the unread count the head bell draws, or "" when it draws none.
function bellCount(container: HTMLElement): string {
  return headBell(container).querySelector(".n.new")?.textContent ?? "";
}

// settle is the wait between checks in a test whose timers are mocked. It awaits act, which applies the renders the page
// has queued, and waits on no timer, so the mocked clock stays where the test put it.
function settle(): Promise<void> {
  return act(() => {});
}

// advance moves the mocked clock forward by ms and flushes the renders its timers cause.
async function advance(t: TestContext, ms: number): Promise<void> {
  await act(() => {
    t.mock.timers.tick(ms);
  });
}

// centreRowOf finds the centre's row whose body is body, which the fixtures give each notice as "<title> body".
function centreRowOf(container: HTMLElement, body: string): HTMLElement | undefined {
  return centreRows(container).find((element) => element.querySelector(".b")?.textContent === body);
}

// cursored is the key of the list row the cursor rests on, or null when none does.
function cursored(container: HTMLElement): string | null {
  return container.querySelector('[data-key][aria-current="true"]')?.getAttribute("data-key") ?? null;
}

// readerDrawn reports whether the reader column is drawn.
function readerDrawn(container: HTMLElement): boolean {
  return container.querySelector('section[aria-label="reader"]:not([hidden])') !== null;
}

// listHidden reports whether the inbox list is hidden.
function listHidden(container: HTMLElement): boolean {
  return one(container, ".list").hasAttribute("hidden");
}

// collapseInbox collapses the inbox to its rail with the inbox foot's control.
async function collapseInbox(container: HTMLElement): Promise<void> {
  await press(one(container, '.inbox-foot button[aria-label="Collapse the inbox"]'));
}

// openCentre opens the centre from the inbox head's bell.
async function openCentre(container: HTMLElement): Promise<void> {
  await press(headBell(container));
  assert.ok(centre(container) !== null, "the centre is drawn once its bell is pressed");
}

// stackMore is the stack's "N more in Notices" link, which must be drawn.
function stackMore(container: HTMLElement): HTMLElement {
  return one(container, "button.notices-more");
}

// pressRow clicks the row under key, which moves the cursor to it and opens its reply box with the focus in it, then
// takes the focus off the box, so the page's keys reach the list.
async function pressRow(container: HTMLElement, key: string): Promise<void> {
  await press(one(container, `[data-key="${key}"]`));
  await act(() => {
    if (document.activeElement instanceof HTMLElement) {
      document.activeElement.blur();
    }
  });
}

// keyPress dispatches a keydown on the document, where the page's key listener hears it, and lets Preact draw what the
// key changed.
async function keyPress(key: string): Promise<void> {
  await act(() => {
    document.dispatchEvent(new KeyboardEvent("keydown", { key, cancelable: true }));
  });
}

// archiveFromRow opens the More menu of the list row under key and chooses its Archive.
async function archiveFromRow(container: HTMLElement, key: string): Promise<void> {
  await press(one(container, `[data-key="${key}"] button[aria-label="more"]`));
  const item = [...container.querySelectorAll<HTMLElement>(`[data-key="${key}"] .row-menu-list button`)].find(
    (candidate) => candidate.textContent.trim() === "Archive",
  );
  await press(item);
}

// archiveFromHead opens the More menu of the reader's head and chooses its Archive, which archives the row the reader shows.
async function archiveFromHead(container: HTMLElement): Promise<void> {
  await press(one(container, 'section[aria-label="reader"]:not([hidden]) .btn.more'));
  const item = [...container.querySelectorAll<HTMLElement>('section[aria-label="reader"] .head-menu button')].find(
    (candidate) => candidate.textContent.trim() === "Archive",
  );
  await press(item);
}

// callsTo counts the requests the fake server took for the method whose path ends in suffix.
function callsTo(server: FakeServer, suffix: string): number {
  return server.requests.filter((request) => request.path.endsWith(suffix)).length;
}

// keysSent are the keys of each SendKeys the page sent through Inbox.Send, in the order they were sent.
function keysSent(server: FakeServer): string[][] {
  return server.inbox.messages.flatMap((message) => (message.body.case === "sendKeys" ? [message.body.value.keys] : []));
}

const markSeenSuffix = "/orrery.v1.Panes/MarkSeen";
const archiveSuffix = "/orrery.v1.Epics/Archive";
const bringBackSuffix = "/orrery.v1.Control/BringBack";

test("NoticeBell: the inbox head draws the bell between search and New, labelled Notices", (t) =>
  withDesk(t.signal, { width: wideWidth }, (container) => {
    const controls = Array.from(container.querySelectorAll(".inbox-head .end > button")).map(
      (button) => button.getAttribute("aria-label") ?? button.textContent?.trim(),
    );
    assert.deepEqual(controls, ["Search sessions and Changes", "Hosts", "Notices", "New"]);
  }));

test("NoticeBell: the rail's Notices tile sits between Search and Keys, with the inbox collapsed", (t) =>
  withDesk(t.signal, { width: wideWidth }, async (container) => {
    await collapseInbox(container);
    assert.deepEqual(
      Array.from(rail(container).children).map(labelOf).slice(-4),
      ["New session", "Search", "Notices", "Keys"],
    );
  }));

test("NoticeBell: no title row draws a bell", (t) =>
  withDesk(t.signal, { width: wideWidth }, async (container) => {
    await press(one(container, `[data-key="b"]`));
    assert.equal(container.querySelectorAll(".title-row button[aria-label='Notices']").length, 0);
  }));

test("NoticeBell: with unread notices the head bell and the rail tile tip Notices · N unread", (t) =>
  withDesk(t.signal, { width: wideWidth }, async (container) => {
    await until(
      t.signal,
      () => headBell(container).getAttribute("title") === "Notices · 2 unread",
      "the head bell's tip",
    );
    await collapseInbox(container);
    assert.equal(railBell(container).getAttribute("data-tip"), "Notices · 2 unread");
  }));

test("NoticeBell: with no unread notices the head bell and the rail tile tip Notices", (t) =>
  withDesk(t.signal, { width: wideWidth, alerts: readOnly() }, async (container) => {
    await openCentre(container);
    await until(t.signal, () => centreRows(container).length === 1, "the log's one row");
    await press(one(container, 'section.ncentre button[aria-label="Close"]'));
    assert.equal(headBell(container).getAttribute("title"), "Notices");
    await collapseInbox(container);
    assert.equal(railBell(container).getAttribute("data-tip"), "Notices");
  }));

test("NoticeBell: the unread count is drawn in the new role on the head bell and the rail tile", (t) =>
  withDesk(t.signal, { width: wideWidth }, async (container) => {
    await until(t.signal, () => headBell(container).querySelector(".n.new") !== null, "the head bell's count");
    assert.equal(headBell(container).querySelector(".n.new")?.textContent, "2");
    await collapseInbox(container);
    assert.equal(railBell(container).querySelector(".n.new")?.textContent, "2");
  }));

test("NoticeBell: no count is drawn on either bell when no notice is unread", (t) =>
  withDesk(t.signal, { width: wideWidth, alerts: readOnly() }, async (container) => {
    await openCentre(container);
    await until(t.signal, () => centreRows(container).length === 1, "the log's one row");
    await press(one(container, 'section.ncentre button[aria-label="Close"]'));
    assertNone(headBell(container).querySelector(".n"));
    await collapseInbox(container);
    assertNone(railBell(container).querySelector(".n"));
  }));

test("NoticeBell: a click on the head bell opens the notice centre", (t) =>
  withDesk(t.signal, { width: wideWidth }, async (container) => {
    assert.equal(centreDrawn(container), false);
    await openCentre(container);
  }));

test("NoticeBell: a click on the rail's Notices tile opens the notice centre", (t) =>
  withDesk(t.signal, { width: wideWidth }, async (container) => {
    await collapseInbox(container);
    assert.equal(centreDrawn(container), false);
    await press(railBell(container));
    assert.ok(centre(container) !== null, "the centre is drawn once the rail's Notices tile is pressed");
  }));

test("NoticeStack: the N more in Notices link opens the notice centre in the page", (t) =>
  withDesk(t.signal, { width: wideWidth, alerts: stackedAlerts() }, async (container) => {
    assert.equal(stackMore(container).textContent, "1 more in Notices");
    assert.equal(centreDrawn(container), false);
    await press(stackMore(container));
    assert.ok(centre(container) !== null, "the centre is drawn once the link is pressed");
  }));

// pressStackOpenWithCentre opens the centre, then presses Open on the stack row that names pane b. The press reports the
// row's alert seen, closes the centre, and lands the cursor on the row.
async function pressStackOpenWithCentre(signal: AbortSignal, container: HTMLElement, server: FakeServer): Promise<void> {
  await openCentre(container);
  await press(stackRowOf(container, "web finished body")?.querySelector("button:not(.quiet)"));
  await until(signal, () => server.seen.length === 1, "the seen report the stack row sent");
  assert.deepEqual(server.seen, [{ ids: ["web"], leave: true }]);
  assert.equal(centreDrawn(container), false, "the centre closes once the stack row is opened");
  await until(signal, () => cursored(container) === "b", "the cursor on the stack row's pane");
}

test("NoticeStack: at 1024px, Open on a stack row with the centre open reports seen, closes the centre, and lands on the row", (t) =>
  withDesk(t.signal, { width: wideWidth, alerts: stackedAlerts() }, (container, server) =>
    pressStackOpenWithCentre(t.signal, container, server),
  ));

test("NoticeStack: at 700px, Open on a stack row with the centre open reports seen, closes the centre, and lands on the row", (t) =>
  withDesk(t.signal, { width: narrowWidth, alerts: stackedAlerts() }, (container, server) =>
    pressStackOpenWithCentre(t.signal, container, server),
  ));

test("NoticeStack: a put-off pane notice draws Open and Bring it back, and no Answer", (t) =>
  withDesk(
    t.signal,
    {
      width: wideWidth,
      rows: rowsWith("a", { putOff: true, questionHash: "hash-a", changed: 300 }),
      alerts: [alertOf("api", "pane::a", "api needs you", webTime, "waiting")],
    },
    async (container, server) => {
      const stackRow = stackRowOf(container, "api needs you body");
      assert.ok(stackRow !== undefined, "the put-off notice is on the stack");
      assert.deepEqual(buttonLabels(stackRow), ["Open", "Bring it back", "Dismiss"], "a put-off notice's controls");
      await press(buttonNamed(stackRow, "Bring it back"));
      await until(t.signal, () => callsTo(server, bringBackSuffix) === 1, "the Bring it back call");
      const call = server.requests.find((request) => request.path.endsWith(bringBackSuffix));
      assert.deepEqual(JSON.parse(call?.body ?? "{}"), { kind: "pane", id: "a", questionHash: "hash-a", changed: "300" });
      assert.deepEqual(server.seen, [], "Bring it back reports no alert seen");
      assert.ok(stackRowOf(container, "api needs you body") !== undefined, "the notice stays on the stack");
    },
  ));

test("NoticeStack: an archived waiting row's notice draws Open and no Answer and no Bring it back", (t) =>
  withDesk(
    t.signal,
    {
      width: wideWidth,
      rows: rowsWith("a", { archived: true }),
      alerts: [alertOf("api", "pane::a", "api needs you", webTime, "waiting")],
    },
    (container) => {
      const stackRow = stackRowOf(container, "api needs you body");
      assert.ok(stackRow !== undefined, "the archived notice is on the stack");
      assert.deepEqual(buttonLabels(stackRow), ["Open", "Dismiss"], "an archived notice's controls");
    },
  ));

test("NoticeStack: a notice that leaves the stack after 8 s leaves its alert unread, so the bell still counts it", (t) => {
  mockTimers(t, ["setTimeout"]);
  return withDesk(t.signal, { width: wideWidth }, async (container, server) => {
    await until(t.signal, () => stackRowOf(container, "web finished body") !== undefined, "the notice in the stack", {
      step: settle,
    });
    await until(t.signal, () => bellCount(container) === "2", "the bell's count of 2", { step: settle });
    await advance(t, 8000);
    assert.equal(stackRowOf(container, "web finished body"), undefined, "the notice is still on the stack at 8000 ms");
    await settle();
    assert.deepEqual(server.seen, [], "no seen report was made for the notice that left the stack");
    assert.equal(bellCount(container), "2", "the notice that left the stack no longer counts as unread");
  });
});

test("NoticeBell: Dismiss on a stack row reports its alert seen, and the bell's count drops by the notice it read", (t) =>
  withDesk(t.signal, { width: wideWidth, alerts: stackedAlerts() }, async (container, server) => {
    await until(t.signal, () => bellCount(container) === "2", "the bell's count of 2");
    await press(stackRowOf(container, "web finished body")?.querySelector(".acts > button.quiet"));
    await until(t.signal, () => bellCount(container) === "1", "the bell's count after Dismiss");
    assert.deepEqual(server.seen, [{ ids: ["web"], leave: true }], "Dismiss reports its alert seen and leaving the stack");
  }));

test("NoticeBell: Mark all read in the centre reports the unread alerts seen, and the bell's count clears", (t) =>
  withDesk(t.signal, { width: wideWidth }, async (container, server) => {
    await until(t.signal, () => bellCount(container) === "2", "the bell's count of 2");
    await openCentre(container);
    await until(t.signal, () => markAllOf(container) !== undefined, "the Mark all read control");
    await press(markAllOf(container));
    await until(t.signal, () => bellCount(container) === "", "the bell's count cleared");
    assert.deepEqual(server.seen, [{ ids: ["web", "disk"], leave: false }], "Mark all read reports the unread alerts seen");
  }));

test("NoticeCentre: its rows are the notice log's rows, each drawn with its body", (t) =>
  withDesk(t.signal, { width: wideWidth }, async (container) => {
    await openCentre(container);
    await until(t.signal, () => centreRows(container).length === 3, "the centre's three rows");
    assert.deepEqual(
      centreRows(container).map((element) => element.querySelector(".b")?.textContent),
      ["web finished body", "disk nearly full body", "docs failed body"],
    );
  }));

test("NoticeCentre: a click on a row reports its alert seen, lands on it, and closes the centre", (t) =>
  withDesk(t.signal, { width: wideWidth }, async (container, server) => {
    await openCentre(container);
    await until(t.signal, () => centreRows(container).length === 3, "the centre's three rows");
    await press(centreRowOf(container, "web finished body"));
    await until(t.signal, () => server.seen.length === 1, "the seen report the row sent");
    assert.deepEqual(server.seen, [{ ids: ["web"], leave: true }]);
    await until(t.signal, () => cursored(container) === "b", "the cursor on the row's pane");
    assert.equal(centreDrawn(container), false, "the centre closes once its row is opened");
  }));

test("NoticeCentre: an alert row reports its alert seen, lands nowhere, and closes the centre", (t) =>
  withDesk(
    t.signal,
    { width: wideWidth, alerts: [alertOf("backup", `alert:${alertKey}`, "backup failed", webTime)] },
    async (container, server) => {
      await pressRow(container, "c");
      await until(t.signal, () => cursored(container) === "c", "the cursor on the docs row");
      await openCentre(container);
      await until(t.signal, () => centreRows(container).length === 1, "the centre's alert row");
      await press(centreRowOf(container, "backup failed body"));
      await until(t.signal, () => server.seen.length === 1, "the seen report the alert row sent");
      assert.deepEqual(server.seen, [{ ids: ["backup"], leave: true }]);
      assert.equal(cursored(container), "c", "the alert row moves the cursor nowhere");
      assert.equal(centreDrawn(container), false, "the centre closes once its row is opened");
    },
  ));

test("NoticeCentre: Mark all read reports the unread alerts seen, and does not take them off the stack", (t) =>
  withDesk(t.signal, { width: wideWidth }, async (container, server) => {
    await openCentre(container);
    await until(t.signal, () => markAllOf(container) !== undefined, "the Mark all read control");
    await press(markAllOf(container));
    await until(t.signal, () => server.seen.length === 1, "the seen report Mark all read made");
    assert.deepEqual(server.seen, [{ ids: ["web", "disk"], leave: false }]);
  }));

test("NoticeCentre: Close closes the centre", (t) =>
  withDesk(t.signal, { width: wideWidth }, async (container) => {
    await openCentre(container);
    await press(one(container, 'section.ncentre button[aria-label="Close"]'));
    assert.equal(centreDrawn(container), false);
  }));

test("NoticeBell: a failed read of the alert inbox keeps the rows and says so", (t) =>
  withDesk(t.signal, { width: wideWidth, alertsFailed: true }, async (container) => {
    await openCentre(container);
    await until(t.signal, () => container.querySelector('section.ncentre [role="alert"]') !== null, "the failure line");
    assert.equal(
      one(container, 'section.ncentre [role="alert"]').textContent,
      "The notices could not be read.",
    );
    assert.equal(centreRows(container).length, 3, "the rows the alert book holds stay drawn");
  }));

test("NoticeCentre: wide, the centre is an overlay in the page, and the inbox list stays drawn", (t) =>
  withDesk(t.signal, { width: wideWidth }, async (container) => {
    await openCentre(container);
    const overlay = one(container, "section.ncentre");
    assert.equal(overlay.getAttribute("role"), "dialog");
    assert.ok(overlay.closest(".panes") !== null, "the overlay is drawn in the page's panes");
    assert.equal(listHidden(container), false, "the inbox list stays on screen behind the overlay");
  }));

test("NoticeCentre: under 760px the centre is a Notices page, and Back returns to the inbox", (t) =>
  withDesk(t.signal, { width: narrowWidth }, async (container) => {
    await openCentre(container);
    const page = one(container, "section.ncentre.flat");
    assert.equal(page.querySelector(".crumb.here")?.textContent, "Notices");
    assert.equal(listHidden(container), true, "the list does not draw beside the centre page");
    await press(one(container, 'section.ncentre button[aria-label="back"]'));
    assert.equal(centreDrawn(container), false);
    assert.equal(listHidden(container), false, "Back shows the inbox again");
  }));

test("NoticeCentre: under 760px Back from the centre returns to the page open before it", (t) =>
  withDesk(t.signal, { width: narrowWidth, alerts: stackedAlerts() }, async (container) => {
    await press(one(container, `[data-key="b"]`));
    assert.equal(readerDrawn(container), true, "the reader page is drawn before the centre opens");
    await press(stackMore(container));
    assert.ok(centre(container) !== null, "the centre is drawn once its link is pressed");
    assert.equal(readerDrawn(container), false, "the centre draws alone, without the reader page");
    await press(one(container, 'section.ncentre button[aria-label="back"]'));
    assert.equal(readerDrawn(container), true, "Back returns to the reader page");
  }));

test("NoticeCentre: Escape closes the centre overlay, and once it is shut Escape interrupts the working row", (t) =>
  withDesk(t.signal, { width: wideWidth }, async (container, server) => {
    await pressRow(container, "b");
    await until(t.signal, () => cursored(container) === "b", "the cursor on the working row");
    await openCentre(container);
    await keyPress("Escape");
    assert.equal(centreDrawn(container), false, "Escape closes the centre");
    await keyPress("Escape");
    await until(
      t.signal,
      () => keysSent(server).length === 1,
      "with the centre shut, Escape interrupts the working row",
    );
  }));

test("NoticeCentre: under 760px Escape closes the centre page, and the reader page the centre covered draws again", (t) =>
  withDesk(t.signal, { width: narrowWidth, alerts: stackedAlerts() }, async (container) => {
    await pressRow(container, "b");
    await press(stackMore(container));
    assert.ok(centre(container) !== null, "the centre page is drawn");
    await keyPress("Escape");
    assert.equal(centreDrawn(container), false, "Escape closes the centre page");
    assert.equal(readerDrawn(container), true, "the reader page the centre covered draws again");
  }));

test("NoticeCentre: 1, 2 and 3 send nothing while the centre is open, and 2 answers once it is shut", (t) =>
  withDesk(t.signal, { width: wideWidth }, async (container, server) => {
    await pressRow(container, "a");
    await until(t.signal, () => cursored(container) === "a", "the cursor on the waiting row");
    await openCentre(container);
    await keyPress("1");
    await keyPress("2");
    await keyPress("3");
    await keyPress("Escape");
    assert.equal(centreDrawn(container), false, "Escape closes the centre");
    await keyPress("2");
    await until(t.signal, () => keysSent(server).length >= 1, "the answer once the centre is shut");
    assert.deepEqual(keysSent(server), [["2"]], "only the key pressed once the centre was shut was sent");
  }));

test("NoticeCentre: with the list on screen beside the centre, x and e act on the cursor row, and its row menu's Archive archives it", (t) =>
  withDesk(t.signal, { width: wideWidth }, async (container, server) => {
    await pressRow(container, "a");
    await until(t.signal, () => cursored(container) === "a", "the cursor on the waiting row");
    await until(t.signal, () => listHidden(container) === false, "the expanded inbox draws beside the page");
    await openCentre(container);
    const seenBefore = callsTo(server, markSeenSuffix);
    await keyPress("x");
    await until(t.signal, () => callsTo(server, markSeenSuffix) === seenBefore + 1, "x marks the cursor row seen");
    await keyPress("e");
    await until(t.signal, () => callsTo(server, markSeenSuffix) === seenBefore + 2, "e marks the cursor row seen");
    await archiveFromRow(container, "a");
    await until(t.signal, () => callsTo(server, archiveSuffix) === 1, "the row's Archive archives the cursor row");
  }));

test("NoticeCentre: under 760px the centre covers the cursor row, so x, e and A do nothing on it until it is shut, and then its head's More Archive archives it", (t) =>
  withDesk(t.signal, { width: narrowWidth, alerts: stackedAlerts() }, async (container, server) => {
    await pressRow(container, "a");
    await press(stackMore(container));
    assert.ok(centre(container) !== null, "the centre page is drawn");
    await keyPress("x");
    await keyPress("e");
    await keyPress("A");
    await keyPress("Escape");
    assert.equal(centreDrawn(container), false, "Escape closes the centre page");
    await archiveFromHead(container);
    await until(t.signal, () => callsTo(server, archiveSuffix) >= 1, "the head's Archive once the centre is shut");
    assert.equal(callsTo(server, markSeenSuffix), 0, "x and e marked nothing while the centre covered the row");
    assert.equal(callsTo(server, archiveSuffix), 1, "only the head's Archive, once the centre was shut, archived");
  }));
