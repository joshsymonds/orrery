import assert from "node:assert/strict";
import { test, type TestContext } from "node:test";

import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { createRouterTransport } from "@connectrpc/connect";
import { act } from "preact/test-utils";

import { createClients } from "./client";
import { fixture } from "./desktop/fixture";
import { newTab } from "./desktop/tabs";
import { Inbox } from "./gen/orrery/v1/inbox_pb";
import {
  Control,
  Events,
  Host,
  ListHeadlessResponseSchema,
  Panes,
  Presence,
  Sessions,
  SessionsWatchConversationResponseSchema,
  type WatchResponse,
  WatchResponseSchema,
} from "./gen/orrery/v1/orrery_pb";
import { start } from "./main";
import type { SeenWindow } from "./seen";
import { mockTimers } from "./testclock";
import { installTestDom, removeTestDom, teardownOnce } from "./testdom";
import { turn, until } from "./testwait";

// The scenario counts the work one tab asks of serve: one tab open on an agent's headless session, while the agent streams its
// reply for a minute of mocked time, visible or hidden. Nothing in it waits on the real clock: the page's timers and Date are
// mocked, and each wait is for the fake server's calls to settle.
const agentId = "0123456789abcdef0123456789abcdef";
// The page's poll, as main.tsx's default.
const pollMs = 5_000;
// The minute the scenario runs, in steps of a tenth of a second: the agent streams one engineText each step, ten a
// second, and ends a turn every ten seconds.
const stepMs = 100;
const steps = 600;
const turnEvery = 100;
// How many turns in a row the fake server must have no call in flight before a step's work counts as done. A call the
// page starts from a render waits one setImmediate turn for its effect, so a few turns cover every chain the page makes.
const calmTurns = 12;

// Counts is the work the page asks of serve: one count per unary call, by procedure.
interface Counts {
  panesList: number;
  sessionsList: number;
  listHeadless: number;
  hostStatus: number;
}

function noCounts(): Counts {
  return { panesList: 0, sessionsList: 0, listHeadless: 0, hostStatus: 0 };
}

function minus(after: Counts, before: Counts): Counts {
  return {
    panesList: after.panesList - before.panesList,
    sessionsList: after.sessionsList - before.sessionsList,
    listHeadless: after.listHeadless - before.listHeadless,
    hostStatus: after.hostStatus - before.hostStatus,
  };
}

// EventFeed is the Events.Watch stream the test writes to. Each event it pushes reaches the open stream in order.
class EventFeed {
  private readonly queued: WatchResponse[] = [];
  private wake: (() => void) | null = null;

  push(init: MessageInitShape<typeof WatchResponseSchema>): void {
    this.queued.push(create(WatchResponseSchema, init));
    this.wake?.();
    this.wake = null;
  }

  async *stream(signal: AbortSignal): AsyncGenerator<WatchResponse> {
    while (!signal.aborted) {
      const next = this.queued.shift();
      if (next !== undefined) {
        yield next;
        continue;
      }
      await new Promise<void>((resolve) => {
        this.wake = resolve;
        signal.addEventListener("abort", () => resolve(), { once: true });
      });
    }
  }
}

// held waits until signal aborts, so a stream with nothing to send stays open until its client ends it.
function held(signal: AbortSignal): Promise<void> {
  return new Promise((resolve) => {
    if (signal.aborted) {
      resolve();
    } else {
      signal.addEventListener("abort", () => resolve(), { once: true });
    }
  });
}

// Streams counts the page's open Events.Watch and Inbox.Take streams, and how many of each it ever opened.
interface Streams {
  events: number;
  takes: number;
  eventsOpened: number;
  takesOpened: number;
}

// FakeServe answers the page's calls in memory and counts the unary reads that reach serve and the streams the page
// holds.
interface FakeServe {
  clients: ReturnType<typeof createClients>;
  counts: Counts;
  streams: Streams;
  // build is the page build Host.Status names, which a test moves as a deploy of serve would.
  build: { served: string };
  // The unary calls answering now. The page's work after a step is done once none has been in flight for calmTurns.
  inFlight: () => number;
  feed: EventFeed;
}

function fakeServe(): FakeServe {
  const counts = noCounts();
  const streams: Streams = { events: 0, takes: 0, eventsOpened: 0, takesOpened: 0 };
  const build = { served: "" };
  const feed = new EventFeed();
  let inFlight = 0;
  // counted counts one call under name, and holds it in flight across one promise turn, as a real answer would be.
  const counted = async <T,>(name: keyof Counts, answer: () => T): Promise<T> => {
    counts[name]++;
    inFlight++;
    try {
      await Promise.resolve();
      return answer();
    } finally {
      inFlight--;
    }
  };
  const conversation = create(SessionsWatchConversationResponseSchema, {
    transcript: `${agentId}.jsonl`,
    seq: 1n,
    reset: true,
    items: [{ kind: "reply", time: 100n, text: "ready" }],
    state: { session: { id: agentId, dir: "/work/agent", label: "agent", state: "working", changed: 100n } },
  });
  const transport = createRouterTransport((router) => {
    router.service(Panes, {
      list: () => counted("panesList", () => ({ panes: [] })),
    });
    router.service(Sessions, {
      list: () => counted("sessionsList", () => ({ sessions: [], seq: 7n })),
      listHeadless: () =>
        counted("listHeadless", () => ({
          sessions: [{ id: agentId, dir: "/work/agent", label: "agent", state: "working", changed: 100n }],
        })),
      watchConversation: async function* (request, context) {
        if (request.id === agentId && request.after <= 0n) {
          yield conversation;
        }
        await held(context.signal);
      },
    });
    router.service(Events, {
      watch: async function* (_request, context) {
        streams.events++;
        streams.eventsOpened++;
        try {
          yield* feed.stream(context.signal);
        } finally {
          streams.events--;
        }
      },
    });
    router.service(Host, {
      status: () => counted("hostStatus", () => ({ host: "den", stats: [], pageBuild: build.served })),
    });
    router.service(Inbox, {
      list: () => ({ alerts: [] }),
      take: async function* (_request, context) {
        streams.takes++;
        streams.takesOpened++;
        try {
          await held(context.signal);
        } finally {
          streams.takes--;
        }
      },
    });
    router.service(Presence, { report: () => ({}) });
    router.service(Control, { seen: () => ({}) });
  });
  return { clients: createClients(transport), counts, streams, build, inFlight: () => inFlight, feed };
}

// FakeVisibility is the window the page reads its visibility from: visible or hidden as the test sets it, with a
// visibilitychange on each change.
interface FakeVisibility {
  win: SeenWindow;
  set: (state: "visible" | "hidden") => void;
}

function fakeVisibility(): FakeVisibility {
  const listeners = new Set<() => void>();
  const doc = {
    visibilityState: "visible",
    hasFocus: () => true,
    addEventListener: (type: string, fn: () => void) => {
      if (type === "visibilitychange") {
        listeners.add(fn);
      }
    },
    removeEventListener: (type: string, fn: () => void) => {
      if (type === "visibilitychange") {
        listeners.delete(fn);
      }
    },
  };
  return {
    win: { document: doc, addEventListener: () => {}, removeEventListener: () => {} },
    set: (state) => {
      doc.visibilityState = state;
      for (const listener of [...listeners]) {
        listener();
      }
    },
  };
}

// calm waits until no call has been in flight for calmTurns turns in a row, each turn inside act so the renders the
// answers cause are applied, and the calls those renders start are counted.
function calm(t: TestContext, serve: FakeServe): Promise<void> {
  let quiet = 0;
  return until(
    t.signal,
    () => {
      quiet = serve.inFlight() === 0 ? quiet + 1 : 0;
      return quiet >= calmTurns;
    },
    "the page's calls to settle",
    { step: () => act(turn) },
  );
}

// streamMinute runs the minute: each step the agent streams one engineText, every turnEvery steps it also ends a
// turn, and the clock moves stepMs.
async function streamMinute(t: TestContext, serve: FakeServe): Promise<void> {
  let seq = 8n;
  for (let step = 1; step <= steps; step++) {
    serve.feed.push({
      seq,
      sessionId: agentId,
      event: { case: "engineText", value: { messageId: `m${seq}`, index: 0, kind: "text", text: `so far ${step}` } },
    });
    if (step % turnEvery === 0) {
      seq++;
      serve.feed.push({ seq, sessionId: agentId, event: { case: "engineTurnEnded", value: { subtype: "success" } } });
    }
    await calm(t, serve);
    t.mock.timers.tick(stepMs);
    await calm(t, serve);
  }
}

// Scenario is what one run of the page counted: the work of its first load, of the minute, and of the tab becoming
// visible after the minute, and the streams it held at the end of the minute and once shown.
interface Scenario {
  first: Counts;
  minute: Counts;
  shown: Counts;
  minuteStreams: Streams;
  shownStreams: Streams;
}

// runScenario opens the page on the agent's session, waits for its first load and its conversation, then runs the
// minute with the tab hidden or visible, and then shows the tab.
async function runScenario(t: TestContext, hidden: boolean): Promise<Scenario> {
  mockTimers(t, ["setTimeout", "setInterval", "Date"]);
  const window = installTestDom();
  const root = document.createElement("div");
  const serve = fakeServe();
  const visibility = fakeVisibility();
  window.history.replaceState(null, "", `#/inbox/session/${agentId}`);
  let stop: () => void = () => {};
  const teardown = teardownOnce(t.signal, async () => {
    stop();
    await removeTestDom(window);
  });
  try {
    stop = start(root, serve.clients, pollMs, 600_000, visibility.win);
    await until(t.signal, () => replies(root) === 1, "the agent's conversation", { step: () => act(turn) });
    await calm(t, serve);
    const first = { ...serve.counts };
    if (hidden) {
      visibility.set("hidden");
      await calm(t, serve);
    }
    const before = { ...serve.counts };
    await streamMinute(t, serve);
    const minute = minus(serve.counts, before);
    const minuteStreams = { ...serve.streams };
    const hiddenEnd = { ...serve.counts };
    visibility.set("visible");
    await calm(t, serve);
    const shown = minus(serve.counts, hiddenEnd);
    const shownStreams = { ...serve.streams };
    assert.equal(replies(root), 1, "the conversation is still drawn");
    return { first, minute, shown, minuteStreams, shownStreams };
  } finally {
    await teardown();
  }
}

// replies is how many replies of the conversation the reader draws.
function replies(root: HTMLElement): number {
  return root.querySelectorAll('.reader [data-shape="reply"]').length;
}
// counts builds the expected counts: the panes list, the conversations' two lists, Sessions.List and Sessions.ListHeadless,
// which each read conversations times, and the host. A full rows load reads all three rows lists once; a tick with the
// stream open reads the two conversation lists alone.
function counts(panesList: number, conversations: number, hostStatus: number): Counts {
  return { panesList, sessionsList: conversations, listHeadless: conversations, hostStatus };
}
// The first load reads the rows once, and reads the host.
const firstLoad = counts(1, 1, 1);
// These two simulate a minute in 600 steps of renders, the slowest tests here; the suite's 120 s limit still bounds a
// hang.
test("RefreshLoad: a visible tab over a streaming agent, for a minute", async (t) => {
  const scenario = await runScenario(t, false);
  assert.deepEqual(scenario.first, firstLoad, "the first load");
  // The agent's streaming text and its turns' ends change no row, so only the 12 ticks load: each lists the conversations,
  // since the stream is open, and reads the host. No tick reads the panes.
  assert.deepEqual(scenario.minute, counts(0, 12, 12), "the minute");
  assert.deepEqual(scenario.shown, counts(0, 0, 0), "a visibilitychange on a tab that stayed visible");
  const open = { events: 1, takes: 1, eventsOpened: 1, takesOpened: 1 };
  assert.deepEqual(scenario.minuteStreams, open, "the streams of the visible minute");
  assert.deepEqual(scenario.shownStreams, open, "the streams of a tab that stayed visible");
});

test("RefreshLoad: a hidden tab over a streaming agent, for a minute", async (t) => {
  const scenario = await runScenario(t, true);
  assert.deepEqual(scenario.first, firstLoad, "the first load");
  assert.deepEqual(scenario.minute, counts(0, 0, 0), "the hidden minute");
  // Hiding the tab closed Events.Watch alone. The inbox's one Take stream, opened at start, stays open through the hidden
  // minute, and none of either stream opened while it stayed hidden.
  assert.deepEqual(
    scenario.minuteStreams,
    { events: 0, takes: 1, eventsOpened: 1, takesOpened: 1 },
    "the streams of the hidden minute",
  );
  // Shown again, the stale tab reloads once: the rows and the host. The rows load reopens Events.Watch, and the Take stream is
  // still the one the page opened at start.
  assert.deepEqual(scenario.shown, counts(1, 1, 1), "the tab shown after the minute");
  assert.deepEqual(
    scenario.shownStreams,
    { events: 1, takes: 1, eventsOpened: 2, takesOpened: 1 },
    "the streams of the tab shown again",
  );
});

test("RefreshLoad: a tab hidden at start loads nothing until it is shown, and then loads once", async (t) => {
  mockTimers(t, ["setTimeout", "setInterval", "Date"]);
  const window = installTestDom();
  const root = document.createElement("div");
  const serve = fakeServe();
  const visibility = fakeVisibility();
  visibility.set("hidden");
  let stop: () => void = () => {};
  const teardown = teardownOnce(t.signal, async () => {
    stop();
    await removeTestDom(window);
  });
  try {
    stop = start(root, serve.clients, pollMs, 600_000, visibility.win);
    await calm(t, serve);
    for (let tick = 0; tick < 3; tick++) {
      t.mock.timers.tick(pollMs);
      await calm(t, serve);
    }
    assert.deepEqual(serve.counts, counts(0, 0, 0), "a hidden tab loaded");
    assert.deepEqual(
      serve.streams,
      { events: 0, takes: 1, eventsOpened: 0, takesOpened: 1 },
      "a hidden tab holds no Events.Watch stream, and its one Take stream is open",
    );
    visibility.set("visible");
    await until(t.signal, () => serve.counts.panesList === 1, "the shown tab's rows", { step: () => act(turn) });
    await calm(t, serve);
    assert.deepEqual(serve.counts, counts(1, 1, 1), "the shown tab's load");
    assert.deepEqual(
      serve.streams,
      { events: 1, takes: 1, eventsOpened: 1, takesOpened: 1 },
      "the shown tab's streams",
    );
  } finally {
    await teardown();
  }
});

// An agent's state moves many times in a burst, and each move can change its row. The burst shares one rows load.
test("RefreshLoad: a burst of state events reloads the rows once", async (t) => {
  mockTimers(t, ["setTimeout", "setInterval", "Date"]);
  const window = installTestDom();
  const root = document.createElement("div");
  const serve = fakeServe();
  const visibility = fakeVisibility();
  let stop: () => void = () => {};
  const teardown = teardownOnce(t.signal, async () => {
    stop();
    await removeTestDom(window);
  });
  try {
    stop = start(root, serve.clients, pollMs, 600_000, visibility.win);
    await until(t.signal, () => serve.counts.panesList === 1, "the rows", { step: () => act(turn) });
    await calm(t, serve);
    const before = { ...serve.counts };
    for (let event = 0n; event < 10n; event++) {
      serve.feed.push({ seq: 8n + event, sessionId: agentId, event: { case: "engineChanged", value: { state: "working" } } });
    }
    await calm(t, serve);
    assert.deepEqual(minus(serve.counts, before), counts(0, 0, 0), "the burst waits for its reload");
    t.mock.timers.tick(100);
    await calm(t, serve);
    assert.deepEqual(minus(serve.counts, before), counts(1, 1, 0), "the burst's one reload");
  } finally {
    await teardown();
  }
});

// typeInto sets box's text as the owner typing would, with the input event that bubbles to the page's root.
function typeInto(box: HTMLTextAreaElement, text: string): void {
  box.value = text;
  box.dispatchEvent(new Event("input", { bubbles: true }));
}

// openOnAgent starts the page on the agent's session, whose reader holds a composer, with page as its build and
// reload, and waits until its first loads have settled. It returns the composer's text box.
async function openOnAgent(
  t: TestContext,
  serve: FakeServe,
  visibility: FakeVisibility,
  root: HTMLElement,
  page: { build: string; reload: () => void },
): Promise<{ stop: () => void; box: HTMLTextAreaElement }> {
  window.history.replaceState(null, "", `#/inbox/session/${agentId}`);
  const stop = start(root, serve.clients, pollMs, 600_000, visibility.win, page);
  await until(t.signal, () => root.querySelector("textarea") !== null, "the composer", { step: () => act(turn) });
  await calm(t, serve);
  const box = root.querySelector("textarea");
  assert.ok(box !== null, "the composer's text box");
  return { stop, box };
}

// A deploy of serve moves the page build Host.Status names. The page that an earlier serve sent waits while the owner
// can see it, and while its composer holds a draft, and reloads once at the first moment it is hidden with no draft.
test("RefreshLoad: a page whose build is not serve's reloads once it is hidden and holds no draft", async (t) => {
  mockTimers(t, ["setTimeout", "setInterval", "Date"]);
  const window = installTestDom();
  const root = document.createElement("div");
  const serve = fakeServe();
  const visibility = fakeVisibility();
  let reloads = 0;
  let stop: () => void = () => {};
  const teardown = teardownOnce(t.signal, async () => {
    stop();
    await removeTestDom(window);
  });
  try {
    serve.build.served = "build-b";
    let box: HTMLTextAreaElement;
    ({ stop, box } = await openOnAgent(t, serve, visibility, root, { build: "build-a", reload: () => reloads++ }));
    assert.equal(reloads, 0, "a visible page that learned it is stale");
    await act(() => typeInto(box, "a draft"));
    visibility.set("hidden");
    t.mock.timers.tick(pollMs);
    await calm(t, serve);
    assert.equal(reloads, 0, "a hidden page holding a draft, through a tick");
    await act(() => typeInto(box, ""));
    assert.equal(reloads, 1, "the draft cleared while hidden");
    visibility.set("visible");
    visibility.set("hidden");
    t.mock.timers.tick(pollMs);
    await calm(t, serve);
    assert.equal(reloads, 1, "a page reloads once");
  } finally {
    await teardown();
  }
});

test("RefreshLoad: a page whose build is serve's, or that serve names no build for, never reloads", async (t) => {
  for (const served of ["build-a", ""]) {
    await t.test(`serve names ${JSON.stringify(served)}`, async (t) => {
      mockTimers(t, ["setTimeout", "setInterval", "Date"]);
      const window = installTestDom();
      const root = document.createElement("div");
      const serve = fakeServe();
      const visibility = fakeVisibility();
      let reloads = 0;
      let stop: () => void = () => {};
      const teardown = teardownOnce(t.signal, async () => {
        stop();
        await removeTestDom(window);
      });
      try {
        serve.build.served = served;
        ({ stop } = await openOnAgent(t, serve, visibility, root, { build: "build-a", reload: () => reloads++ }));
        visibility.set("hidden");
        t.mock.timers.tick(pollMs);
        await calm(t, serve);
        visibility.set("visible");
        await calm(t, serve);
        visibility.set("hidden");
        assert.equal(reloads, 0);
      } finally {
        await teardown();
      }
    });
  }
});

test("Desktop role watches refresh policy without polling, share reads and update a stale header", async t => {
  mockTimers(t, ["setTimeout", "setInterval", "Date"]);
  const dom = installTestDom();
  const root = document.createElement("div");
  document.body.append(root);
  const serve = fakeServe();
  const {state,bridge} = fixture();
  const fleet = {id:"fleet", serviceRole:"scheduler", roleStatus:"Fleet", schedulerHosts:[{name:"dock", status:"Reserved"}]};
  const sessions = [fleet,
    ...["a","b","c"].map(id => ({id, serviceRole:"shipper", repositoryId:id, dir:"/"+id, roleStatus:"Held"})),
  ];
  const tabs = sessions.map(({id}) => newTab({kind:"session",session:id}, []));
  Object.assign(state.windows[0], {tabs,selected:tabs[1].id});
  const updates = new Map<string, () => void>();
  serve.clients.sessions.watchConversation = async function* ({id}, options) {
    const session = sessions.find(s => s.id === id)!;
    const update = new Promise<void>(resolve => updates.set(session.id, resolve));
    yield create(SessionsWatchConversationResponseSchema, {seq:1n, reset:true, state:{session}});
    await update;
    yield create(SessionsWatchConversationResponseSchema, {seq:2n, state:{session}});
    await held(options!.signal!);
  };
  let release!: () => void;
  const pending = new Promise<void>(resolve => { release = resolve; });
  let reads = 0;
  serve.clients.sessions.listHeadless = async () => {
    const answer = create(ListHeadlessResponseSchema, {sessions});
    if (++reads >= 2) await pending;
    return answer;
  };
  const stop = start(root, serve.clients, pollMs, 600_000, fakeVisibility().win, undefined, {bridge});
  try {
    await calm(t,serve);
    assert.equal(updates.size, sessions.length);
    assert.equal(reads, 1);
    fleet.schedulerHosts[0].status = "Available";
    updates.get("fleet")!();
    await calm(t,serve);
    t.mock.timers.tick(100);
    await calm(t,serve);
    assert.equal(reads, 2, "policy change alone refreshes the list before a tick");
    for (const session of sessions.slice(1)) {
      session.roleStatus = "In review";
      updates.get(session.id)!();
    }
    await calm(t,serve);
    serve.feed.push({seq:7n, sessionId:"a", event:{case:"engineChanged", value:{}}});
    await calm(t,serve);
    t.mock.timers.tick(100);
    await calm(t,serve);
    assert.equal(root.querySelector(".dt-view:not([hidden]) .dt-role-status")?.textContent, "In review");
    assert.equal(reads, 2, "no overlapping inventory reads");
    release();
    await calm(t,serve);
    assert.equal(reads, 3, "one trailing read covers all retained tabs");
  } finally {
    release();
    for (const send of updates.values()) send();
    stop();
    await removeTestDom(dom);
  }
});
