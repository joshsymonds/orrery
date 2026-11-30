import assert from "node:assert/strict";
import { test, type TestContext } from "node:test";

import { create, type MessageInitShape, toJson } from "@bufbuild/protobuf";
import { render } from "preact";
import { useEffect, useState } from "preact/hooks";
import { act } from "preact/test-utils";

import { agentFinishedTask, TaskLine } from "./backgroundrow";
import { createClients, createTransport } from "./client";
import type { Conversation } from "./conversation";
import { findMatches } from "./find";
import { follow } from "./follow";
import {
  type BackgroundTask,
  BackgroundTaskSchema,
  type ConversationItem,
  ConversationItemSchema,
  ConversationStateSchema,
} from "./gen/orrery/v1/orrery_pb";
import { Icon, type IconName } from "./glyphs";
import { Reader } from "./reader";
import { installTestDom, removeTestDom } from "./testdom";
import { styleDeclaration } from "./teststyle";
import { turn, until } from "./testwait";

// The background tasks over the reader and the fake transport: a reader follows a session's conversation through a fake
// WatchConversation stream that the test feeds, so its state's background list and its items arrive as the server sends
// them. Each test's name carries the token BackgroundTaskRow or Shapes. Round 8 (D1, section 4): what runs is a line above
// the composer, and when it ends it is a line in the conversation where it ended, so the reader draws no row at its foot.

const watchPath = "/orrery.v1.Sessions/WatchConversation";
const sessionId = "s1";
// seenAt is past every item's time, so the reader draws no since-you-looked rule among the rows the tests count.
const seenAt = Number.POSITIVE_INFINITY;

type Clients = ReturnType<typeof createClients>;

// envelope frames a stream message as Connect's JSON streaming frames it: a flag of 0, the payload's length, the payload.
function envelope(message: object): Uint8Array {
  const payload = new TextEncoder().encode(JSON.stringify(message));
  const bytes = new Uint8Array(5 + payload.byteLength);
  bytes[0] = 0;
  new DataView(bytes.buffer).setUint32(1, payload.byteLength);
  bytes.set(payload, 5);
  return bytes;
}

// FakeSessions answers the session's WatchConversation with one stream the test feeds through emit. Its clients are the
// transport the reader's follow reads through.
class FakeSessions {
  private controller: ReadableStreamDefaultController<Uint8Array> | null = null;

  readonly fetch = async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
    const path = new URL(new Request(input, init).url).pathname;
    if (path !== watchPath) {
      throw new Error(`the test answers no call to ${path}`);
    }
    const body = new ReadableStream<Uint8Array>({
      start: (controller) => {
        this.controller = controller;
      },
    });
    return new Response(body, { status: 200, headers: { "content-type": "application/connect+json" } });
  };

  readonly clients: Clients = createClients(createTransport({ baseUrl: "https://orrery.test", fetch: this.fetch }));

  get open(): boolean {
    return this.controller !== null;
  }

  emit(message: object): void {
    if (this.controller === null) {
      throw new Error("the watch stream is not open");
    }
    this.controller.enqueue(envelope(message));
  }

  close(): void {
    this.controller?.close();
    this.controller = null;
  }
}

// Following draws a reader over the session's conversation as the app's follow holds it.
function Following({ clients }: { clients: Clients }) {
  const [conversation, setConversation] = useState<Conversation | null>(null);
  useEffect(() => {
    const followed = follow(clients, { kind: "session", id: sessionId, host: "" }, setConversation);
    return followed.stop;
  }, [clients]);
  return <Reader conversation={conversation} seenAt={seenAt} open={false} />;
}

interface Page {
  container: HTMLElement;
  fake: FakeSessions;
}

// withPage draws the following reader in a fresh DOM once its stream is open, runs check on it, then unmounts the reader,
// closes the stream and removes the DOM, in that order, so the follow has stopped before its stream ends.
async function withPage(t: TestContext, check: (page: Page) => Promise<void>): Promise<void> {
  const window = installTestDom();
  const container = document.createElement("div");
  document.body.append(container);
  const fake = new FakeSessions();
  try {
    await act(() => {
      render(<Following clients={fake.clients} />, container);
    });
    await settle(t, () => fake.open, "the session's stream opens");
    await check({ container, fake });
  } finally {
    await act(() => {
      render(null, container);
    });
    fake.close();
    container.remove();
    await removeTestDom(window);
  }
}

// settle waits until check holds, each round running inside act, so the renders a message causes are applied before the
// next check. It ends with the test's own signal, so a wait that never holds fails the test by name.
function settle(t: TestContext, check: () => boolean, what: string): Promise<void> {
  return until(t.signal, check, what, { step: () => act(turn) });
}

// delta is a WatchConversation message holding items, and the state's background list when one is given. The server sends
// the whole background list with each state it sends.
function delta(
  items: ConversationItem[],
  options: { seq: number; reset?: boolean; background?: BackgroundTask[] },
): object {
  const state =
    options.background === undefined ? undefined : create(ConversationStateSchema, { background: options.background });
  return {
    transcript: `${sessionId}.jsonl`,
    seq: String(options.seq),
    reset: options.reset ?? false,
    items: items.map((entry) => toJson(ConversationItemSchema, entry)),
    state: state === undefined ? undefined : toJson(ConversationStateSchema, state),
  };
}

// task is a background task the session reports, its fields given as the server gives them.
function task(init: MessageInitShape<typeof BackgroundTaskSchema>): BackgroundTask {
  return create(BackgroundTaskSchema, init);
}

// item is a conversation item, as the server holds it.
function item(init: MessageInitShape<typeof ConversationItemSchema>): ConversationItem {
  return create(ConversationItemSchema, init);
}

// rowsOf are the task lines the reader draws.
function rowsOf(root: ParentNode): HTMLElement[] {
  return [...root.querySelectorAll<HTMLElement>('[data-shape="line"].task')];
}

// iconMarkup is the markup Icon draws for a name, so a test can compare the icon a line draws with it. The test DOM is
// installed by the caller.
function iconMarkup(name: IconName): string {
  const probe = document.createElement("div");
  render(<Icon name={name} />, probe);
  const markup = probe.innerHTML;
  render(null, probe);
  return markup;
}

function textOf(root: ParentNode, selector: string): string {
  return root.querySelector(selector)?.textContent ?? "";
}

test("BackgroundTaskRow: the reader draws no line at its foot for a background task, running or ended", async (t) => {
  await withPage(t, async ({ container, fake }) => {
    const background = [
      task({
        id: "a1",
        toolUseId: "toolu_1",
        description: "Map the repo",
        type: "agent",
        subagentType: "Explore",
        status: "running",
        activity: "Read the readme",
        started: 100n,
      }),
      task({ id: "b1", description: "npm run watch", type: "shell", status: "running", started: 101n }),
      task({ id: "a2", description: "Old scan", type: "agent", status: "done", started: 90n, ended: 95n }),
    ];
    const prompt = item({ kind: "prompt", time: 99n, text: "Map it, and keep the build watched." });
    fake.emit(delta([prompt], { seq: 2, reset: true, background }));
    await settle(t, () => container.textContent?.includes("keep the build watched") === true, "the prompt is drawn");
    assert.deepEqual(rowsOf(container), [], "what runs is a line above the composer, not a row at the reader's foot");
    assert.equal(container.textContent?.includes("npm run watch"), false);
    assert.equal(container.textContent?.includes("Old scan"), false, "an ended task is a line where it ended, not at the foot");
  });
});

test("BackgroundTaskRow: an agent_finished item draws a TaskLine ending finished, failed or stopped, and find searches its name and description", async (t) => {
  await withPage(t, async ({ container, fake }) => {
    const items = [
      item({ kind: "agent_finished", time: 100n, text: "Map the repo", id: "toolu_1", tool: "Explore", notice: "done" }),
      item({ kind: "agent_finished", time: 101n, text: "Run the suite", id: "toolu_2", notice: "failed" }),
      item({ kind: "agent_finished", time: 102n, text: "Watch the build", id: "toolu_3", notice: "stopped" }),
    ];
    fake.emit(delta(items, { seq: 2, reset: true }));
    await settle(t, () => rowsOf(container).length === 3, "the three lines are drawn");
    assert.deepEqual(
      rowsOf(container).map((row) => textOf(row, ".arg")),
      ["Map the repo", "Run the suite", "Watch the build"],
    );
    assert.deepEqual(
      rowsOf(container).map((row) => textOf(row, ".end")),
      ["finished", "failed", "stopped"],
    );
    assert.deepEqual(
      rowsOf(container).map((row) => row.classList.contains("failed")),
      [false, true, false],
      "only the failed task's line carries failed",
    );
    assert.equal(
      styleDeclaration(".reader .line.task.failed > .end", "color"),
      "var(--o-role-bad)",
      "a failed task line's end is in the bad role",
    );
    assert.deepEqual(findMatches(items, "Map the repo"), [{ item: 0, start: 8 }], "find searches the line's description after its name");
  });
});

test("Shapes: an agent_finished item draws one TaskLine: the agent icon, its subagent type, its description and its end word", async () => {
  const window = installTestDom();
  const container = document.createElement("div");
  try {
    const done = item({ kind: "agent_finished", time: 100n, text: "Map the repo", id: "toolu_1", tool: "Explore", notice: "done" });
    const failed = item({
      kind: "agent_finished",
      time: 101n,
      text: "Run the suite",
      id: "toolu_2",
      tool: "general-purpose",
      notice: "failed",
    });
    render(<TaskLine {...agentFinishedTask(done)} />, container);
    const lines = container.querySelectorAll<HTMLElement>('[data-shape="line"]');
    assert.equal(lines.length, 1, "the item draws more or fewer than one line");
    assert.equal(lines[0].classList.contains("task"), true, "the line is not of class task");
    assert.equal(lines[0].innerHTML.includes(iconMarkup("agent")), true, "the agent icon does not lead the line");
    assert.equal(textOf(lines[0], ".name"), "Explore");
    assert.equal(textOf(lines[0], ".arg"), "Map the repo");
    assert.equal(textOf(lines[0], ".end"), "finished", "a done agent's end word is finished");

    render(<TaskLine {...agentFinishedTask(failed)} />, container);
    assert.equal(textOf(container, ".name"), "general-purpose");
    assert.equal(textOf(container, ".end"), "failed", "a failed agent's end word is its notice");
  } finally {
    render(null, container);
    await removeTestDom(window);
  }
});
