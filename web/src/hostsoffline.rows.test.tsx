import assert from "node:assert/strict";
import { test } from "node:test";

import { create } from "@bufbuild/protobuf";
import { render } from "preact";
import { act } from "preact/test-utils";

import { ProjectTreeApp } from "./testprojecttree";
import { createClients, createTransport } from "./client";
import { type EpicsView, epicsView } from "./epics";
import { type Epic, EpicSchema, type EpicStep, EpicStepSchema, EpicsGetResponseSchema } from "./gen/orrery/v1/epics_pb";
import {
  type HeadlessSession,
  HeadlessSessionSchema,
  HostEntrySchema,
  type HostStatusResponse,
  HostStatusResponseSchema,
  type Pane,
  PaneSchema,
} from "./gen/orrery/v1/orrery_pb";
import { type Row, rowsFrom } from "./rows";
import { assertNone, installTestDom, removeTestDom } from "./testdom";

// Each test's name carries the token HostsOffline rows. The rows are drawn by the App on a fake clock: now is that clock in
// unix seconds, and a test moves it by drawing the App again at a later now, so no test reads the wall clock or runs a timer.
const now = 1_790_000_000;

// serving is the host this server runs on, which answers and was heard now. den is the host the rows run on, which the
// server lists as answering and which was last heard some seconds before now.
const serving = "halyard";
const den = "den";

// threeMinutesOffline is what an offline row on den says when den was last heard three minutes before now.
const threeMinutesOffline = "offline · last heard 3 min ago";

// status is the host status the App reads, with den heard heardAgo seconds before now.
function status(heardAgo: number): HostStatusResponse {
  return create(HostStatusResponseSchema, {
    host: serving,
    stats: [],
    hosts: [
      create(HostEntrySchema, { name: serving, reachable: true, heard: BigInt(now) }),
      create(HostEntrySchema, { name: den, reachable: true, heard: BigInt(now - heardAgo) }),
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

// headless is an invented working headless session on den.
function headless(id: string): HeadlessSession {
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

// runningStep is an invented running step of the epic, on den.
function runningStep(): EpicStep {
  return create(EpicStepSchema, {
    id: "lamp",
    purpose: "lamp",
    host: den,
    agent: "builder",
    end: "",
    doing: "lamp is under way",
    started: BigInt(now - 120),
    stageStarted: BigInt(now - 60),
  });
}

// beacon is an invented live epic on den, under /srv/den/app, whose running step is runningStep.
function beacon(): Epic {
  return create(EpicSchema, {
    id: "harbour/beacon",
    repository: "harbour",
    slug: "beacon",
    source: "orreryd",
    live: true,
    phaseAt: BigInt(now - 600),
    host: den,
    path: "/srv/den/app",
    runningSteps: [runningStep()],
  });
}

// epicsOf is the epics view of one live epic, with its detail's steps the epic's running steps.
function epicsOf(epic: Epic): EpicsView {
  return epicsView([epic], new Map([[epic.id, create(EpicsGetResponseSchema, { epic, steps: epic.runningSteps })]]));
}

// clients is the transport the App talks through: each unary call answers an empty message, and a conversation stream stays
// open with no message.
function clients(): ReturnType<typeof createClients> {
  const fetch = async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
    const path = new URL(new Request(input, init).url).pathname;
    if (path.endsWith("/WatchConversation")) {
      return new Response(new ReadableStream<Uint8Array>(), {
        status: 200,
        headers: { "content-type": "application/connect+json" },
      });
    }
    return new Response("{}", { status: 200, headers: { "content-type": "application/json" } });
  };
  return createClients(createTransport({ baseUrl: "https://orrery.test", fetch }));
}

// drawn mounts the App at a desk width over the rows and the epics, with den heard heardAgo seconds before now, in a fresh
// DOM, and runs check. check may redraw the App at a later clock with redraw. The App is unmounted and the DOM removed when
// the check ends, or fails.
async function drawn(
  drawing: { rows: Row[]; epics: EpicsView; heardAgo: number },
  check: (container: HTMLElement, redraw: (at: number) => Promise<void>) => Promise<void> | void,
): Promise<void> {
  const window = installTestDom();
  window.innerWidth = 1024;
  const container = document.createElement("div");
  document.body.append(container);
  const transport = clients();
  const host = status(drawing.heardAgo);
  const draw = async (at: number) => {
    await act(() => {
      render(<ProjectTreeApp rows={drawing.rows} now={at} clients={transport} host={host} epics={drawing.epics} />, container);
    });
  };
  try {
    await draw(now);
    await check(container, draw);
  } finally {
    await act(() => {
      render(null, container);
    });
    container.remove();
    await removeTestDom(window);
  }
}

// one returns the first element under root that matches selector, which root must hold.
function one(root: ParentNode, selector: string): HTMLElement {
  const found = root.querySelector<HTMLElement>(selector);
  assert.ok(found !== null, `no element matches ${selector}`);
  return found;
}

// wordsOf is the words an offline row, an epic or a step draws under root, which root must hold: its .unreach text.
function wordsOf(root: ParentNode, selector: string): string {
  return one(one(root, selector), ".unreach").textContent ?? "";
}

// glyphOf is the state the glyph under the row at selector draws, which the row must hold.
function glyphOf(root: ParentNode, selector: string): string | null {
  return one(one(root, selector), ".glyph").getAttribute("data-state");
}

// the four rows the tests read: the pane, the headless session, the epic and the epic's step, each by its selector.
const paneRow = '[data-key="pane:den:%5"]';
const sessionRow = '[data-key="session:s-1"]';
const epicRow = ".row.epic";
const stepRow = ".row.step";

// inboxRows are the pane and the headless session on den, as the list answers give them.
function inboxRows(): Row[] {
  return rowsFrom([pane("%5")], [], [headless("s-1")]);
}

test("HostsOffline rows: a pane, a headless session, an epic and a step on a host heard 3 min ago draw offline · last heard 3 min ago", () => {
  const epic = beacon();
  return drawn({ rows: inboxRows(), epics: epicsOf(epic), heardAgo: 180 }, (container) => {
    assert.equal(glyphOf(container, paneRow), "unreachable", "the pane draws the dashed glyph");
    assert.equal(wordsOf(container, paneRow), threeMinutesOffline, "the pane says when its host was last heard");
    assert.equal(wordsOf(container, sessionRow), threeMinutesOffline, "the headless session says when its host was last heard");
    assert.equal(glyphOf(container, epicRow), "unreachable", "the epic draws the dashed glyph");
    assert.equal(wordsOf(container, epicRow), threeMinutesOffline, "the epic says when its host was last heard");
    assert.equal(glyphOf(container, stepRow), "unreachable", "the step draws the dashed glyph");
    assert.equal(wordsOf(container, stepRow), threeMinutesOffline, "the step says when its host was last heard");
  });
});

test("HostsOffline rows: a host heard 30 s ago draws its rows live, and they turn offline when the clock is 40 s on", () => {
  const epic = beacon();
  return drawn({ rows: inboxRows(), epics: epicsOf(epic), heardAgo: 30 }, async (container, redraw) => {
    assertNone(container.querySelector(".unreach"), "a host heard 30 s ago draws no offline words");
    assertNone(container.querySelector('[data-state="unreachable"]'), "no row on a host heard 30 s ago draws the dashed glyph");
    assert.equal(glyphOf(container, paneRow), "working", "the pane draws its own state");
    assert.equal(glyphOf(container, sessionRow), "working", "the headless session draws its own state");

    await redraw(now + 40);
    const later = "offline · last heard 1 min ago";
    assert.equal(glyphOf(container, paneRow), "unreachable", "the pane turns offline once its host is 70 s unheard");
    assert.equal(wordsOf(container, paneRow), later, "the pane says when its host was last heard");
    assert.equal(wordsOf(container, sessionRow), later, "the headless session says when its host was last heard");
    assert.equal(wordsOf(container, epicRow), later, "the epic says when its host was last heard");
    assert.equal(wordsOf(container, stepRow), later, "the step says when its host was last heard");
  });
});

test("HostsOffline rows: the conversation head of an offline pane says so, and its band says when the host was last heard", () =>
  drawn({ rows: rowsFrom([pane("%5")], []), epics: epicsView([], new Map()), heardAgo: 180 }, (container) => {
    const head = one(container, 'section[aria-label="reader"] .convo-head');
    assert.equal(one(head, ".title-row .state").textContent, "offline", "the title row says offline");
    assert.equal(one(head, ".title-row .glyph").getAttribute("data-state"), "unreachable", "the title row draws the dashed glyph");
    assert.equal(one(head, ".machine-band .heard.offline").textContent, threeMinutesOffline, "the band says when the host was last heard");
  }));
