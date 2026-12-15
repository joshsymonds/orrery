import assert from "node:assert/strict";
import { test } from "node:test";

import { create, type JsonValue, type MessageInitShape, toJson } from "@bufbuild/protobuf";
import { type JSX, render } from "preact";
import { act } from "preact/test-utils";

import { ActivityLines } from "./activitylines";
import { App } from "./app";
import { createClients, createTransport } from "./client";
import {
  type BackgroundTask,
  BackgroundTaskSchema,
  type BlockingCall,
  BlockingCallSchema,
  ConversationStateSchema,
} from "./gen/orrery/v1/orrery_pb";
import { RunningCard, runningThingOf } from "./runningcard";
import type { Row } from "./rows";
import type { SeenClock, SeenWindow } from "./seen";
import { assertNone, installTestDom, removeTestDom, teardownOnce } from "./testdom";
import { turn, until as waitUntil } from "./testwait";
import { activityOf, type WorkConversation } from "./work";

// The call that blocks a headless conversation is drawn as an activity line above its composer, and its card is held open
// as a running thing. The clock is a fixed now in unix seconds, so the times the lines draw are the ones the fixture makes,
// and the App tests mount the page over a fake transport that holds the session's stream open for the test to feed.

const now = 1_700_000_000;

// withDom gives the check a container on the document, and removes the container and the DOM however the check ends.
async function withDom(check: (container: HTMLElement) => void): Promise<void> {
  const window = installTestDom();
  const container = document.createElement("div");
  document.body.appendChild(container);
  try {
    check(container);
  } finally {
    render(null, container);
    container.remove();
    await removeTestDom(window);
  }
}

// draw renders the element into the container, and flushes its effects.
function draw(container: HTMLElement, element: JSX.Element): void {
  act(() => {
    render(element, container);
  });
}

// all returns the elements under root that match selector, in document order.
function all(root: ParentNode, selector: string): HTMLElement[] {
  return Array.from(root.querySelectorAll<HTMLElement>(selector));
}

// one returns the first element under root that matches selector, which must be there.
function one(root: ParentNode, selector: string): HTMLElement {
  const found = root.querySelector<HTMLElement>(selector);
  assert.ok(found !== null, `no element matches ${selector}`);
  return found;
}

// textsOf returns the text of each element under root that matches selector.
function textsOf(root: ParentNode, selector: string): string[] {
  return all(root, selector).map((element) => element.textContent ?? "");
}

// runningTask is a running background task of the type given, started ago seconds before now, with what init sets.
function runningTask(
  id: string,
  type: string,
  description: string,
  ago: number,
  init: MessageInitShape<typeof BackgroundTaskSchema> = {},
): BackgroundTask {
  return create(BackgroundTaskSchema, {
    id,
    description,
    type,
    status: "running",
    started: BigInt(now - ago),
    ...init,
  });
}

// blockingCall is the call that blocks the conversation: a tool call of tool, with label, opened ago seconds before now.
function blockingCall(tool: string, label: string, ago: number): BlockingCall {
  return create(BlockingCallSchema, {
    toolUseId: "toolu-call",
    tool,
    label,
    start: BigInt(now - ago),
    seconds: BigInt(ago),
    end: "",
  });
}

// conversationOf is a headless conversation of the session s1 that runs the background tasks given, and is blocked by the
// call given, if any.
function conversationOf(background: BackgroundTask[], blocking?: BlockingCall): WorkConversation {
  return { session: "s1", pane: false, background, blocking };
}

test("BlockingActivityLine: a blocking call draws its tool as who, its Bash command as machine text and its elapsed time", () =>
  withDom((container) => {
    const lines = activityOf(conversationOf([], blockingCall("Bash", "go test ./internal/rota -count=1", 125)));
    draw(container, <ActivityLines lines={lines} now={now} open={null} onOpen={() => undefined} />);

    const line = one(container, '[aria-label="running now"] .activity-line');
    assert.equal(line.getAttribute("data-type"), "call");
    assert.equal(one(line, ".who").textContent, "Shell");
    assert.equal(one(line, "code.what").textContent, "go test ./internal/rota -count=1");
    assert.equal(one(line, ".clock").textContent, "2:05");
  }));

test("BlockingActivityLine: a call of another tool draws its label as words, not as machine text", () =>
  withDom((container) => {
    const lines = activityOf(conversationOf([], blockingCall("Read", "internal/rota/keeper.go", 125)));
    draw(container, <ActivityLines lines={lines} now={now} open={null} onOpen={() => undefined} />);

    assert.equal(one(container, ".activity-line .who").textContent, "Read");
    assert.equal(one(container, ".activity-line .what").textContent, "internal/rota/keeper.go");
    assertNone(container.querySelector("code.what"));
  }));

test("BlockingActivityLine: a call's card holds its label in full, as machine text, and says it has run for its clock", () =>
  withDom((container) => {
    const [line] = activityOf(conversationOf([], blockingCall("Bash", "go test ./internal/rota -count=1", 125)));
    const thing = runningThingOf(line, null, []);
    draw(container, <RunningCard thing={thing ?? assert.fail("no thing")} now={now} />);

    assert.equal(one(container, ".running-brief.mono code").textContent, "go test ./internal/rota -count=1");
    assert.equal(
      one(container, '[aria-label="what it is doing"] .line.running .in').textContent,
      "running for 2:05",
    );
  }));

test("BlockingActivityLine: the call's line sits after a step, an agent and a shell under the same fold of three", () => {
  const opened: string[] = [];
  return withDom((container) => {
    const lines = activityOf(
      conversationOf(
        [
          runningTask("shell", "shell", "just dev", 900),
          runningTask("agent", "agent", "Find the caller", 90, { subagentType: "Explore" }),
          runningTask("scout", "step", "Who is on shift?", 60),
        ],
        blockingCall("Bash", "go test ./internal/rota -count=1", 125),
      ),
    );
    draw(container, <ActivityLines lines={lines} now={now} open={null} onOpen={(key) => opened.push(key)} />);

    assert.deepEqual(
      textsOf(container, ".activity-line:not(.more) .who"),
      ["scout", "Explore", "shell"],
      "the step, the agent and the shell are drawn, and the call folds",
    );
    assert.equal(one(container, ".activity-line.more").textContent, "and 1 more running");
    act(() => one(container, ".activity-line.more").click());
    assert.deepEqual(opened, ["call:toolu-call"], "the more line opens the folded call");
  });
});

// untilTurn waits for check to hold, one turn of the event loop at a time, so the wait arms no timer or clock.
function untilTurn(signal: AbortSignal, check: () => boolean, what: string): Promise<void> {
  return waitUntil(signal, check, what, { step: () => act(turn) });
}

// Stream is a stream the App opened on the fake transport, and controller feeds it while it is open.
interface Stream {
  path: string;
  signal: AbortSignal;
  controller: ReadableStreamDefaultController<Uint8Array> | null;
}

// fakeTransport answers every unary call with an empty message, and holds each watch stream open for the test to feed.
function fakeTransport(): { streams: Stream[]; fetch: typeof globalThis.fetch } {
  const streams: Stream[] = [];
  const fetch = async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
    const request = new Request(input, init);
    const path = new URL(request.url).pathname;
    if (!path.endsWith("/WatchConversation")) {
      return new Response("{}", { status: 200, headers: { "content-type": "application/json" } });
    }
    // A call's signal is the one the transport passed: a Request's own signal stops following it once the garbage
    // collector takes the Request.
    const signal = init?.signal ?? request.signal;
    const stream: Stream = { path, signal, controller: null };
    streams.push(stream);
    signal.addEventListener("abort", () => {
      stream.controller = null;
    });
    const body = new ReadableStream<Uint8Array>({
      start: (controller) => {
        stream.controller = controller;
      },
    });
    return new Response(body, { status: 200, headers: { "content-type": "application/connect+json" } });
  };
  return { streams, fetch };
}

// envelope is one message on the Connect stream: a flag byte, a 4-byte length and the JSON payload.
function envelope(flag: number, message: object): Uint8Array {
  const payload = new TextEncoder().encode(JSON.stringify(message));
  const bytes = new Uint8Array(5 + payload.byteLength);
  bytes[0] = flag;
  new DataView(bytes.buffer).setUint32(1, payload.byteLength);
  bytes.set(payload, 5);
  return bytes;
}

// emit feeds one message to a stream the App still holds open.
function emit(stream: Stream, message: object): void {
  assert.ok(stream.controller !== null, `the stream to ${stream.path} is open`);
  stream.controller.enqueue(envelope(0, message));
}

// stateOf is the conversation's state as its stream reports it, which holds the call given, or none when it is unset.
function stateOf(blocking?: BlockingCall): JsonValue {
  return toJson(ConversationStateSchema, create(ConversationStateSchema, { blocking }));
}

// sessionRow is the cursor's row: a headless session, which the page watches for its conversation.
function sessionRow(): Row {
  return {
    key: "s1",
    id: "s1",
    archiveId: "s1",
    kind: "session",
    archiveKind: "session",
    label: "notes",
    project: "",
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

// callLine is the call's activity line above the composer, or null when none is drawn.
function callLine(container: HTMLElement): HTMLElement | null {
  return container.querySelector<HTMLElement>('[aria-label="running now"] .activity-line[data-type="call"]');
}

// callCard is the held card of the call, or null when none is drawn.
function callCard(container: HTMLElement): HTMLElement | null {
  return container.querySelector<HTMLElement>('article.held-card[data-kind="running"]:not([data-move="leave"])');
}

// withApp mounts the page with the rows given over a fake transport, and runs check on the container and the streams
// it opened. The page is unmounted and its DOM removed when the test ends, or as soon as the test's signal aborts.
async function withApp(
  signal: AbortSignal,
  rows: Row[],
  check: (container: HTMLElement, streams: Stream[]) => void | Promise<void>,
): Promise<void> {
  const window = installTestDom();
  window.innerWidth = 1024;
  const container = document.createElement("div");
  document.body.append(container);
  const transport = fakeTransport();
  const clients = createClients(createTransport({ baseUrl: "https://orrery.test", fetch: transport.fetch }));
  // The page's dwell clock never fires, and its window reports no input, so no seen write is made.
  const seenClock: SeenClock = { now: () => now, setTimeout: () => null, clearTimeout: () => {} };
  const seenWindow: SeenWindow = {
    document: {
      visibilityState: "visible",
      hasFocus: () => true,
      addEventListener: () => {},
      removeEventListener: () => {},
    },
    addEventListener: () => {},
    removeEventListener: () => {},
  };
  const teardown = teardownOnce(signal, async () => {
    await act(() => {
      render(null, container);
    });
    for (const stream of transport.streams) {
      if (stream.controller !== null) {
        stream.controller.close();
        stream.controller = null;
      }
    }
    container.remove();
    await removeTestDom(window);
  });
  try {
    await act(() => {
      render(
        <App rows={rows} now={now} clients={clients} seenClock={seenClock} seenWindow={seenWindow} />,
        container,
      );
    });
    await check(container, transport.streams);
  } finally {
    await teardown();
  }
}

test("BlockingActivityLine: the App draws the call's line above the composer, and a press holds its card open", (t) =>
  withApp(t.signal, [sessionRow()], async (container, streams) => {
    await untilTurn(t.signal, () => streams.length === 1, "the session stream");
    emit(streams[0], {
      transcript: "t1",
      seq: "1",
      reset: true,
      items: [],
      state: stateOf(blockingCall("Bash", "go test ./internal/rota -count=1", 125)),
    });
    await untilTurn(t.signal, () => callLine(container) !== null, "the call's line");
    assertNone(callCard(container), "no card is held before a press");

    const line = callLine(container);
    assert.ok(line !== null, "the call's line is drawn");
    act(() => line.click());
    assert.equal(
      callCard(container)?.querySelector(".held-title")?.textContent,
      "Shell · go test ./internal/rota -count=1",
      "the card is titled with the tool and the label",
    );
    assert.equal(callLine(container)?.classList.contains("on"), true, "the call's line is lit");
  }));

test("BlockingActivityLine: the call's line goes once the conversation's state no longer holds the call", (t) =>
  withApp(t.signal, [sessionRow()], async (container, streams) => {
    await untilTurn(t.signal, () => streams.length === 1, "the session stream");
    emit(streams[0], {
      transcript: "t1",
      seq: "1",
      reset: true,
      items: [],
      state: stateOf(blockingCall("Bash", "go test ./internal/rota -count=1", 125)),
    });
    await untilTurn(t.signal, () => callLine(container) !== null, "the call's line");

    emit(streams[0], { transcript: "t1", seq: "2", reset: true, items: [], state: stateOf() });
    await untilTurn(t.signal, () => callLine(container) === null, "the call's line goes");
    assertNone(container.querySelector('[aria-label="running now"]'), "no lines are drawn with nothing running");
  }));
