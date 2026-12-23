import assert from "node:assert/strict";
import { test } from "node:test";

import { render } from "preact";
import { act } from "preact/test-utils";

import { App } from "./app";
import { createClients, createTransport } from "./client";
import type { Address } from "./router";
import type { Row } from "./rows";
import type { SeenClock } from "./seen";
import { assertNone, assertSame, installTestDom, removeTestDom, teardownOnce } from "./testdom";
import { turn, until } from "./testwait";

// Each test's name carries the token HeldLayout: under 760px an opened running thing is the phone's sheet, set under its
// conversation's head. The checks read the DOM only, and each test mounts App at a phone's width, since the layout reads the
// width when App mounts. No clock runs: the seen clock's timers never fire.

const now = 1000;
const phone = 400;

// stillClock is a seen clock whose timers never fire, so an unseen row under the cursor is never marked seen.
const stillClock: SeenClock = {
  now: () => now * 1000,
  setTimeout: () => 0,
  clearTimeout: () => {},
};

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

// mountApp mounts App at a phone's width in a fresh DOM on the session, waits for its sub-agent's line, and runs check. App is unmounted
// and the DOM removed when the test ends, or as soon as signal aborts first.
async function mountApp(
  signal: AbortSignal,
  check: (container: HTMLElement) => void | Promise<void>,
): Promise<void> {
  const window = installTestDom();
  window.innerWidth = phone;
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
      render(<App rows={[sessionRow()]} now={now} clients={clients} address={address} seenClock={stillClock} />, container);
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

test("HeldLayout: under 760px an opened sub-agent is the sheet directly under its conversation's head, with the head's band between them, and its conversation's reader not drawn", (t) =>
  mountApp(t.signal, async (container) => {
    assertNone(container.querySelector("section.held-sheet"), "no sheet is up before the press");
    await press(container, agentLine);
    const column = required(container, 'section[aria-label="reader"]');
    const sheet = required(column, ":scope > section.held-sheet");
    const head = required(column, ":scope > .convo-head");
    assertSame(head.nextElementSibling, sheet, "the sheet comes directly after the conversation's head");
    assert.ok(head.lastElementChild?.classList.contains("head-band"), "a band of the sheet's ground runs under the head");
    assert.equal(sheet.querySelector(".held-title")?.textContent, "Explore · Find the caller", "the sheet names the sub-agent");
    assertNone(container.querySelector(".reader"), "the conversation's reader is not drawn");
  }));

test("HeldLayout: under 760px the sheet's X closes a sub-agent back to its conversation, with the reader drawn and the cursor on the conversation's row", (t) =>
  mountApp(t.signal, async (container) => {
    await press(container, agentLine);
    await press(container, ".held-sheet .held-close");
    assertNone(container.querySelector("section.held-sheet"), "the X closes the sheet");
    required(container, ".reader");
    assert.equal(
      container.querySelector('[data-row][aria-current="true"]')?.getAttribute("data-key"),
      "session:s1",
      "the cursor rests on the conversation's row",
    );
  }));

test("HeldLayout: under 760px the head's Back while the sheet is up returns to the inbox, and the sheet shuts with it", (t) =>
  mountApp(t.signal, async (container) => {
    await press(container, agentLine);
    required(container, "section.held-sheet");
    await press(container, ".convo-head .back");
    assertNone(container.querySelector("section.held-sheet"), "the sheet shuts with the Back");
    assert.equal(required(container, ".list").hidden, false, "the inbox draws again");
  }));
