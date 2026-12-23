import assert from "node:assert/strict";
import { test } from "node:test";

import { render } from "preact";
import { act } from "preact/test-utils";

import { App } from "./app";
import { createClients, createTransport } from "./client";
import type { Address } from "./router";
import type { Row } from "./rows";
import { assertNone, installTestDom, removeTestDom, teardownOnce } from "./testdom";
import { turn, until } from "./testwait";

// Each test's name carries the token HeldLayout or FoldBack: HeldLayout is a running thing held as a card set into its
// conversation, and FoldBack is Fold back and the ] key. The checks read the DOM, never pixels or the clock. Each test mounts
// App at a window width of its own, since the layout reads the width when App mounts.

const now = 1000;
const desk = 1600;

// sessionRow is the headless session s1, whose conversation runs one sub-agent.
function sessionRow(): Row {
  return {
    key: "session:s1",
    id: "s1",
    archiveId: "s1",
    kind: "session",
    archiveKind: "session",
    label: "auth work",
    project: "/work/api",
    host: "",
    state: "working",
    summary: "",
    question: "",
    questionHash: "",
    tool: "",
    changed: 0,
    seen: 0,
    unseen: false,
    archived: false,
    putOff: false,
  };
}

const address: Address = { view: "inbox", entry: { kind: "session", id: "s1" } };

// runningState is the conversation as its stream reports it: a sub-agent running for 125 seconds.
const runningState = {
  transcript: "t1",
  seq: "1",
  reset: true,
  items: [],
  state: {
    background: [
      {
        id: "agent-1",
        type: "agent",
        description: "Find the caller",
        subagentType: "Explore",
        status: "running",
        started: String(now - 125),
      },
    ],
  },
};

// envelope is one message on the Connect stream: a flag byte, a 4-byte length and the JSON payload.
function envelope(message: object): Uint8Array {
  const payload = new TextEncoder().encode(JSON.stringify(message));
  const bytes = new Uint8Array(5 + payload.byteLength);
  new DataView(bytes.buffer).setUint32(1, payload.byteLength);
  bytes.set(payload, 5);
  return bytes;
}

// fakeFetch answers each unary call with an empty message, and each conversation stream with runningState, held open.
async function fakeFetch(input: RequestInfo | URL, init?: RequestInit): Promise<Response> {
  const path = new URL(new Request(input, init).url).pathname;
  if (path.endsWith("/WatchConversation")) {
    const body = new ReadableStream<Uint8Array>({ start: (controller) => controller.enqueue(envelope(runningState)) });
    return new Response(body, { status: 200, headers: { "content-type": "application/connect+json" } });
  }
  return new Response("{}", { status: 200, headers: { "content-type": "application/json" } });
}

// agentLine is the running sub-agent's line above the composer, which opens it.
const agentLine = '[aria-label="running now"] .activity-line';

// mountApp mounts App at width in a fresh DOM on the session, waits for its sub-agent's line, and runs check. App is unmounted
// and the DOM removed when the test ends, or as soon as signal aborts first.
async function mountApp(
  signal: AbortSignal,
  width: number,
  check: (container: HTMLElement) => void | Promise<void>,
): Promise<void> {
  const window = installTestDom();
  window.innerWidth = width;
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
    await act(() => {
      render(<App rows={[sessionRow()]} now={now} clients={clients} address={address} />, container);
    });
    await until(signal, () => container.querySelector(agentLine) !== null, "the sub-agent's activity line", {
      step: () => act(turn),
    });
    await check(container);
  } finally {
    await teardown();
  }
}

// required is the element that matches selector under root, which must be drawn.
function required(root: ParentNode, selector: string): HTMLElement {
  const found = root.querySelector<HTMLElement>(selector);
  assert.ok(found !== null, `no element matches ${selector}`);
  return found;
}

// press clicks the first element that matches selector, and lets Preact draw what the click changed.
async function press(container: HTMLElement, selector: string): Promise<void> {
  const element = required(container, selector);
  await act(() => {
    element.click();
  });
}

// foldBack is the Fold back control of the held card.
const foldBack = 'article.held-card button[aria-label="Fold back"]';

test("HeldLayout: an opened sub-agent is an article.held-card inside the conversation's section.read.held, after its head and before its reader, and no aside.rpanel draws it", (t) =>
  mountApp(t.signal, desk, async (container) => {
    assertNone(container.querySelector("article.held-card"), "no card is held before the press");
    await press(container, agentLine);
    const held = required(container, "section.read.held");
    const children = [...held.children];
    const card = children.indexOf(required(held, ":scope > article.held-card"));
    assert.ok(children.indexOf(required(held, ":scope > .convo-head")) < card, "the card comes after the head");
    assert.ok(card < children.indexOf(required(held, ":scope > .reader")), "the card comes before the reader");
    assertNone(container.querySelector("aside.rpanel"), "no side panel draws the sub-agent");
  }));

test("HeldLayout: the inbox marks the conversation's row for the held sub-agent, which it draws no row for", (t) =>
  mountApp(t.signal, desk, async (container) => {
    await press(container, agentLine);
    const held = container.querySelectorAll(".list [data-held]");
    assert.equal(held.length, 1, "one row of the tree is marked");
    assert.equal(held[0].getAttribute("data-held"), "convo", "the conversation's row is the neck");
    assert.equal(held[0].getAttribute("data-key"), "session:s1");
  }));

test("HeldLayout: the card's head is its one title row: it names the sub-agent and draws no back button", (t) =>
  mountApp(t.signal, desk, async (container) => {
    await press(container, agentLine);
    const head = required(container, "article.held-card > .held-head");
    assertNone(head.querySelector(".back"), "the head draws no back button");
    assert.equal(head.querySelector(".held-title")?.textContent, "Explore · Find the caller", "the head names the sub-agent");
    assertNone(container.querySelector("article.held-card .held-body .title-row"), "the page under it draws no title row");
  }));

test("HeldLayout: between 760 and 1250 the inbox draws as its rail while the card is held, and as the list again once it folds back", (t) =>
  mountApp(t.signal, 1000, async (container) => {
    assertNone(container.querySelector('.panes[data-inbox="collapsed"]'), "the list is drawn before the press");
    await press(container, agentLine);
    required(container, "article.held-card");
    assert.equal(container.querySelector(".panes")?.getAttribute("data-inbox"), "collapsed", "the inbox draws as its rail");
    required(container, "nav.rail");
    await press(container, foldBack);
    assertNone(container.querySelector('.panes[data-inbox="collapsed"]'), "the list is drawn again");
  }));

test("FoldBack: a press on Fold back leaves the conversation alone with the cursor on its row, and no row is held", (t) =>
  mountApp(t.signal, desk, async (container) => {
    await press(container, agentLine);
    await press(container, foldBack);
    assertNone(container.querySelector("article.held-card"), "Fold back folds the card back");
    required(container, ".reader");
    assert.equal(container.querySelector(".list .row.cur")?.getAttribute("data-key"), "session:s1", "the cursor rests on the conversation's row");
    assert.equal(container.querySelectorAll(".list [data-held]").length, 0, "no row of the tree is held");
  }));

test("FoldBack: ] cannot open or close the held card", (t) =>
  mountApp(t.signal, desk, async (container) => {
    const pressKey = () =>
      act(() => {
        document.dispatchEvent(new KeyboardEvent("keydown", { key: "]", bubbles: true }));
      });
    await press(container, agentLine);
    await pressKey();
    required(container, "article.held-card");
    await press(container, foldBack);
    await pressKey();
    assertNone(container.querySelector("article.held-card"), "] leaves the card folded");
  }));
