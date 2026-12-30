import assert from "node:assert/strict";
import { test } from "node:test";

import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { render } from "preact";
import { act } from "preact/test-utils";

import type { Clients } from "./actions";
import { createClients, createTransport } from "./client";
import type { Conversation } from "./conversation";
import {
  ConversationItemSchema,
  ConversationStateSchema,
  PaneSchema,
  PendingEventSchema,
  type ConversationItem,
} from "./gen/vada/v1/vada_pb";
import { type ColumnHead, ReaderColumn, type ReaderColumnProps } from "./readercolumn";
import type { Row } from "./rows";
import { assertNone, installTestDom, removeTestDom } from "./testdom";
import { turn, until } from "./testwait";

// neverFetch is the transport the columns run over. A column makes no call while it draws, so no request is sent.
function neverFetch(): Promise<Response> {
  return new Promise(() => {});
}

const clients: Clients = createClients(createTransport({ baseUrl: "https://vada.test", fetch: neverFetch }));

// bareHead is a column's head with no strip and no note, and a More menu that does nothing.
const bareHead: ColumnHead = {
  host: null,
  showStrip: false,
  note: "",
  menu: { stripsShown: false, toggleStrips: () => {}, openWindow: () => {}, markSeen: () => {}, archive: null, pin: () => {} },
};

function item(init: MessageInitShape<typeof ConversationItemSchema>): ConversationItem {
  return create(ConversationItemSchema, init);
}

function conversation(init: Partial<Conversation> = {}): Conversation {
  return {
    transcript: "t1",
    seq: 1n,
    items: [],
    oldest: 0n,
    more: false,
    state: create(ConversationStateSchema, {}),
    unfinished: [],
    queued: [],
    unsent: [],
    ...init,
  };
}

function row(init: Partial<Row> & Pick<Row, "key">): Row {
  return {
    putOff: false,
    tool: "",
    id: init.key,
    kind: "pane",
    label: init.key,
    project: "/work/app",
    host: "box",
    state: "working",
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

// columnProps are the props of a column, with every callback a fake that does nothing.
function columnProps(init: Pick<ReaderColumnProps, "column"> & Partial<ReaderColumnProps>): ReaderColumnProps {
  return {
    clients,
    now: 1000,
    row: null,
    conversation: null,
    rows: [],
    interrupts: new Set(),
    head: () => bareHead,
    narrow: false,
    hidden: false,
    onHide: () => {},
    onShow: () => {},
    onBack: () => {},
    finding: null,
    matches: [],
    current: -1,
    onFind: () => {},
    inputs: { current: new Map() },
    handles: { current: new Map() },
    reader: { current: null },
    older: { current: () => {} },
    sending: [],
    addSending: () => {},
    retractSending: () => {},
    open: false,
    ...init,
  };
}

// withColumn renders the column into a fresh test DOM, runs the check on its section, and removes the DOM.
async function withColumn(
  props: ReaderColumnProps,
  check: (section: HTMLElement) => void | Promise<void>,
): Promise<void> {
  const window = installTestDom();
  const container = document.createElement("div");
  try {
    await act(() => {
      render(<ReaderColumn {...props} />, container);
    });
    const section = container.querySelector("section");
    assert.ok(section, "the column draws its reader section");
    await check(section);
  } finally {
    await act(() => {
      render(null, container);
    });
    await removeTestDom(window);
  }
}

// rowTexts returns the text of each conversation row the reader draws, in order.
function rowTexts(section: HTMLElement): string[] {
  return [...section.querySelectorAll(".reader > .t")].map((element) => element.textContent ?? "");
}

// blankWords are the words an empty reader's blank draws, in order.
function blankWords(section: HTMLElement): (string | null)[] {
  return [...section.querySelectorAll(".blank > span")].map((span) => span.textContent);
}

test("Shapes: a terminal pane with no Claude session says so in its empty reader", async () => {
  const shellRow = row({ key: "%5", label: "zsh", project: "/work/vada" });
  const shellState = create(ConversationStateSchema, { pane: create(PaneSchema, { claudeSession: "" }) });
  await withColumn(
    columnProps({ column: "cursor", row: shellRow, conversation: conversation({ state: shellState }), rows: [shellRow] }),
    (section) => {
      assert.deepEqual(blankWords(section), [
        "Nothing has been said yet.",
        "This is a terminal pane with no Claude session in it.",
      ]);
    },
  );
});

test("Shapes: a pane with a Claude session asks for something below in its empty reader", async () => {
  const paneRow = row({ key: "%6", label: "claude", project: "/work/vada" });
  const paneState = create(ConversationStateSchema, { pane: create(PaneSchema, { claudeSession: "session-1" }) });
  await withColumn(
    columnProps({ column: "cursor", row: paneRow, conversation: conversation({ state: paneState }), rows: [paneRow] }),
    (section) => {
      assert.deepEqual(blankWords(section), ["Nothing has been said yet.", "Say something below to begin."]);
    },
  );
});

test("AppSplit: the cursor column draws its row's reader, head, item and reply box", async () => {
  // seen is at the item's time, so the item is read and draws no since-you-looked rule.
  const cursorRow = row({ key: "%3", label: "reviewing the split", project: "/work/vada", seen: 100 });
  const transcript = conversation({ items: [item({ kind: "reply", time: 100n, text: "hello from the worker" })] });
  await withColumn(
    columnProps({ column: "cursor", row: cursorRow, conversation: transcript, rows: [cursorRow] }),
    (section) => {
      assert.equal(section.getAttribute("class"), "read");
      assert.equal(section.getAttribute("aria-label"), "reader");
      assert.equal(section.hasAttribute("hidden"), false);

      const head = section.querySelector(".title-row");
      assert.ok(head, "the head is drawn");
      assert.ok(head.textContent?.includes("reviewing the split"), "the head names the row's line");

      const rows = rowTexts(section);
      assert.equal(rows.length, 1, "the reader draws the conversation's one item");
      assert.match(rows[0] ?? "", /hello from the worker/);

      const reply = section.querySelector(".send > .reply");
      assert.ok(reply, "the reply box is drawn under the reply class");
      assert.equal(reply.hasAttribute("hidden"), false, "the shown row's reply box is visible");
      assert.ok(reply.querySelector("textarea"), "the reply box holds a text area");
      assertNone(section.querySelector(".send > .pin-reply"), "the cursor column draws no pinned reply box");
    },
  );
});

test("AppSplit: the pinned column draws the pinned reader section, with its reply box under pin-reply", async () => {
  const pinnedRow = row({ key: "%7", label: "watching the build", project: "/work/vada", seen: 100 });
  const transcript = conversation({ items: [item({ kind: "reply", time: 100n, text: "pinned transcript" })] });
  const props = columnProps({ column: "pinned", row: pinnedRow, conversation: transcript, rows: [pinnedRow] });
  await withColumn(props, (section) => {
    assert.equal(section.getAttribute("class"), "read pinned");
    assert.equal(section.getAttribute("aria-label"), "pinned reader");
    assert.equal(section.hasAttribute("hidden"), false);

    const rows = rowTexts(section);
    assert.equal(rows.length, 1, "the reader draws the conversation's one item");
    assert.match(rows[0] ?? "", /pinned transcript/);

    const reply = section.querySelector(".send > .pin-reply");
    assert.ok(reply, "the reply box is drawn under the pin-reply class");
    assert.equal(reply.hasAttribute("hidden"), false, "the pinned row's reply box is visible");
    assertNone(section.querySelector(".send > .reply"), "the pinned column draws no cursor reply box");
  });
});

test("More switches between detailed and compact activity while preserving the draft", async () => {
  const session = row({key:"session:review", kind:"session", state:"idle", seen:1000});
  const items = [1, 2, 3].flatMap(n => [
    item({kind:"tool", id:String(n), tool:"Bash", input:"test " + n, time:100n}),
    item({kind:"result", id:String(n), text:"done", time:130n}),
  ]);
  await withColumn(columnProps({column:"cursor", row:session, rows:[session], conversation:conversation({items})}), async section => {
    const box = section.querySelector("textarea");
    assert.ok(box);
    box.value = "draft";
    box.dispatchEvent(new Event("input", {bubbles:true}));
    const choose = async (label: string) => {
      await act(() => section.querySelector<HTMLButtonElement>('button[aria-label="More"]')?.click());
      const button = [...section.querySelectorAll<HTMLButtonElement>('[role="menuitem"]')].find(b => b.textContent === label);
      assert.ok(button);
      await act(() => button.click());
    };
    assertNone(section.querySelector(".reader .call"));
    await choose("Detailed tool activity");
    assert.equal(section.querySelectorAll(".reader .call").length, 3);
    await choose("Compact tool activity");
    assertNone(section.querySelector(".reader .call"));
    assert.equal(section.querySelector("textarea")?.value, "draft");
  });
});

test("ReaderColumn: a step's end reads its return through Steps.Result, and a held one is counted on the waits line", async (t) => {
  const calls: { path: string; body: unknown }[] = [];
  const answering = createClients(
    createTransport({
      baseUrl: "https://vada.test",
      fetch: async (input, init) => {
        const request = new Request(input, init);
        calls.push({ path: new URL(request.url).pathname, body: await request.json() });
        return new Response(JSON.stringify({ result: "Rebuilt the index." }), { headers: { "Content-Type": "application/json" } });
      },
    }),
  );
  const session = row({ key: "session-1", kind: "session", state: "done" });
  const text =
    '<vada-event kind="step_end" id="step:s1" agent="builder" end="done" status="passed">\nRebuilt.\nMore: step_result id s1\n</vada-event>';
  const props = columnProps({
    column: "cursor",
    clients: answering,
    row: session,
    rows: [session],
    conversation: conversation({
      items: [item({ kind: "prompt", sender: "event", time: 1n, text })],
      state: create(ConversationStateSchema, {
        pending: [create(PendingEventSchema, { id: "step:s2", kind: "step_end", step: "s2", waits: "speak" })],
      }),
    }),
  });
  await withColumn(props, async (section) => {
    assert.equal(section.querySelector(".dock-waits")?.textContent, "1 event waits until you speak");
    const summary = section.querySelector<HTMLElement>(".step-return > summary");
    assert.ok(summary !== null, "the step's end draws its return fold");
    await act(() => {
      summary.click();
    });
    await until(t.signal, () => section.querySelector(".step-return pre") !== null, "the return", { step: () => act(turn) });
    assert.equal(section.querySelector(".step-return pre")?.textContent, "Rebuilt the index.");
    assert.deepEqual(calls, [{ path: "/vada.v1.Steps/Result", body: { id: "s1" } }]);
  });
});

test("Goals open from the title, leave the composer clear and disappear with the goal", async () => {
  const session = row({ key: "s", kind: "session" });
  const state = create(ConversationStateSchema, { context: { tokens: 32000n, window: 64000n }, session: {
    id: session.id, goalSummary: "Goal · active\nCheck the parser", goalActions: ["pause", "cancel"], goalHistory: ["Started"],
  } });
  const props = columnProps({
    column: "cursor", row: session, rows: [session], conversation: conversation({ state }), narrow: true,
    head: () => ({ ...bareHead, showStrip: true, usage: <button class="usage-readout">$123.50</button> }),
  });
  await withColumn(props, async section => {
    const readouts = section.querySelector(".title-row .acts > .goal-readouts");
    assert.equal(readouts?.querySelector(".ctx .pct")?.textContent, "50%");
    assert.equal(readouts?.querySelector(".usage-readout")?.textContent, "$123.50");
    assert.ok(section.querySelector(".title-row .acts > .btn.more"));
    const button = section.querySelector<HTMLButtonElement>(".title-row .goal");
    assert.ok(button);
    assert.equal(section.querySelector(".send")?.textContent?.includes("Check the parser"), false);
    assertNone(document.querySelector("dialog"));
    await act(() => button.click());
    const dialog = document.querySelector("dialog");
    assert.ok(dialog?.open);
    assert.match(dialog.textContent ?? "", /Check the parser/);
    assert.match(dialog.textContent ?? "", /Cancel goal/);
    assert.equal(dialog.querySelector("details")?.open, false);
    const cleared = create(ConversationStateSchema, { session: { id: session.id } });
    await act(() => render(<ReaderColumn {...props} conversation={conversation({ state: cleared })} />, section.parentElement!));
    assertNone(section.querySelector(".goal"));
    assertNone(document.querySelector("dialog"));
  });
});
