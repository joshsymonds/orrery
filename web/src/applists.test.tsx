import assert from "node:assert/strict";
import { test } from "node:test";

import { create, fromJson, type MessageInitShape, toJson } from "@bufbuild/protobuf";
import { render } from "preact";
import { act } from "preact/test-utils";

import { App } from "./app";
import { createClients, createTransport } from "./client";
import { at, liveEpoch } from "./fixtures/clock";
import { type EpicsView, epicsView } from "./epics";
import {
  type Design,
  DesignSchema,
  DesignsGetRequestSchema,
  type DesignsGetResponse,
  DesignsGetResponseSchema,
} from "./gen/orrery/v1/designs_pb";
import {
  type Epic,
  EpicSchema,
  type EpicsGetResponse,
  EpicsGetResponseSchema,
} from "./gen/orrery/v1/epics_pb";
import {
  type BackgroundTask,
  BackgroundTaskSchema,
  ConversationStateSchema,
  type ConversationItem,
  ConversationItemSchema,
} from "./gen/orrery/v1/orrery_pb";
import type { Address } from "./router";
import type { Row } from "./rows";
import { installTestDom, removeTestDom, teardownOnce } from "./testdom";
import { turn, until } from "./testwait";

// Each test's name carries the token WorkLists, Running or SidePanel: WorkLists is the activity lines a session's stream gives
// the conversation above its composer, Running is a running thing held open as a card (round 8, D11, section 4), which
// replaced round 6's list panels, and SidePanel is the epic's panel and the keys that shut and reopen it. A session's stream
// is a fake the test feeds, and every time is a fixture's instant, so no test reads the wall clock. Each test mounts App at a
// window width of its own.

const now = Date.parse(liveEpoch) / 1000;
const repository = "widgets-5d0c1a7";
const promptText = "a message the stream holds";
const designGetPath = "/orrery.v1.Designs/Get";

type Clients = ReturnType<typeof createClients>;

// Report is one address App reported, with the mode it named.
interface Report {
  address: Address;
  mode: string;
}

// FakeServer answers WatchConversation with a stream per followed conversation, which the test feeds through emit, and
// Designs.Get with the record its records hold for the design named. Each other unary call answers with an empty message. A
// conversation's stream is keyed by its session id, or by its pane id.
class FakeServer {
  readonly streams = new Map<string, ReadableStreamDefaultController<Uint8Array>>();

  constructor(readonly records: ReadonlyMap<string, DesignsGetResponse> = new Map()) {}

  readonly fetch = async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
    const request = new Request(input, init);
    const path = new URL(request.url).pathname;
    if (path === designGetPath) {
      const { id } = fromJson(DesignsGetRequestSchema, JSON.parse(await request.text()));
      const record = this.records.get(id) ?? create(DesignsGetResponseSchema, {});
      return new Response(JSON.stringify(toJson(DesignsGetResponseSchema, record)), {
        status: 200,
        headers: { "content-type": "application/json" },
      });
    }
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

// steererRow is the headless session s1, which steers every epic these tests name with steering s1.
function steererRow(): Row {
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

// epicOf is a live epic in the repository, steered by the session steering.
function epicOf(slug: string, steering: string): Epic {
  return create(EpicSchema, {
    id: `${repository}/${slug}`,
    repository,
    slug,
    outcome: "",
    live: true,
    steering,
  });
}

// view is the epics view of the epics, each with a detail whose summary is its slug.
function view(epics: Epic[]): EpicsView {
  const details = epics.map((epic): [string, EpicsGetResponse] => [
    epic.id,
    create(EpicsGetResponseSchema, { epic, summary: `Ship ${epic.slug}` }),
  ]);
  return epicsView(epics, new Map(details));
}

const alpha = epicOf("alpha", "s1");
const sessionAddress: Address = { view: "inbox", entry: { kind: "session", id: "s1" } };

// epicAddress is the address of an epic's page.
function epicAddress(slug: string): Address {
  return { view: "inbox", entry: { kind: "epic", id: `${repository}/${slug}`, page: { kind: "epic" } } };
}

// Setup is what a mount draws: the rows, the epics, the designs and the address App is given.
interface Setup {
  rows?: Row[];
  epics?: EpicsView;
  designs?: Design[];
  address?: Address;
}

// Mount is what a check gets: the container App draws into, the server it follows, the addresses App reported, and
// rerender, which draws App again with the setup given.
interface Mount {
  container: HTMLElement;
  server: FakeServer;
  reported: Report[];
  rerender: (setup: Setup) => Promise<void>;
}

// draw renders App over the setup, with its address reports recorded.
function draw(container: HTMLElement, clients: Clients, reported: Report[], setup: Setup): Promise<void> {
  return act(() => {
    render(
      <App
        rows={setup.rows ?? []}
        now={now}
        clients={clients}
        epics={setup.epics}
        designs={setup.designs}
        address={setup.address}
        onAddress={(address, mode) => reported.push({ address, mode })}
      />,
      container,
    );
  });
}

// withLists mounts App at width in a fresh DOM over a server holding records, and runs check with the mount. App is
// unmounted and the DOM removed when the test ends, or as soon as signal aborts first.
async function withLists(
  signal: AbortSignal,
  width: number,
  setup: Setup,
  check: (mount: Mount) => void | Promise<void>,
  records: ReadonlyMap<string, DesignsGetResponse> = new Map(),
): Promise<void> {
  const window = installTestDom();
  window.innerWidth = width;
  const container = document.createElement("div");
  document.body.append(container);
  const server = new FakeServer(records);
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
    await check({ container, server, reported, rerender: (next) => draw(container, server.clients, reported, next) });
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

// epicLink is the epic's work link in the title row, or null when none is drawn.
function epicLink(container: HTMLElement, slug: string): HTMLElement | null {
  return container.querySelector<HTMLElement>(`.title-row .wlink[title="Open ${slug}"]`);
}

// runningCardOf is the held card of a running thing, or null when none is drawn.
function runningCardOf(container: HTMLElement): HTMLElement | null {
  return container.querySelector<HTMLElement>('article.held-card[data-kind="running"]:not([data-move="leave"])');
}

// epicPanelOf is the epic's held card, or null when it is not drawn.
function epicPanelOf(container: HTMLElement): HTMLElement | null {
  return container.querySelector<HTMLElement>('article.held-card[data-kind="epic"]:not([data-move="leave"])');
}

// lastReport is the address App reported last, with the mode it named.
function lastReport(reported: Report[]): Report {
  const report = reported.at(-1);
  assert.ok(report !== undefined, "App reported no address");
  return report;
}

// settleLines waits until the conversation draws the three activity lines the stream's background gives.
function settleLines(signal: AbortSignal, container: HTMLElement): Promise<void> {
  return settle(signal, () => activityLines(container).length === 3, "the three activity lines");
}

test("WorkLists: a session's agents and running shells come from its stream as one activity line each, with no ended task", (t) =>
  withLists(t.signal, 1600, { rows: [steererRow()] }, async ({ container, server }) => {
    await feed(t.signal, server, "s1", background);
    await settleLines(t.signal, container);
    assert.deepEqual(linesWho(container), ["Explore", "agent", "shell"], "the agents' lines come first, then the shell's");
    assert.equal(lineOf(container, "s1").querySelector("code.what")?.textContent, "Watch the build", "a shell's what is machine text");
    assert.equal(lineOf(container, "a1").querySelector("code.what"), null, "an agent's what is words");
  }));

test("WorkLists: a pane's conversation draws no activity line, though its stream holds running tasks", (t) =>
  withLists(t.signal, 1600, { rows: [row({ key: "pane:box:%3", id: "%3", kind: "pane" })] }, async ({ container, server }) => {
    await feed(t.signal, server, "%3", background);
    await settle(t.signal, () => container.textContent?.includes(promptText) === true, "the pane's stream arrives");
    assert.equal(activityLines(container).length, 0, "a pane draws no activity line");
  }));

test("Running: a press on an activity line holds its thing open as a card, its head, its pill and only its line lit", (t) =>
  withLists(t.signal, 1600, { rows: [steererRow()] }, async ({ container, server }) => {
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
  withLists(t.signal, 1600, { rows: [steererRow()] }, async ({ container, server }) => {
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

test("Running: the held thing is a row under its conversation in the tree, the neck into its card", (t) =>
  withLists(t.signal, 1600, { rows: [steererRow()] }, async ({ container, server }) => {
    await feed(t.signal, server, "s1", background);
    await settleLines(t.signal, container);
    await press(lineOf(container, "s1"));
    const tab = container.querySelector('.convo-block[data-held="tab"]');
    assert.ok(tab !== null, "the conversation's block is the tab");
    const rows = [...(tab?.querySelectorAll(".steers > .row.run") ?? [])].map((item) => item.getAttribute("data-key"));
    assert.deepEqual(rows, ["running:a1", "running:a2", "running:s1"], "what runs for it is a row each under its row");
    assert.equal(tab?.querySelector('.row.run[data-held="open"]')?.getAttribute("data-key"), "running:s1");
  }));

test("Running: a press on the lit line folds the card back, and the address stays the session's own", (t) =>
  withLists(t.signal, 1600, { rows: [steererRow()], address: sessionAddress }, async ({ container, server, reported }) => {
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

test("Running: Fold back folds the card back, and a row in the tree opens it again", (t) =>
  withLists(t.signal, 1600, { rows: [steererRow()] }, async ({ container, server }) => {
    await feed(t.signal, server, "s1", background);
    await settleLines(t.signal, container);
    await press(lineOf(container, "a2"));
    const fold = container.querySelector<HTMLElement>('article.held-card button[aria-label="Fold back"]');
    assert.ok(fold !== null, "the card has its Fold back");
    await press(fold);
    assert.equal(runningCardOf(container), null);
    await press(lineOf(container, "a1"));
    const row = container.querySelector<HTMLElement>('.steers > .row.run[data-key="running:a2"]');
    assert.ok(row !== null, "the tab draws the other running thing's row");
    await press(row);
    assert.equal(runningCardOf(container)?.querySelector(".held-title")?.textContent, "agent · Check the holds");
  }));

test("Running: ] folds an open card back, and with none open reopens the running thing it held", (t) =>
  withLists(t.signal, 1600, { rows: [steererRow()] }, async ({ container, server }) => {
    await feed(t.signal, server, "s1", background);
    await settleLines(t.signal, container);
    await press(lineOf(container, "a1"));
    await pressKey("]");
    assert.equal(runningCardOf(container), null, "] folds the card back");
    await pressKey("]");
    assert.equal(runningCardOf(container)?.querySelector(".held-title")?.textContent, "Explore · Map the rota", "] reopens it");
  }));

test("Running: when the thing ends its card goes, and so does its line", (t) =>
  withLists(t.signal, 1600, { rows: [steererRow()] }, async ({ container, server }) => {
    await feed(t.signal, server, "s1", background);
    await settleLines(t.signal, container);
    await press(lineOf(container, "a1"));
    assert.ok(runningCardOf(container) !== null);
    const ended = background.map((item) => (item.id === "a1" ? { ...item, status: "done", ended: at("@14:45:00") } : item));
    server.send("s1", delta(ended));
    await settle(t.signal, () => activityLines(container).length === 2, "the ended agent's line goes");
    assert.equal(runningCardOf(container), null, "the card of a thing that ended goes with its line");
  }));

test("Running: a design's step is the first line, a scout named from its record, and its card's brief is the step's subject", (t) => {
  const design = create(DesignSchema, { id: "orrery-0668c87/tide-alerts", title: "Tide alerts", conversation: "s1", created: 10n });
  const record = create(DesignsGetResponseSchema, {
    stage: {
      steps: [{ step: "st1", kind: "research", subject: "How is a table published, and what identifies one?\nRead tables/", status: "running" }],
    },
  });
  const step = task({
    id: "st1",
    description: "How is a table published, and what identifies one?",
    type: "step",
    status: "running",
    started: at("@14:39:00"),
    design: { design: design.id },
  });
  return withLists(
    t.signal,
    1600,
    { rows: [steererRow()], designs: [design] },
    async ({ container, server }) => {
      await feed(t.signal, server, "s1", [step, ...background]);
      await settle(t.signal, () => linesWho(container)[0] === "scout", "the step's line, named from its record");
      assert.equal(activityLines(container)[0].getAttribute("data-key"), "st1", "the design's step comes first");
      await press(lineOf(container, "st1"));
      const card = runningCardOf(container);
      assert.equal(card?.querySelector(".held-title")?.textContent, "scout · How is a table published, and what identifies one?");
      assert.match(card?.querySelector(".running-brief")?.textContent ?? "", /Read tables\//, "the brief is the whole subject");
      assert.match(
        card?.querySelector('[aria-label="what it is for"] .inote')?.textContent ?? "",
        /^Started by the design tide-alerts at \d\d:\d\d\.$/,
      );
      const stepRow = container.querySelector('.design-well .row.run[data-key="running:st1"]');
      assert.equal(stepRow?.getAttribute("data-held"), "open", "the step's row in its design's block is the neck");
    },
    new Map([[design.id, record]]),
  );
});

test("Running: an epic's row while a running card is held switches the card to the epic, and the line switches back", (t) =>
  withLists(t.signal, 1600, { rows: [steererRow()], epics: view([alpha]), address: epicAddress("alpha") }, async ({ container, server, reported }) => {
    await feed(t.signal, server, "s1", background);
    await settleLines(t.signal, container);
    await press(lineOf(container, "a1"));
    assert.equal(epicPanelOf(container), null, "the epic's card is folded back while the running thing is held");
    assert.ok(runningCardOf(container) !== null);
    assert.equal(epicLink(container, "alpha"), null, "while a card is held the conversation's title names no work (D10)");
    const row = container.querySelector<HTMLElement>(`.row.epic[data-key="epic:${repository}/alpha"]`);
    assert.ok(row !== null, "the tree draws alpha's row");
    await press(row);
    assert.equal(runningCardOf(container), null, "the running card is folded back for the epic");
    assert.ok(epicPanelOf(container) !== null, "the epic's card is held");
    assert.deepEqual(lastReport(reported), { address: epicAddress("alpha"), mode: "push" });
    await press(lineOf(container, "a1"));
    assert.equal(epicPanelOf(container), null, "the epic's card is folded back for the running thing");
    assert.ok(runningCardOf(container) !== null, "the running card is held again");
  }));

test("SidePanel: ] with the epic panel open shuts it, and with none open reopens the epic it held", (t) =>
  withLists(t.signal, 1600, { rows: [steererRow()], epics: view([alpha]), address: epicAddress("alpha") }, async ({ container, reported }) => {
    assert.ok(epicPanelOf(container) !== null, "the epic panel is open before the key");
    await pressKey("]");
    assert.ok(epicPanelOf(container) === null, "] shuts the epic panel");
    assert.deepEqual(lastReport(reported), { address: sessionAddress, mode: "push" });
    await pressKey("]");
    assert.ok(epicPanelOf(container) !== null, "] reopens the epic panel it held");
    assert.deepEqual(lastReport(reported), { address: epicAddress("alpha"), mode: "push" });
  }));

test("SidePanel: ] reopens an epic shut by Close when no conversation steers it", (t) => {
  const unsteered = epicOf("beta", "");
  return withLists(t.signal, 1600, { rows: [], epics: view([unsteered]), address: epicAddress("beta") }, async ({ container }) => {
    assert.ok(epicPanelOf(container) !== null, "the epic opens beside the no-conversation middle");
    const close = container.querySelector<HTMLElement>('article.held-card button[aria-label="Fold back"]');
    assert.ok(close !== null, "the card has its Fold back");
    await press(close);
    assert.ok(epicPanelOf(container) === null, "Fold back shuts the card");
    await pressKey("]");
    assert.ok(epicPanelOf(container) !== null, "] reopens the epic it held");
  });
});

// assertNoListPanel checks that no round 6 list panel or its sheet is drawn: a running thing opens as a held card (D11).
function assertNoListPanel(container: HTMLElement): void {
  assert.equal(container.querySelector("aside.rpanel .plist"), null, "no list panel is drawn");
  assert.equal(container.querySelector('aside.rpanel[aria-label="Sub-agents"]'), null);
}
