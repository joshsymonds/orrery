import assert from "node:assert/strict";
import { test, type TestContext } from "node:test";

import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { type JSX, render } from "preact";

import { ActivityLines } from "./activitylines";
import { type Conversation, shownConversation } from "./conversation";
import {
  type BackgroundTask,
  BackgroundTaskSchema,
  type ConversationItem,
  ConversationItemSchema,
  ConversationStateSchema,
} from "./gen/orrery/v1/orrery_pb";
import { Icon, type IconName } from "./glyphs";
import { toolIcon } from "./lines";
import { Reader } from "./reader";
import { RunningCard, runningThingOf } from "./runningcard";
import { mockTimers } from "./testclock";
import { installTestDom, removeTestDom } from "./testdom";
import { activityOf, type WorkConversation } from "./work";

// Each test mounts over invented items, tasks and states, with a fixed now in unix seconds, which is the fake clock: the
// clock is read from now, and the timers are mocked, so no test waits on the wall clock. A running agent's card lists its
// sub-agent's tool lines, the conversation's transcript draws none of them, and a pane's running tasks are its activity
// lines as a headless conversation's are.

const now = 1_700_000_000;

// withDom renders the element into a fresh test DOM, runs the check on its container, and removes the DOM.
async function withDom(
  element: JSX.Element,
  check: (container: HTMLElement) => void | Promise<void>,
): Promise<void> {
  const window = installTestDom();
  const container = document.createElement("div");
  try {
    render(element, container);
    await check(container);
  } finally {
    render(null, container);
    await removeTestDom(window);
  }
}

// iconMarkup is the drawing of a named icon, as the page draws it, so a line's icon can be compared with it.
function iconMarkup(name: IconName): string | undefined {
  const container = document.createElement("div");
  render(<Icon name={name} />, container);
  const markup = container.querySelector("svg")?.innerHTML;
  render(null, container);
  return markup;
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

function item(init: MessageInitShape<typeof ConversationItemSchema>): ConversationItem {
  return create(ConversationItemSchema, init);
}

// call is a tool call under id, made by tool with input; parent is the tool use of the sub-agent it belongs to, or "" for
// the conversation's own call.
function call(tool: string, input: string, id: string, parent = ""): ConversationItem {
  return item({ kind: "tool", time: 100n, tool, input, id, parent });
}

// resultOf is the result of the call under id, with the same parent as the call.
function resultOf(id: string, text: string, parent = ""): ConversationItem {
  return item({ kind: "result", time: 100n, id, text, parent });
}

// conversationOf is a conversation of the items given, with no state and no unfinished text.
function conversationOf(items: ConversationItem[]): Conversation {
  return {
    transcript: "t1",
    seq: 1n,
    items,
    oldest: 0n,
    more: false,
    state: create(ConversationStateSchema, {}),
    unfinished: [],
    queued: [],
    unsent: [],
  };
}

// task is a background task of the type given, started ago seconds before now, running unless init ends it.
function task(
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

// headless is a conversation of the session s1, not a pane, that runs the background tasks given.
function headless(background: BackgroundTask[]): WorkConversation {
  return { session: "s1", pane: false, background };
}

// pane is a pane's conversation, which runs the background tasks given.
function pane(background: BackgroundTask[]): WorkConversation {
  return { session: "", pane: true, background };
}

// toolLinesOf returns the tool lines a card draws under what it is doing, each as its tool, its input and its running marks.
function toolLinesOf(container: HTMLElement): { tool: string; input: string; marks: string[]; running: boolean }[] {
  return all(container, '[aria-label="what it is doing"] .line.tool').map((line) => ({
    tool: one(line, "b").textContent ?? "",
    input: one(line, ".in").textContent ?? "",
    marks: all(line, ".running-mark").map((mark) => mark.textContent ?? ""),
    running: line.classList.contains("running"),
  }));
}

test("RunningLinesWeb: a running agent's card lists its own tool lines, oldest first, each with its tool's icon, and the last running with its clock", async (t: TestContext) => {
  mockTimers(t, ["setTimeout"]);
  const items = [
    call("Agent", "Map every hold of the rota.", "toolu-agent"),
    call("Read", "internal/rota/keeper.go", "s1", "toolu-agent"),
    resultOf("s1", "package rota", "toolu-agent"),
    call("Grep", "keeperFor\\(", "s2", "toolu-agent"),
    call("Bash", "go test ./internal/rota", "s3", "toolu-agent"),
    call("Read", "other.go", "x1", "toolu-other"),
    call("Grep", "top", "x2"),
  ];
  const [line] = activityOf(headless([task("t1", "agent", "Map the rota", 125, { subagentType: "Explore", toolUseId: "toolu-agent" })]));
  const thing = runningThingOf(line, null, items);
  await withDom(<RunningCard thing={thing ?? assert.fail("no thing")} now={now} />, (container) => {
    const lines = all(container, '[aria-label="what it is doing"] .line');
    assert.deepEqual(
      toolLinesOf(container),
      [
        { tool: "Read", input: "internal/rota/keeper.go", marks: [], running: false },
        { tool: "Grep", input: "keeperFor\\(", marks: [], running: false },
        { tool: "Shell", input: "go test ./internal/rota", marks: ["running", "2:05"], running: true },
      ],
      "the agent's own calls, oldest first, with its result, its sibling's call and the conversation's own call left out",
    );
    assert.equal(lines.length, 3);
    assert.deepEqual(
      lines.map((drawn) => one(drawn, "svg").innerHTML),
      [iconMarkup(toolIcon("Read")), iconMarkup(toolIcon("Grep")), iconMarkup(toolIcon("Bash"))],
      "each line draws its tool's icon",
    );
  });
});

test("RunningLinesWeb: a running agent with no tool calls yet says it is running for its clock", async (t: TestContext) => {
  mockTimers(t, ["setTimeout"]);
  const [line] = activityOf(headless([task("t1", "agent", "Map the rota", 125, { subagentType: "Explore", toolUseId: "toolu-agent" })]));
  const thing = runningThingOf(line, null, [call("Agent", "Map every hold.", "toolu-agent")]);
  await withDom(<RunningCard thing={thing ?? assert.fail("no thing")} now={now} />, (container) => {
    assert.deepEqual(toolLinesOf(container), []);
    const running = one(container, '[aria-label="what it is doing"] .line.running');
    assert.equal(one(running, ".in").textContent, "running for 2:05");
  });
});

test("RunningLinesWeb: a running agent with no calls held shows its last report as its one running line", async (t: TestContext) => {
  mockTimers(t, ["setTimeout"]);
  const [line] = activityOf(
    headless([task("t1", "agent", "Map the rota", 125, { subagentType: "Explore", toolUseId: "toolu-agent", activity: "Grep keeperFor\\(" })]),
  );
  const thing = runningThingOf(line, null, []);
  await withDom(<RunningCard thing={thing ?? assert.fail("no thing")} now={now} />, (container) => {
    const doing = one(container, '[aria-label="what it is doing"] .line');
    assert.equal(one(doing, "b").textContent, "Grep");
    assert.equal(one(doing, ".in").textContent, "keeperFor\\(");
    assert.equal(one(doing, ".running-mark").textContent, "2:05");
  });
});

test("RunningLinesWeb: a sub-agent's tool lines are not drawn in the conversation's transcript, and its own calls and results are", async (t: TestContext) => {
  mockTimers(t, ["setTimeout"]);
  const items = [
    call("Agent", "Map every hold of the rota.", "toolu-agent"),
    call("Read", "internal/rota/keeper.go", "s1", "toolu-agent"),
    resultOf("s1", "package rota", "toolu-agent"),
    call("Grep", "top", "x2"),
    resultOf("x2", "3 matches"),
  ];
  await withDom(<Reader conversation={shownConversation(conversationOf(items))} seenAt={0} open={false} />, (container) => {
    assert.deepEqual(
      all(container, ".line.tool > b").map((tool) => tool.textContent),
      ["Agent", "Grep"],
      "the sub-agent's Read is not a line of the transcript; its own calls are",
    );
    assert.equal(all(container, ".line.tool").length, 2);
  });
});

test("RunningLinesWeb: a pane's running tasks are its activity lines, as a headless conversation's are", async (t: TestContext) => {
  mockTimers(t, ["setTimeout"]);
  const background = [
    task("t1", "agent", "Map the rota", 125, { subagentType: "Explore", toolUseId: "toolu-agent" }),
    task("t2", "agent", "Old scan", 400, { subagentType: "Explore", status: "done", ended: BigInt(now - 300) }),
    task("t3", "shell", "just dev", 900, { toolUseId: "toolu-shell" }),
  ];
  const lines = activityOf(pane(background));
  assert.deepEqual(lines, activityOf(headless(background)), "a pane's lines are a headless conversation's");
  assert.deepEqual(
    lines.map((line) => [line.who, line.what]),
    [
      ["Explore", "Map the rota"],
      ["shell", "just dev"],
    ],
    "the running tasks show, and the ended one does not",
  );
  await withDom(<ActivityLines lines={lines} now={now} open={null} onOpen={() => undefined} />, (container) => {
    const shown = all(container, ".activity-line");
    assert.deepEqual(
      shown.map((line) => one(line, ".who").textContent),
      ["Explore", "shell"],
    );
    assert.equal(one(shown[0], ".clock").textContent, "2:05");
  });
});
