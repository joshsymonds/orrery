import assert from "node:assert/strict";
import { test } from "node:test";

import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { type JSX, render } from "preact";
import { act } from "preact/test-utils";

import { App } from "./app";
import { createClients, createTransport } from "./client";
import { type EpicsView, epicsView } from "./epics";
import { type Epic, EpicSchema, EpicsGetResponseSchema } from "./gen/orrery/v1/epics_pb";
import { type HostStatusResponse, HostStatusResponseSchema } from "./gen/orrery/v1/orrery_pb";
import { type HeadStore, localHeadStore, memoryHeadStore } from "./headfold";
import type { Row } from "./rows";
import { assertNone, installTestDom, removeTestDom, teardownOnce } from "./testdom";
import { turn, until as waitUntil } from "./testwait";

const now = 1000;
const wideWidth = 1024;
const phoneWidth = 400;
const headKey = "orrery.head.hidden";
const archivePath = "/orrery.v1.Epics/Archive";

const denHost = create(HostStatusResponseSchema, { host: "den", stats: [] });

// Stream is one WatchConversation call the app opened: the id it watches, a pane's or a session's, and the controller
// that feeds it.
interface Stream {
  id: string;
  controller: ReadableStreamDefaultController<Uint8Array> | null;
}

// fakeTransport answers the app's unary calls with an empty body, except the paths refused, which fail as an
// unavailable server does. Each WatchConversation call gets a stream the test feeds through emit, in the order opened.
function fakeTransport(refused: ReadonlySet<string>) {
  const streams: Stream[] = [];
  const fetch = async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
    const request = new Request(input, init);
    const path = new URL(request.url).pathname;
    if (refused.has(path)) {
      return new Response(JSON.stringify({ code: "unavailable", message: "queue unreachable" }), {
        status: 503,
        headers: { "content-type": "application/json" },
      });
    }
    if (!path.endsWith("/WatchConversation")) {
      return new Response("{}", { status: 200, headers: { "content-type": "application/json" } });
    }
    const watched = JSON.parse(new TextDecoder().decode(new Uint8Array(await request.arrayBuffer()).subarray(5)));
    const stream: Stream = { id: watched.pane ?? watched.id, controller: null };
    streams.push(stream);
    const body = new ReadableStream<Uint8Array>({
      start: (controller) => {
        stream.controller = controller;
      },
    });
    return new Response(body, { status: 200, headers: { "content-type": "application/connect+json" } });
  };
  return { fetch, streams };
}

type FakeTransport = ReturnType<typeof fakeTransport>;

// emit sends one message down a stream: a flag byte of 0, the payload's length, and the JSON payload.
function emit(stream: Stream, message: object): void {
  assert.ok(stream.controller !== null, "the stream is open");
  const payload = new TextEncoder().encode(JSON.stringify(message));
  const bytes = new Uint8Array(5 + payload.byteLength);
  new DataView(bytes.buffer).setUint32(1, payload.byteLength);
  bytes.set(payload, 5);
  stream.controller.enqueue(bytes);
}

// row is a pane row that has been seen, so no dwell timer runs on the cursor's row.
function row(init: Partial<Row> & Pick<Row, "key">): Row {
  return {
    putOff: false,
    tool: "",
    id: init.key,
    kind: "pane",
    label: init.key,
    project: "/work/app",
    host: "den",
    state: "working",
    summary: "",
    question: "",
    questionHash: "",
    changed: 200,
    seen: 200,
    unseen: false,
    archived: false,
    archiveKind: "none",
    archiveId: "",
    ...init,
  };
}

// makeEpic is a live epic of the widgets repository with the given slug, steered by the conversation id given.
function makeEpic(slug: string, init: MessageInitShape<typeof EpicSchema> = {}): Epic {
  return create(EpicSchema, { id: `widgets/${slug}`, repository: "widgets", slug, outcome: "", live: true, ...init });
}

// askingEpics is an epic list whose Get answers ask each epic the question each one names.
function askingEpics(...asks: [Epic, string][]): EpicsView {
  return epicsView(
    asks.map(([epic]) => epic),
    new Map(asks.map(([epic, question]) => [epic.id, create(EpicsGetResponseSchema, { epic, questions: [{ id: `Q-${epic.slug}`, text: question }] })])),
  );
}

// memoryStorage is the storage a local head store keeps its setting in, as a Map of its keys.
function storageOf(items: Map<string, string>): Pick<Storage, "getItem" | "setItem" | "removeItem"> {
  return {
    getItem: (key) => items.get(key) ?? null,
    setItem: (key, value) => {
      items.set(key, value);
    },
    removeItem: (key) => {
      items.delete(key);
    },
  };
}

interface Setup {
  rows?: Row[];
  epics?: EpicsView;
  host?: HostStatusResponse;
  width?: number;
  headStore?: HeadStore;
  refused?: string[];
}

// Harness is what a check reads: the app's container, its fake transport, and a remount that draws App again over the
// same props and store, as a reload does.
interface Harness {
  container: HTMLElement;
  transport: FakeTransport;
  remount: () => Promise<void>;
}

// withHead mounts the app over the fake transport in a fresh DOM at the width given, and runs check. The app is
// unmounted and the DOM removed when the test ends, or as soon as signal aborts if it times out first.
async function withHead(signal: AbortSignal, setup: Setup, check: (harness: Harness) => void | Promise<void>): Promise<void> {
  const window = installTestDom();
  window.innerWidth = setup.width ?? wideWidth;
  const container = document.createElement("div");
  document.body.append(container);
  const transport = fakeTransport(new Set(setup.refused ?? []));
  const clients = createClients(createTransport({ baseUrl: "https://orrery.test", fetch: transport.fetch }));
  // Under 760px the inbox is the home page and a conversation draws only once its row is opened, so at a phone's width
  // each draw then taps the cursor's row open, as the owner does. The tap opens the row into its reply box, which is left
  // again, so the list keys a check presses move the cursor rather than type into the box.
  const draw = async () => {
    await act(() => {
      render(
        <App
          rows={setup.rows ?? [row({ key: "api", label: "api" })]}
          now={now}
          clients={clients}
          epics={setup.epics}
          host={setup.host ?? denHost}
          headStore={setup.headStore}
        />,
        container,
      );
    });
    if (window.innerWidth < 760) {
      await clickOn(container, ".list .row.cur");
      await act(() => {
        if (document.activeElement instanceof HTMLElement) {
          document.activeElement.blur();
        }
      });
    }
  };
  const teardown = teardownOnce(signal, async () => {
    await act(() => {
      render(null, container);
    });
    container.remove();
    await removeTestDom(window);
  });
  try {
    await draw();
    await check({
      container,
      transport,
      remount: async () => {
        await act(() => {
          render(null, container);
        });
        await draw();
      },
    });
  } finally {
    await teardown();
  }
}

// untilTurn waits for check, stepping by turn inside act, so each round applies the renders and stream deltas it lets
// through, and no clock runs.
function untilTurn(signal: AbortSignal, check: () => boolean, what: string): Promise<void> {
  return waitUntil(signal, check, what, { step: () => act(turn) });
}

// clickOn clicks the first element that matches selector, and fails when none does.
async function clickOn(container: HTMLElement, selector: string): Promise<void> {
  const element = container.querySelector<HTMLElement>(selector);
  if (element === null) {
    assert.fail(`${selector} is drawn`);
  }
  await act(() => {
    element.click();
  });
}

// clickMenuItem opens the More menu of the cursor's head and chooses the item with the label given.
async function clickMoreItem(container: HTMLElement, label: string): Promise<void> {
  await clickOn(container, 'section[aria-label="reader"] .btn.more');
  const item = [...container.querySelectorAll<HTMLElement>('section[aria-label="reader"] .head-menu [role="menuitem"]')].find(
    (candidate) => candidate.textContent?.startsWith(label),
  );
  if (item === undefined) {
    assert.fail(`the More menu has the item ${label}`);
  }
  await act(() => {
    item.click();
  });
}

// scrollReader scrolls the cursor's reader to top, the way the owner does. happy-dom lays nothing out, so the reader's
// box is given a height and a content height, which read as a list of 2000 pixels in a 400 pixel window.
async function scrollReader(container: HTMLElement, top: number): Promise<void> {
  const reader = container.querySelector<HTMLElement>('section[aria-label="reader"] .reader');
  if (reader === null) {
    assert.fail("the cursor's reader is drawn");
  }
  Object.defineProperty(reader, "scrollHeight", { value: 2000, configurable: true });
  Object.defineProperty(reader, "clientHeight", { value: 400, configurable: true });
  await act(() => {
    reader.scrollTop = top;
    reader.dispatchEvent(new Event("scroll"));
  });
}

function shownLabel(container: HTMLElement): string | null {
  return container.querySelector('section[aria-label="reader"] .title-row .crumb.here')?.textContent ?? null;
}

// onRow is whether the cursor rests on a row, not an epic: an epic's cursor shows its steering conversation in the
// reader too, with the epic held in its card beside it.
function onRow(container: HTMLElement): boolean {
  return container.querySelector('article.held-card[data-kind="epic"]') === null;
}

// Select the named row if the reader is still showing a different entry.
async function showRow(container: HTMLElement, label: string): Promise<void> {
  if (!onRow(container) || shownLabel(container) !== label) {
    await clickOn(container, `.row[data-key="${label}"]`);
  }
  assert.ok(onRow(container));
  assert.equal(shownLabel(container), label);
}

function foldOf(container: HTMLElement): string | null {
  return container.querySelector('section[aria-label="reader"] .convo-head')?.getAttribute("data-fold") ?? null;
}

// streamOf is the stream the app opened for the id given, once it has opened one.
function streamOf(transport: FakeTransport, id: string): Stream {
  // The newest stream the app opened for the id: an epic's cursor shows its steering conversation too, so a row's stream
  // may have been opened, and closed, before the cursor reached the row.
  const stream = [...transport.streams].reverse().find((candidate) => candidate.id === id);
  assert.ok(stream !== undefined, `the stream of ${id} is open`);
  return stream;
}

// openConversation opens a row's conversation: it waits for the stream the app opened for the id, and feeds it a reset
// with the items given and the state given over a goal, and waits until the reader draws the conversation in place of its
// loading line.
async function openConversation(
  signal: AbortSignal,
  container: HTMLElement,
  transport: FakeTransport,
  id: string,
  state: Record<string, unknown> = {},
  items: object[] = [],
): Promise<void> {
  await untilTurn(signal, () => transport.streams.some((stream) => stream.id === id), `the stream of ${id}`);
  emit(streamOf(transport, id), {
    transcript: "t",
    seq: "1",
    reset: true,
    items,
    state: { goal: "Ship the rota before Friday.", ...state },
  });
  await untilTurn(
    signal,
    () =>
      container.querySelector('section[aria-label="reader"] .reader') !== null &&
      container.querySelector('section[aria-label="reader"] .reader-loading') === null,
    "the conversation drawn",
  );
}

function textOf(container: HTMLElement, selector: string): string | null {
  return container.querySelector(selector)?.textContent ?? null;
}

// headChildren are the class names of the cursor's head's children: its title row, and its band when it is drawn.
function headChildren(container: HTMLElement): string[] {
  return Array.from(container.querySelector('section[aria-label="reader"] .convo-head')?.children ?? []).map(
    (child) => child.className,
  );
}

// replyBox is the reply box of the cursor's reader, or null while none is drawn.
function replyBox(container: HTMLElement): HTMLTextAreaElement | null {
  return container.querySelector<HTMLTextAreaElement>('section[aria-label="reader"] .reply:not([hidden]) .dock-input textarea');
}

test("PhoneHead: an epic this conversation created but another steers is not asked for in the folded head, while the transcript draws its card", (t) => {
  const steered = makeEpic("rota-export", { steering: "orr-web" });
  const detail = create(EpicsGetResponseSchema, {
    epic: steered,
    questions: [{ id: "Q-rota-export", text: "Which tide table?" }],
    sessions: [{ id: "orr-api", pane: "", label: "api", call: "change_create", at: 900n, creator: true }],
  });
  const epics = epicsView([steered], new Map([[steered.id, detail]]));
  const rows = [row({ key: "api", label: "api", archiveKind: "session", archiveId: "orr-api" })];
  const created = [
    { kind: "tool", time: "100", tool: "change_create", input: "rota-export", id: "c1", epic: steered.id },
    { kind: "result", time: "100", id: "c1", text: "created", error: false },
  ];
  return withHead(t.signal, { width: phoneWidth, rows, epics }, async ({ container, transport }) => {
    await showRow(container, "api");
    await openConversation(t.signal, container, transport, "api", {}, created);
    await untilTurn(t.signal, () => container.querySelector('section[aria-label="reader"] .epic-card') !== null, "the created card");
    assert.equal(textOf(container, 'section[aria-label="reader"] .epic-card .slug'), "rota-export", "the transcript draws the created card");
    await clickMoreItem(container, "Hide the header");
    assert.equal(foldOf(container), "hidden");
    assert.deepEqual(headChildren(container), ["title-row"], "the folded head is its title row alone (round 8, D9)");
    assert.equal(
      container.querySelector('section[aria-label="reader"] .convo-head')?.textContent?.includes("asks") ?? true,
      false,
      "the folded head asks for nothing",
    );
  });
});

test("HeadTitle: the title row draws no Orrery icon or count, and opens on the project's name in the inbox's project-name class", (t) =>
  withHead(t.signal, { rows: [row({ key: "api", label: "api", state: "waiting" })] }, ({ container }) => {
    const title = 'section[aria-label="reader"] .convo-head > header.title-row';
    assertNone(container.querySelector(`${title} .mark, ${title} .mark-crumb, ${title} .needs, ${title} svg.mark`), "no icon and no count");
    const first = container.querySelector(`${title} .crumbs`)?.firstElementChild;
    assert.equal(first?.textContent, "app", "the row opens on the project's name");
    assert.equal(first?.classList.contains("project-name"), true, "the project's name carries the inbox's project-name class");
    const inboxName = container.querySelector(".dir-head .proj > .project-name");
    assert.equal(inboxName?.textContent, "app", "the inbox draws the same project's name in that class");
  }));

test("HeadTitle: the title row has no pill or state, and its crumbs are the directory in the place colour and the label", (t) =>
  withHead(t.signal, { rows: [row({ key: "api", label: "api", state: "waiting" })] }, ({ container }) => {
    const title = 'section[aria-label="reader"] .convo-head > header.title-row';
    assert.equal(textOf(container, `${title} .crumb.place`), "app");
    assert.equal(textOf(container, `${title} .crumb.here`), "api");
    assertNone(container.querySelector(`${title} .state`), "the title row draws no state");
    assertNone(container.querySelector(`${title} .pill`), "the title row draws no pill");
  }));

test("HeadTitle: a pane on another host reads its host alone, and draws no stats and no line about meters", (t) =>
  withHead(t.signal, { rows: [row({ key: "x", label: "x", host: "laptop" })] }, ({ container }) => {
    assert.equal(textOf(container, 'section[aria-label="reader"] .pane-strip-host'), "laptop");
    assertNone(container.querySelector('section[aria-label="reader"] .pane-strip .other'), "no line about meters");
    assert.equal(container.querySelectorAll('section[aria-label="reader"] .meter').length, 0);
  }));

for (const width of [phoneWidth, wideWidth]) {
  test(`HeadTitle: Archive at ${width}px leaves the list visible with no neighbouring conversation open`, (t) =>
    withHead(t.signal, { width, rows: [
      row({ key: "api", label: "api", archiveKind: "session", archiveId: "s-api" }),
      row({ key: "web", label: "web" }),
    ] }, async ({ container }) => {
      await showRow(container, "api");
      await clickMoreItem(container, "Archive");
      await untilTurn(t.signal, () => !container.querySelector('[data-key="api"]'), "archive");
      assertNone(container.querySelector('section[aria-label="reader"]:not([hidden])'));
      assert.ok(container.querySelector('.list:not([hidden]) [data-key="web"]'));
      await showRow(container, "web");
    }));
}

test("HeadTitle: a failed More Archive puts its note under the title row, with the reason and that nothing changed", (t) =>
  withHead(
    t.signal,
    { rows: [row({ key: "api", label: "api", archiveKind: "session", archiveId: "s-api" })], refused: [archivePath] },
    async ({ container }) => {
      await clickMoreItem(container, "Archive");
      await untilTurn(
        t.signal,
        () => textOf(container, 'section[aria-label="reader"] .page-note') !== null,
        "the archive note",
      );
      const note = container.querySelector('section[aria-label="reader"] .page-note');
      assert.equal(
        note?.textContent,
        "Could not archive this session: the server did not answer. Nothing changed.",
      );
      assert.equal(note?.previousElementSibling?.matches("header.title-row"), true, "the note sits under the title row");
    },
  ));

test("PhoneHead: under 760px, scrolling off the newest line folds the header to its title row, returning to the newest opens it, and More's Show the header opens it", (t) =>
  withHead(t.signal, { width: phoneWidth }, async ({ container, transport }) => {
    await openConversation(t.signal, container, transport, "api");
    await scrollReader(container, 0);
    assert.equal(foldOf(container), "reading", "a scroll off the newest line folds the header");
    assert.deepEqual(headChildren(container), ["title-row"], "the folded head is its title row alone (round 8, D9)");
    await scrollReader(container, 1600);
    assert.equal(foldOf(container), "open", "returning to the newest line opens the header");
    await scrollReader(container, 0);
    assert.equal(foldOf(container), "reading");
    await clickMoreItem(container, "Show the header");
    assert.equal(foldOf(container), "open", "More's Show the header opens it");
  }));

test("PhoneHead: Hide the header keeps it folded in another conversation and after a remount over the same storage, until More's Show the header opens it", (t) => {
  const items = new Map<string, string>();
  return withHead(
    t.signal,
    { width: phoneWidth, rows: [row({ key: "api", label: "api" }), row({ key: "web", label: "web" })], headStore: localHeadStore(storageOf(items)) },
    async ({ container, transport, remount }) => {
      await openConversation(t.signal, container, transport, "api");
      await clickMoreItem(container, "Hide the header");
      assert.equal(foldOf(container), "hidden", "More's Hide the header folds the header");
      assert.equal(items.get(headKey), "1", "the hidden setting is kept");
      await showRow(container, "web");
      assert.equal(foldOf(container), "hidden", "another conversation is folded too");
      await remount();
      await showRow(container, "api");
      assert.equal(foldOf(container), "hidden", "a remount over the same storage keeps it folded");
      await clickMoreItem(container, "Show the header");
      assert.equal(foldOf(container), "open", "More's Show the header opens the header");
      assert.equal(items.has(headKey), false, "opening clears the kept setting");
    },
  );
});

test("PhoneHead: a folded head draws no line of asks or badges, though an epic it steers asks and its agents and shells run, round 8's D9", (t) => {
  const asking = makeEpic("rota-export", { steering: "orr-api" });
  return withHead(
    t.signal,
    {
      width: phoneWidth,
      rows: [row({ key: "sess", kind: "session", label: "api", state: "waiting", archiveKind: "session", archiveId: "orr-api" })],
      epics: askingEpics([asking, "Which tide table?"]),
    },
    async ({ container, transport }) => {
      await showRow(container, "api");
      await openConversation(t.signal, container, transport, "sess", {
        background: [
          { id: "a1", type: "agent", status: "running" },
          { id: "s1", type: "shell", status: "running" },
        ],
      });
      await clickMoreItem(container, "Hide the header");
      assert.equal(foldOf(container), "hidden");
      assert.deepEqual(headChildren(container), ["title-row"], "the folded head is its title row alone");
      const head = container.querySelector('section[aria-label="reader"] .convo-head')?.textContent ?? "";
      assert.equal(head.includes("asks"), false, "it names nothing that asks: the chat and the inbox say that");
      assert.equal(head.includes("agents"), false, "and no badge of what runs");
    },
  );
});

test("PhoneHead: focusing the reply box keeps the title row, and the header's fold", (t) =>
  withHead(t.signal, { width: phoneWidth }, async ({ container, transport }) => {
    await openConversation(t.signal, container, transport, "api");
    await scrollReader(container, 0);
    assert.equal(foldOf(container), "reading");
    await act(() => replyBox(container)?.focus());
    await untilTurn(
      t.signal,
      () => {
        const box = replyBox(container);
        return box !== null && document.activeElement === box;
      },
      "the reply box focus",
    );
    assert.ok(container.querySelector('section[aria-label="reader"] > .convo-head > header.title-row') !== null, "the title row stays");
    assert.equal(foldOf(container), "reading", "focusing the reply box changes no fold");
  }));
