import assert from "node:assert/strict";
import { test } from "node:test";

import { create, type MessageInitShape, toJson } from "@bufbuild/protobuf";
import { render } from "preact";
import { act } from "preact/test-utils";

import { App } from "./app";
import { createClients, createTransport } from "./client";
import { at, liveEpoch } from "./fixtures/clock";
import {
  type BackgroundTask,
  BackgroundTaskSchema,
  ConversationStateSchema,
  type ConversationItem,
  ConversationItemSchema,
} from "./gen/orrery/v1/orrery_pb";
import type { Address } from "./router";
import type { Row } from "./rows";
import { assertNone, installTestDom, removeTestDom, teardownOnce } from "./testdom";
import { turn, until } from "./testwait";

// Each test's name carries the token WorkLists or Running: WorkLists is the activity lines a session's stream gives the
// conversation above its composer, and Running is a running thing held open as a card (round 8, D11, section 4), which
// replaced round 6's list panels. A session's stream is a fake the test feeds, and every time is a fixture's instant, so no
// test reads the wall clock.

const now = Date.parse(liveEpoch) / 1000;
const promptText = "a message the stream holds";

type Clients = ReturnType<typeof createClients>;

// Report is one address App reported, with the mode it named.
interface Report {
  address: Address;
  mode: string;
}

// FakeServer answers WatchConversation with a stream per followed conversation, which the test feeds through send, and each
// unary call with an empty message. A conversation's stream is keyed by its session id, or by its pane id.
class FakeServer {
  readonly streams = new Map<string, ReadableStreamDefaultController<Uint8Array>>();

  readonly fetch = async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
    const request = new Request(input, init);
    const path = new URL(request.url).pathname;
    if (!path.endsWith("/WatchConversation")) {
      return new Response("{}", { status: 200, headers: { "content-type": "application/json" } });
    }
    const body = JSON.parse((await request.text()).slice(5)) as { id?: string; pane?: string };
    const id = body.id ?? body.pane ?? "";
    const stream = new ReadableStream<Uint8Array>({
      start: (controller) => {
        this.streams.set(id, controller);
      },
    });
    return new Response(stream, { status: 200, headers: { "content-type": "application/connect+json" } });
  };

  readonly clients: Clients = createClients(createTransport({ baseUrl: "https://orrery.test", fetch: this.fetch }));

  send(id: string, message: object): void {
    const controller = this.streams.get(id);
    assert.ok(controller !== undefined, `no stream follows ${id}`);
    controller.enqueue(envelope(message));
  }
}

// envelope frames a stream message as Connect's JSON streaming frames it: a flag of 0, the payload's length, the payload.
function envelope(message: object): Uint8Array {
  const payload = new TextEncoder().encode(JSON.stringify(message));
  const bytes = new Uint8Array(5 + payload.byteLength);
  bytes[0] = 0;
  new DataView(bytes.buffer).setUint32(1, payload.byteLength);
  bytes.set(payload, 5);
  return bytes;
}

// delta is a WatchConversation message that holds one prompt, which the reader draws as text, any further items given,
// and the background tasks the session reports. The server sends the whole background list with each state it sends.
function delta(background: BackgroundTask[], more: ConversationItem[] = []): object {
  const prompt: ConversationItem = create(ConversationItemSchema, { kind: "prompt", text: promptText });
  const state = create(ConversationStateSchema, { background });
  return {
    transcript: "s1.jsonl",
    seq: "1",
    reset: true,
    items: [prompt, ...more].map((item) => toJson(ConversationItemSchema, item)),
    state: toJson(ConversationStateSchema, state),
  };
}

// task is a background task the session reports, its fields given as the server gives them.
function task(init: MessageInitShape<typeof BackgroundTaskSchema>): BackgroundTask {
  return create(BackgroundTaskSchema, init);
}

// background holds two running agents, one ended agent, one running shell and one failed shell.
const background: BackgroundTask[] = [
  task({
    id: "a1",
    toolUseId: "toolu-a1",
    description: "Map the rota",
    type: "agent",
    subagentType: "Explore",
    status: "running",
    activity: "Read internal/rota/keeper.go",
    started: at("@14:37:58"),
  }),
  task({
    id: "a2",
    description: "Check the holds",
    type: "agent",
    status: "running",
    activity: "Running the tests",
    started: at("@14:40:30"),
  }),
  task({ id: "a3", description: "Old scan", type: "agent", status: "done", started: at("@14:30:00"), ended: at("@14:31:00") }),
  task({
    id: "s1",
    description: "Watch the build",
    type: "shell",
    status: "running",
    activity: "tail -f build.log",
    started: at("@14:37:58"),
  }),
  task({ id: "s2", description: "Dead server", type: "shell", status: "failed", started: at("@14:30:00"), ended: at("@14:31:00") }),
];

// agentCall is the Agent call that started the first agent, as the transcript holds it: its input is the prompt it was given.
const agentCall: ConversationItem = create(ConversationItemSchema, {
  kind: "tool",
  tool: "Agent",
  id: "toolu-a1",
  input: "Find every caller of `keeperFor` in `internal/` and say which pass a week and which a day.",
});

// row is a row as the list holds it, with the fields the tests do not set at their defaults.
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

// sessionRow is the headless session s1.
function sessionRow(): Row {
  return row({
    key: "session:s1",
    id: "s1",
    kind: "session",
    host: "",
    label: "auth work",
    project: "/work/api",
    archiveId: "s1",
    archiveKind: "session",
  });
}

const sessionAddress: Address = { view: "inbox", entry: { kind: "session", id: "s1" } };

// Setup is what a mount draws: the rows and the address App is given.
interface Setup {
  rows?: Row[];
  address?: Address;
}

// Mount is what a check gets: the container App draws into, the server it follows and the addresses App reported.
interface Mount {
  container: HTMLElement;
  server: FakeServer;
  reported: Report[];
}

// draw renders App over the setup, with its address reports recorded.
function draw(container: HTMLElement, clients: Clients, reported: Report[], setup: Setup): Promise<void> {
  return act(() => {
    render(
      <App
        rows={setup.rows ?? []}
        now={now}
        clients={clients}
        address={setup.address}
        onAddress={(address, mode) => reported.push({ address, mode })}
      />,
      container,
    );
  });
}

// withLists mounts App at width in a fresh DOM over a fake server, and runs check with the mount. App is
// unmounted and the DOM removed when the test ends, or as soon as signal aborts first.
async function withLists(
  signal: AbortSignal,
  width: number,
  setup: Setup,
  check: (mount: Mount) => void | Promise<void>,
): Promise<void> {
  const window = installTestDom();
  window.innerWidth = width;
  const container = document.createElement("div");
  document.body.append(container);
  const server = new FakeServer();
  const reported: Report[] = [];
  const teardown = teardownOnce(signal, async () => {
    await act(() => {
      render(null, container);
    });
    container.remove();
    await removeTestDom(window);
  });
  try {
    await draw(container, server.clients, reported, setup);
    await check({ container, server, reported });
  } finally {
    await teardown();
  }
}

// settle waits until check holds, each round inside act, so the renders a message causes are applied before the next check.
function settle(signal: AbortSignal, check: () => boolean, what: string): Promise<void> {
  return until(signal, check, what, { step: () => act(turn) });
}

// feed sends the session's stream the delta with the background tasks and any further items, once the stream is open.
async function feed(
  signal: AbortSignal,
  server: FakeServer,
  id: string,
  tasks: BackgroundTask[],
  more: ConversationItem[] = [],
): Promise<void> {
  await settle(signal, () => server.streams.has(id), `the stream that follows ${id}`);
  server.send(id, delta(tasks, more));
}

// press clicks an element and lets Preact draw what the click changed.
async function press(element: HTMLElement): Promise<void> {
  await act(() => {
    element.dispatchEvent(new Event("click"));
  });
}

// pressKey sends one keydown to the document, as a key press does.
async function pressKey(key: string): Promise<void> {
  await act(() => {
    document.dispatchEvent(new KeyboardEvent("keydown", { key, bubbles: true }));
  });
}

// activityLines are the lines the conversation's activity draws above its composer, in order.
function activityLines(container: HTMLElement): HTMLElement[] {
  return [...container.querySelectorAll<HTMLElement>('[aria-label="running now"] .activity-line')];
}

// linesWho is the name each activity line gives, in order.
function linesWho(container: HTMLElement): string[] {
  return activityLines(container).map((line) => line.querySelector(".who")?.textContent ?? "");
}

// lineOf is the activity line of the running thing with the key, which must be drawn.
function lineOf(container: HTMLElement, key: string): HTMLElement {
  const line = activityLines(container).find((candidate) => candidate.getAttribute("data-key") === key);
  assert.ok(line !== undefined, `no activity line of ${key}`);
  return line;
}

// runningCardOf is the held card of a running thing, or null when none is drawn.
function runningCardOf(container: HTMLElement): HTMLElement | null {
  return container.querySelector<HTMLElement>('article.held-card:not([data-move="leave"])');
}

// settleLines waits until the conversation draws the three activity lines the stream's background gives.
function settleLines(signal: AbortSignal, container: HTMLElement): Promise<void> {
  return settle(signal, () => activityLines(container).length === 3, "the three activity lines");
}

test("WorkLists: a session's agents and running shells come from its stream as one activity line each, with no ended task", (t) =>
  withLists(t.signal, 1600, { rows: [sessionRow()] }, async ({ container, server }) => {
    await feed(t.signal, server, "s1", background);
    await settleLines(t.signal, container);
    assert.deepEqual(linesWho(container), ["Explore", "agent", "shell"], "the agents' lines come first, then the shell's");
    assert.equal(lineOf(container, "s1").querySelector("code.what")?.textContent, "Watch the build", "a shell's what is machine text");
    assertNone(lineOf(container, "a1").querySelector("code.what"), "an agent's what is words");
  }));

test("WorkLists: a pane's conversation draws its running tasks as activity lines, as a session's does", (t) =>
  withLists(t.signal, 1600, { rows: [row({ key: "pane:box:%3", id: "%3", kind: "pane" })] }, async ({ container, server }) => {
    await feed(t.signal, server, "%3", background);
    await settleLines(t.signal, container);
    assert.deepEqual(linesWho(container), ["Explore", "agent", "shell"], "the pane's agents and shell are its lines, as a session's are");
  }));

test("Running: a press on an activity line holds its thing open as a card, its head, its pill and only its line lit", (t) =>
  withLists(t.signal, 1600, { rows: [sessionRow()] }, async ({ container, server }) => {
    await feed(t.signal, server, "s1", background);
    await settleLines(t.signal, container);
    assert.equal(runningCardOf(container), null, "no card before the press");
    await press(lineOf(container, "a1"));
    const card = runningCardOf(container);
    assert.ok(card !== null, "the running thing is held as a card");
    assert.equal(card.querySelector(".held-kind")?.textContent, "running");
    assert.ok(card.querySelector('.held-mark .glyph[data-state="working"]') !== null, "the head leads with the working glyph");
    assert.equal(card.querySelector(".held-title")?.textContent, "Explore · Map the rota");
    // The pill that says it runs is on the head's second line, the pills every held thing's head draws (recordTitle).
    const pill = card.querySelector(".held-pills .pill");
    assert.match(pill?.textContent ?? "", /^running · \d+:\d\d$/);
    assert.equal(pill?.getAttribute("data-tone"), "live", "the running pill is not in the live tone");
    assert.ok(card.querySelector('[aria-label="what it is for"]') !== null);
    assert.equal(
      card.querySelector('[aria-label="what it is doing"] .line .in')?.textContent,
      "internal/rota/keeper.go",
      "what it is doing is its last report as a tool line",
    );
    assert.deepEqual(
      activityLines(container).map((line) => line.classList.contains("on")),
      [true, false, false],
      "only the opened line is lit",
    );
    assertNoListPanel(container);
  }));

test("Running: the card's brief is the Agent call that started it, read from the transcript by its tool use id", (t) =>
  withLists(t.signal, 1600, { rows: [sessionRow()] }, async ({ container, server }) => {
    await feed(t.signal, server, "s1", background, [agentCall]);
    await settleLines(t.signal, container);
    await press(lineOf(container, "a1"));
    const brief = runningCardOf(container)?.querySelector(".running-brief");
    assert.match(brief?.textContent ?? "", /^Find every caller of keeperFor in internal\/ and say which pass a week/);
    assert.ok(brief?.querySelector("code") !== null, "the brief is drawn as Markdown");
    assert.match(
      runningCardOf(container)?.querySelector('[aria-label="what it is for"] .inote')?.textContent ?? "",
      /^Started by this conversation's turn at \d\d:\d\d\.$/,
    );
  }));

test("Running: holding a running card leaves the inbox conversation-only", (t) =>
  withLists(t.signal, 1600, { rows: [sessionRow()] }, async ({ container, server }) => {
    await feed(t.signal, server, "s1", background);
    await settleLines(t.signal, container);
    await press(lineOf(container, "s1"));
    assert.ok(runningCardOf(container));
    assertNone(container.querySelector(".inbox .row.run"));
  }));

test("Running: a press on the lit line folds the card back, and the address stays the session's own", (t) =>
  withLists(t.signal, 1600, { rows: [sessionRow()], address: sessionAddress }, async ({ container, server, reported }) => {
    await feed(t.signal, server, "s1", background);
    await settleLines(t.signal, container);
    const before = reported.length;
    await press(lineOf(container, "a1"));
    assert.ok(runningCardOf(container) !== null);
    assert.deepEqual(
      reported.slice(before).map((report) => report.address),
      [],
      "a running card has no address of its own: the session's stays",
    );
    await press(lineOf(container, "a1"));
    assert.equal(runningCardOf(container), null, "the card is folded back");
    assert.equal(lineOf(container, "a1").classList.contains("on"), false);
    assert.deepEqual(reported.slice(before).map((report) => report.address), []);
  }));

test("Running: Fold back closes the card and the activity line opens it again", (t) =>
  withLists(t.signal, 1600, { rows: [sessionRow()] }, async ({ container, server }) => {
    await feed(t.signal, server, "s1", background);
    await settleLines(t.signal, container);
    await press(lineOf(container, "a2"));
    const fold = container.querySelector<HTMLElement>('article.held-card button[aria-label="Fold back"]');
    assert.ok(fold !== null, "the card has its Fold back");
    await press(fold);
    assert.equal(runningCardOf(container), null);
    await press(lineOf(container, "a1"));
    await press(lineOf(container, "a2"));
    assert.equal(runningCardOf(container)?.querySelector(".held-title")?.textContent, "agent · Check the holds");
  }));

test("Running: Fold back and the line toggle the running card, while ] has no effect", (t) =>
  withLists(t.signal, 1600, { rows: [sessionRow()] }, async ({ container, server }) => {
    await feed(t.signal, server, "s1", background);
    await settleLines(t.signal, container);
    await press(lineOf(container, "a1"));
    await pressKey("]");
    const fold = runningCardOf(container)?.querySelector<HTMLElement>("button.fold-back");
    assert.ok(fold);
    await press(fold);
    assert.ok(runningCardOf(container) === null);
    await pressKey("]");
    assert.ok(runningCardOf(container) === null);
    await press(lineOf(container, "a1"));
    assert.equal(runningCardOf(container)?.querySelector(".held-title")?.textContent, "Explore · Map the rota");
  }));

test("Running: when the thing ends its card goes, and so does its line", (t) =>
  withLists(t.signal, 1600, { rows: [sessionRow()] }, async ({ container, server }) => {
    await feed(t.signal, server, "s1", background);
    await settleLines(t.signal, container);
    await press(lineOf(container, "a1"));
    assert.ok(runningCardOf(container) !== null);
    const ended = background.map((item) => (item.id === "a1" ? { ...item, status: "done", ended: at("@14:45:00") } : item));
    server.send("s1", delta(ended));
    await settle(t.signal, () => activityLines(container).length === 2, "the ended agent's line goes");
    assert.equal(runningCardOf(container), null, "the card of a thing that ended goes with its line");
  }));

// assertNoListPanel checks that no round 6 list panel or its sheet is drawn: a running thing opens as a held card (D11).
function assertNoListPanel(container: HTMLElement): void {
  assertNone(container.querySelector("aside.rpanel .plist"), "no list panel is drawn");
  assertNone(container.querySelector('aside.rpanel[aria-label="Sub-agents"]'));
}
