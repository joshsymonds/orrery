import * as nav from "./testnavigation";
import assert from "node:assert/strict";
import { test } from "node:test";

import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { render } from "preact";
import { act } from "preact/test-utils";

import { App } from "./app";
import type { Address } from "./router";
import { createClients, createTransport } from "./client";
import { type EpicsView, epicsView } from "./epics";
import {
  type Epic,
  EpicSchema,
  type EpicStep,
  EpicStepSchema,
  EpicsGetResponseSchema,
} from "./gen/orrery/v1/epics_pb";
import type { Row } from "./rows";
import { assertNone, installTestDom, removeTestDom, teardownOnce } from "./testdom";

const now = 1000;

// quietFetch answers the app's calls without data: a unary call with an empty object, and a stream with a body that
// stays open until its call aborts, so no conversation arrives and no timer runs.
async function quietFetch(input: RequestInfo | URL, init?: RequestInit): Promise<Response> {
  const request = new Request(input, init);
  if (new URL(request.url).pathname.endsWith("/WatchConversation")) {
    return new Response(new ReadableStream<Uint8Array>({ start() {} }), {
      status: 200,
      headers: { "content-type": "application/connect+json" },
    });
  }
  return new Response("{}", { status: 200, headers: { "content-type": "application/json" } });
}

// row is a seen row, so no dwell timer runs on the cursor's row.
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

// fixture has one row that needs you, one working and one done, in inbox order.
function fixture(): Row[] {
  return [
    row({
      key: "a",
      label: "api",
      project: "/work/api",
      state: "waiting",
      question: "Ship it?",
      changed: 300,
      seen: 300,
    }),
    row({ key: "b", label: "web", project: "/work/web", state: "working", changed: 200, seen: 200 }),
    row({ key: "c", label: "docs", project: "/work/docs", state: "done", changed: 150, seen: 150 }),
  ];
}

const widgetsRepo = "widgets-5d0c1a7";

function makeEpic(slug: string, init: MessageInitShape<typeof EpicSchema> = {}): Epic {
  return create(EpicSchema, {
    id: `${widgetsRepo}/${slug}`,
    repository: widgetsRepo,
    slug,
    outcome: "",
    live: true,
    ...init,
  });
}

function makeStep(id: string): EpicStep {
  return create(EpicStepSchema, { id, task: id, agent: "builder", doing: "", held: false });
}

// withInbox mounts the app over quietFetch in a fresh DOM and runs check. The app is unmounted and the DOM removed when
// the test ends, or as soon as signal aborts, as app.test.tsx's withApp does.
async function withInbox(
  signal: AbortSignal,
  props: { rows?: Row[]; epics?: EpicsView; address?: Address },
  check: (container: HTMLElement) => void | Promise<void>,
): Promise<void> {
  const window = installTestDom();
  const container = document.createElement("div");
  document.body.append(container);
  const clients = createClients(createTransport({ baseUrl: "https://orrery.test", fetch: quietFetch }));
  const teardown = teardownOnce(signal, async () => {
    await act(() => {
      render(null, container);
    });
    container.remove();
    await removeTestDom(window);
  });
  try {
    await act(() => {
      render(
        <App rows={props.rows ?? fixture()} now={now} clients={clients} epics={props.epics} address={props.address} />,
        container,
      );
    });
    await check(container);
  } finally {
    await teardown();
  }
}

async function press(key: string): Promise<void> {
  await act(() => {
    document.dispatchEvent(new KeyboardEvent("keydown", { key, cancelable: true }));
  });
}

// dispatchOn fires an event of the type on the element, as the browser does for a pointer or a click.
async function dispatchOn(element: Element | null, type: string): Promise<void> {
  assert.ok(element, `the page has an element for ${type}`);
  await act(() => {
    element.dispatchEvent(new Event(type, { bubbles: true }));
  });
}

async function clickRow(container: HTMLElement, key: string): Promise<void> {
  await dispatchOn(container.querySelector(`[data-key="${key}"]`), "click");
}

// replyBox is the cursor's visible reply box. A missing box fails the test.
function replyBox(container: HTMLElement): HTMLTextAreaElement {
  const box = container.querySelector<HTMLTextAreaElement>(".reply:not([hidden]) textarea");
  if (box === null) {
    assert.fail("the cursor's reply box is drawn");
  }
  return box;
}

// shiftTabFrom presses Shift+Tab in the element, as a key pressed in a focused box is, and returns whether the press
// was default-prevented.
async function shiftTabFrom(element: Element): Promise<boolean> {
  const tab = new KeyboardEvent("keydown", { key: "Tab", shiftKey: true, bubbles: true, cancelable: true });
  await act(() => {
    element.dispatchEvent(tab);
  });
  return tab.defaultPrevented;
}

// leaveReplyBox leaves the cursor's reply box the way a row's opening leaves it on origin: it focuses the visible reply
// box, then presses Shift+Tab in it. It returns whether the press was default-prevented.
async function leaveReplyBox(container: HTMLElement): Promise<boolean> {
  const box = replyBox(container);
  await act(() => {
    box.focus();
  });
  return shiftTabFrom(box);
}

// paneState is the inbox state the app draws on the panes: expanded or collapsed.
function paneState(container: HTMLElement): string | null {
  return container.querySelector(".panes")?.getAttribute("data-inbox") ?? null;
}

test("InboxFlyout: the inbox is expanded before a row is opened, and stays expanded once a click opens one", (t) =>
  withInbox(t.signal, {}, async (container) => {
    assert.equal(paneState(container), "expanded");
    await clickRow(container, "b");
    assert.equal(paneState(container), "expanded");
  }));

test("InboxFlyout: a step entry's page has the step as its page crumb, opening on the epic's crumb with no mark or count before it", (t) => {
  const epic = makeEpic("first", { runningSteps: [makeStep("s1")] });
  const detail = create(EpicsGetResponseSchema, { epic, questions: [{ id: "Q1", text: "Which way?" }] });
  const epics = epicsView([epic], new Map([[epic.id, detail]]));
  const address: Address = { view: "inbox", entry: { kind: "step", id: "s1" } };
  return withInbox(t.signal, { rows: [], epics, address }, async (container) => {
    const reader = 'section[aria-label="reader"] .title-row';
    assert.equal(container.querySelector(`${reader} .crumb.here`)?.textContent, "s1", "the cursor's step is the page");
    assert.equal(container.querySelector(`${reader} .crumbs`)?.firstElementChild?.classList.contains("crumb"), true);
    assertNone(container.querySelector(`${reader} .mark-crumb, ${reader} .needs`));
  });
});

test("InboxFlyout: a click on the inbox's collapse control collapses it and the rail's mark expands it, and B does neither", (t) =>
  withInbox(t.signal, {}, async (container) => {
    await clickRow(container, "b");
    await dispatchOn(container.querySelector('.inbox-foot button[aria-label="Collapse the inbox"]'), "click");
    assert.equal(paneState(container), "collapsed");
    await leaveReplyBox(container);
    assert.equal(paneState(container), "collapsed", "Shift+Tab leaves the inbox alone");
    await press("B");
    assert.equal(paneState(container), "collapsed", "B does not expand the inbox");
    await dispatchOn(container.querySelector('nav.rail.start button[aria-label="Expand the inbox"]'), "click");
    assert.equal(paneState(container), "expanded");
    await press("B");
    assert.equal(paneState(container), "expanded", "B does not collapse the inbox");
  }));

test("InboxFlyout: the brand row holds no counts row", (t) =>
  withInbox(t.signal, {}, (container) => {
    assertNone(container.querySelector(".counts"));
  }));

// cursorKey is the key of the row the cursor rests on, or null when no row does.
function cursorKey(container: HTMLElement): string | null {
  return container.querySelector(".row.cur")?.getAttribute("data-key") ?? null;
}

test("InboxPin: h at a row's first crumb leaves the inbox as it is, expanded or collapsed", (t) =>
  withInbox(t.signal, {}, async (container) => {
    await clickRow(container, "b");
    await leaveReplyBox(container);
    await press("h");
    assert.equal(paneState(container), "expanded", "h leaves an expanded inbox expanded");
    await nav.control('[aria-label="Collapse the inbox"]');
    await press("h");
    assert.equal(paneState(container), "collapsed", "h leaves a collapsed inbox collapsed");
  }));

// resizeWindow sets the viewport of the window the test's DOM is in, the one installTestDom made, to width pixels wide,
// as a resize does. It runs inside act, so the renders the resize causes are applied.
async function resizeWindow(width: number): Promise<void> {
  const view = (globalThis as unknown as { window: ReturnType<typeof installTestDom> }).window;
  await act(() => {
    view.happyDOM.setViewport({ width, height: 800 });
  });
}

// narrowWindow narrows the window from the wide default to width. happy-dom's media query starts out not matching, so
// it fires change for a narrowing only after a resize has shown it a match. The window is widened by a pixel first,
// which is that resize. A browser's query fires change on every crossing, so it needs no such step.
async function narrowWindow(width: number): Promise<void> {
  await resizeWindow(1025);
  await resizeWindow(width);
}

test("InboxPin: at 700px a row opened by click leaves the inbox as the stacked layout draws it, and clicking a second row moves the cursor", (t) =>
  withInbox(t.signal, {}, async (container) => {
    await narrowWindow(700);
    await clickRow(container, "a");
    assert.equal(paneState(container), "expanded", "a narrow window draws the inbox expanded once a row is open");
    await leaveReplyBox(container);
    await nav.rowAt(1);
    assert.equal(cursorKey(container), "c", "the click opens the next row");
    assert.equal(paneState(container), "expanded");
  }));

test("InboxPin: at 700px b and h after a row is opened leave the inbox expanded", (t) =>
  withInbox(t.signal, {}, async (container) => {
    await narrowWindow(700);
    await clickRow(container, "b");
    await leaveReplyBox(container);
    await press("b");
    assert.equal(paneState(container), "expanded", "b collapses no stacked inbox");
    await press("h");
    assert.equal(paneState(container), "expanded", "h collapses no stacked inbox");
  }));

test("InboxPin: a collapsed inbox narrowed from wide with a row open reads expanded, and reads collapsed again once widened", (t) =>
  withInbox(t.signal, {}, async (container) => {
    // The click opens the row while the window is wide, and b collapses the inbox. The widened read is collapsed only if
    // the collapse was kept through the narrow layout.
    await clickRow(container, "b");
    await leaveReplyBox(container);
    await nav.control('[aria-label="Collapse the inbox"]');
    assert.equal(paneState(container), "collapsed");
    await narrowWindow(700);
    assert.equal(paneState(container), "expanded", "the narrowed window draws the stacked inbox");
    await resizeWindow(1024);
    assert.equal(paneState(container), "collapsed", "widened again, the inbox is collapsed as it was left");
  }));
