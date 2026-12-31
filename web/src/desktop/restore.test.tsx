import assert from "node:assert/strict";
import { mkdtempSync, readdirSync, rmSync, statSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test, type TestContext } from "node:test";
import { queryObjects } from "node:v8";
import { create } from "@bufbuild/protobuf";
import { createRouterTransport } from "@connectrpc/connect";
import { render } from "preact";
import { act } from "preact/test-utils";
import { createWorkspaceStore } from "../../../desktop/state";
import { App } from "../app";
import { observedPrompt } from "../actions";
import { applyDelta } from "../conversation";
import { findMatches } from "../find";
import { Reader, type ReaderHandle } from "../reader";
import { ConversationPlaces, createClients } from "../client";
import { watchInbox, type InboxClient } from "../inboxtake";
import { InboxSendResponseSchema, InboxTakeResponseSchema, ReceiptState } from "../gen/vada/v1/inbox_pb";
import { SessionsWatchConversationResponseSchema, SayRequestSchema, WatchConversationResponseSchema } from "../gen/vada/v1/vada_pb";
import type { Row } from "../rows";
import { mockTimers } from "../testclock";
import { turn, until } from "../testwait";
import { installTestDom, removeTestDom } from "../testdom";
import { DesktopContext, type ViewContext } from "./context";
import { appId, rowTarget, setPaneDraft, type Tab, type Workspace } from "./contracts";
import { desktopRowReads, restoreConversation } from "./restore";

const profile = { service: "https://restore.test", profile: "local" };
const row: Row = {
  key: "session:a", kind: "session", id: "a", archiveId: "a", archiveKind: "headless", project: "/project",
  label: "Same", state: "idle", host: "host", summary: "", question: "", questionHash: "", tool: "",
  changed: 1, seen: 1, unseen: false, archived: false, putOff: false,
};
function tab(id: string): Tab {
  return {
    id, copy: "copy-" + id, selectedPane: id, divider: 0.34, label: "Notes", accent: "#abcdef",
    panes: [{ id, target: rowTarget(row), draft: "draft-" + id, anchor: null, availability: "ready",
      source: "desktop", opacity: 0.42 }],
  };
}

test("DesktopRestore atomic state", async t => {
  const root = mkdtempSync(join(tmpdir(), "restore-"));
  t.after(() => rmSync(root, { recursive: true, force: true }));
  const first = createWorkspaceStore(root);
  const second = createWorkspaceStore(root);
  const pair = tab("pair");
  pair.panes[0].draftPromptId = "seen";
  pair.panes.push({ ...tab("right").panes[0], source: "solid", anchor: { entry: "entry", offset: -13 } });
  const next: Workspace = { version: 1, appId, ...profile, revision: 1, windows: [
    { id: "w1", selected: "pair", tabs: [tab("one"), pair], pins: ["one"], recent: [tab("closed")] },
    { id: "w2", selected: "two", tabs: [tab("two")], pins: [], recent: [] },
  ] };
  const results = await Promise.all([first.compareAndSwap(profile, 0, next),
    second.compareAndSwap(profile, 0, { ...next, windows: [] })]);
  assert.deepEqual(results.map(r => r.result), ["committed", "conflict"]);
  assert.deepEqual(results[1].state, next);
  const dir = join(root, "workspaces");
  const file = join(dir, readdirSync(dir)[0]);
  assert.equal(statSync(dir).mode & 0o777, 0o700);
  assert.equal(statSync(file).mode & 0o777, 0o600);
  writeFileSync(file + ".interrupted", "{", { mode: 0o600 });
  assert.deepEqual(await createWorkspaceStore(root).read(profile), next);
  assert.equal(await first.read({ ...profile, profile: "other" }), null);
  await assert.rejects(first.compareAndSwap(profile, 1, { ...next, revision: 2, windows: next.windows.concat(next.windows) }));
  const inode = statSync(file).ino;
  await second.compareAndSwap(profile, 1, { ...next, revision: 2 });
  assert.notEqual(statSync(file).ino, inode);
  writeFileSync(file, JSON.stringify({ ...next, version: 2 }));
  await assert.rejects(first.read(profile));
  await assert.rejects(first.compareAndSwap(profile, 1, { ...next, revision: 2 }));
});

function fixture(t: TestContext, next?: Promise<void>, oldest = 0n) {
  mockTimers(t, ["Date", "setTimeout", "setInterval"]);
  const win = installTestDom();
  win.innerWidth = 1200;
  const root = document.createElement("div");
  document.body.append(root);
  t.after(async () => {
    act(() => render(null, root));
    await removeTestDom(win);
  });
  const clients = createClients(createRouterTransport(() => {}), { storage: null, clock: { now: () => 1 } });
  const messages: unknown[] = [];
  clients.inbox.send = async ({ message }) => {
    messages.push([message?.id, message?.deviceSeq]);
    return create(InboxSendResponseSchema, { receipt: { id: message?.id, state: ReceiptState.DELIVERED } });
  };
  const streams: AbortSignal[] = [];
  clients.sessions.watchConversation = async function* (request, options) {
    const signal = options!.signal!;
    streams.push(signal);
    yield create(SessionsWatchConversationResponseSchema, {
      transcript: request.id, seq: 1n, oldest, items: [{ kind: "prompt", text: "warm transcript", time: 1n }],
    });
    if (next) {
      await next;
      yield create(SessionsWatchConversationResponseSchema, {
        transcript: request.id, seq: 2n, items: [{ kind: "reply", text: "background update", time: 2n }],
      });
    }
    if (!signal.aborted) await new Promise<void>(resolve => signal.addEventListener("abort", () => resolve()));
  };
  const tabs = [tab("one"), tab("two")];
  const app = { rows: [row], now: 1, clients };
  function view(index: number, selected: number): ViewContext {
    const tab = tabs[index];
    const pane = tab.panes[0];
    return {
      app, tab, pane,
      owner: selected === index ? { window: "w", tab: tab.id, pane: pane.id, selection: 1 } : null,
      window: { id: "w", tabs, selected: tabs[selected].id, recent: [], pins: [] },
      bridge: { scope: { ...profile, window: "w" }, invoke: async () => assert.fail(), subscribe: () => assert.fail() },
      history: { back() {}, forward() {}, address: { view: "inbox", entry: null }, onAddress() {} },
      onReading(anchor) { pane.anchor = anchor; }, onDraft(text, observed) { setPaneDraft(pane, text, observed); },
      onRename() {}, onDelivery() {},
    };
  }
  const draw = async (selected: number, suspended = false) => {
    act(() => {
      render(<>{tabs.map((tab, index) =>
        <DesktopContext.Provider key={tab.id} value={view(index, selected)}><App {...app} suspended={suspended} /></DesktopContext.Provider>
      )}</>, root);
    });
    await act(async () => { await Promise.resolve(); });
  };
  const input = () => root.querySelector<HTMLTextAreaElement>("[data-retained]:not([hidden]) .dock-input textarea")!;
  return { root, app, tabs, draw, streams, messages, input, view };
}

test("DesktopRestore delayed and reused targets", async t => {
  const { app, tabs, root, draw } = fixture(t);
  const begin = desktopRowReads();
  const delayed = begin();
  const retry = begin();
  assert.ok(retry({ complete: true, seq: 3n }));
  assert.ok(!delayed({ complete: true, seq: 3n }));
  assert.ok(!begin()({ complete: true, seq: 2n }));
  const pane = tabs[0].panes[0];
  const original: Row = { ...row, key: "pane:host:%2", kind: "pane", id: "%2" };
  pane.target = rowTarget(original);
  const reused = { ...original, archiveId: "b" };
  app.rows = [reused];
  assert.equal(restoreConversation(pane, { ...app, rowsComplete: false }).availability, "pending");
  await draw(0);
  assert.match(root.textContent!, /Conversation unavailable/);
  assert.equal(root.querySelectorAll(".dock-input").length, 0);
  app.rows = [reused, row];
  await draw(0);
  assert.deepEqual(restoreConversation(pane, app), { availability: "ready", row });
  assert.equal(root.querySelector("textarea")?.value, "draft-one");
  pane.target = rowTarget({ ...original, archiveId: "" });
  assert.equal(restoreConversation(pane, { ...app, rows: [original] }).availability, "missing");
});

test("Desktop readers page through retained groups before fetching older history", async t => {
  const { root, view } = fixture(t);
  const desktop = view(0, 0);
  let requests = 0;
  let handle: ReaderHandle | null = null;
  const props = {
    desktop, seenAt: 1000, open: false, onOlder: () => requests++,
    register: (next: ReaderHandle | null) => { handle = next; },
  };
  const delta = (first: number, length: number) => create(SessionsWatchConversationResponseSchema, {
    transcript: "a", oldest: 1n, items: Array.from({ length }, (_, i) => ({
      kind: "reply", time: BigInt(i + first), text: `entry-${i + first}.`,
    })),
  });
  let conversation = applyDelta(null, delta(1, 350));
  const draw = (query = "") => act(() => {
    const find = { query, matches: findMatches(conversation.items, query), current: 0 };
    render(<Reader {...props} conversation={conversation} find={find} />, root);
  });
  render(<Reader {...props} conversation={null} />, root);
  const reader = root.querySelector<HTMLElement>(".reader")!;
  Object.defineProperties(reader, {
    clientHeight: { value: 400 },
    scrollHeight: { get: () => reader.children.length * 100 },
  });
  await draw();
  const size = reader.children.length;
  assert.ok(size < 350);
  assert.match(reader.textContent!, /entry-350\./);
  assert.doesNotMatch(reader.textContent!, /entry-1\./);
  const top = () => act(() => {
    reader.scrollTop = 0;
    reader.dispatchEvent(new Event("scroll"));
  });
  const first = reader.firstElementChild!;
  await top();
  assert.ok(reader.children.length > size);
  assert.equal(reader.children[reader.scrollTop / 100] === first, true);
  assert.equal(requests, 0);
  const offset = reader.scrollTop;
  conversation = applyDelta(conversation, delta(351, 20));
  await draw();
  assert.equal(reader.scrollTop, offset);
  assert.equal(reader.children[offset / 100] === first, true);
  await act(() => handle?.followLatest());
  assert.equal(reader.children.length, size);
  assert.match(reader.textContent!, /entry-370\./);
  await draw("entry-1.");
  assert.equal(reader.querySelector("mark.current")?.textContent, "entry-1.");
  await top();
  assert.equal(desktop.pane.anchor, null);
  await draw();
  assert.equal(reader.children.length, size, "Find did not leave the transcript expanded");
  await act(() => handle?.followLatest());
  while (!reader.textContent!.includes("entry-1.")) {
    const count = reader.children.length;
    await top();
    assert.ok(reader.children.length > count);
  }
  assert.equal(requests, 0);
  await top();
  assert.equal(requests, 1);
});

test("DesktopRestore drafts and anchors", async t => {
  const { tabs, draw, input, root } = fixture(t);
  await draw(0);
  const box = input();
  assert.equal(box.value, "draft-one");
  act(() => {
    box.value = "edited";
    box.dispatchEvent(new Event("input", { bubbles: true }));
  });
  const reader = root.querySelector<HTMLElement>(".reader")!;
  const item = reader.querySelector<HTMLElement>("[data-entry]")!;
  assert.ok(item, reader.innerHTML);
  Object.defineProperty(reader, "scrollHeight", { value: 1500 });
  reader.scrollTop = 23;
  item.getBoundingClientRect = () => new window.DOMRect(0, -23, 100, 90);
  act(() => { reader.dispatchEvent(new Event("scroll")); });
  assert.deepEqual(tabs[0].panes[0].anchor, { entry: item.dataset.entry, offset: -23 });
  assert.equal(tabs[0].panes[0].draft, "edited");
  await draw(1);
  assert.equal(input().value, "draft-two");
  assert.equal(tabs[1].panes[0].anchor, null);
  act(() => render(null, root));
  await draw(0);
  assert.equal(input().value, "edited");
  assert.equal(root.querySelector(".reader")?.scrollTop, 23);
});

test("DesktopRestore single delivery", async t => {
  const { draw, app, messages } = fixture(t);
  await draw(0);
  await draw(1);
  assert.equal(messages.length, 0);
  const outbox = app.clients.outbox;
  const locks = { request: async (_name: string, run: () => bigint) => run() } as LockManager;
  outbox.coordinate(locks);
  const body = { case: "say" as const, value: create(SayRequestSchema, { id: "a", text: "draft-two", promptId: "p" }) };
  const sending = outbox.send(body, "p");
  await Promise.all([sending, outbox.send(body, "p"), draw(0)]);
  assert.deepEqual(messages, [["p", 1n]]);
});

test("Field suspends even already hidden readers and resumes their watches on exit", async t => {
  const { draw, streams } = fixture(t);
  await draw(1);
  assert.equal(streams.length, 2);
  await draw(1, true);
  assert.ok(streams.every(signal => signal.aborted));
  await draw(1);
  assert.equal(streams.filter(signal => !signal.aborted).length, 2);
});

test("DesktopRestore paint before response", async t => {
  const { root, draw, input, streams } = fixture(t);
  await draw(0);
  const box = input();
  await draw(1);
  assert.ok(box.closest("[hidden]"));
  assert.notEqual(document.activeElement === box, true);
  await draw(0);
  assert.ok(input() === box);
  assert.match(root.querySelector("[data-retained=one] .reader")!.textContent!, /warm transcript/);
  assert.equal(streams.length, 2);
});

test("A short background transcript asks for older pages when first selected", async t => {
  const { app, draw } = fixture(t, undefined, 1n);
  let requests = 0;
  app.clients.sessions.older = () => {
    requests++;
    return new Promise(() => {});
  };
  await draw(0);
  assert.equal(requests, 1);
  await draw(1);
  assert.equal(requests, 2);
});

test("Hidden streams stay warm and draw their latest messages on selection", async t => {
  let send!: () => void;
  const next = new Promise<void>(resolve => { send = resolve; });
  const { root, streams, draw } = fixture(t, next);
  await draw(0);
  const text = (id: string) => root.querySelector("[data-retained=" + id + "] .reader")!.textContent!;
  assert.match(text("two"), /warm transcript/);
  await draw(1);
  await act(async () => { send(); await next; });
  await draw(1);
  assert.doesNotMatch(text("one"), /background update/);
  assert.match(text("two"), /background update/);
  await draw(0);
  assert.match(text("one"), /background update/);
  assert.equal(streams.length, 2);
});

test("Switching retained readers releases obsolete conversation lists", async t => {
  const { app, tabs, draw, streams } = fixture(t);
  tabs.push(tab("three"), tab("four"));
  await draw(0);
  // Mark one refresh after mount. Once every pane has received newer data,
  // no reader should still reach that list through a previous render tree.
  class ListMarker {}
  app.rows = Object.assign([row], { marker: new ListMarker() });
  await draw(1);
  assert.equal(queryObjects(ListMarker, { format: "count" }), 1);
  app.rows = [row];
  for (const selected of [2, 3, 0, 1, 2, 3, 0]) await draw(selected);
  assert.equal(streams.length, tabs.length);
  assert.equal(queryObjects(ListMarker, { format: "count" }), 0);
});

test("DesktopRestore resource cleanup", async t => {
  const { root, draw, streams } = fixture(t);
  const added = t.mock.method(document, "addEventListener");
  const removed = t.mock.method(document, "removeEventListener");
  const balance = () => added.mock.calls.filter(call => call.arguments[0] === "keydown").length -
    removed.mock.calls.filter(call => call.arguments[0] === "keydown").length;
  for (const index of [0, 1, 0]) {
    await draw(index);
    assert.equal(balance(), 2); // One active App owns conversation seen and Escape.
    act(() => render(null, root));
    assert.equal(balance(), 0);
    assert.ok(streams.every(signal => signal.aborted));
    assert.equal(root.childElementCount, 0);
  }
  assert.equal(streams.length, 6);
});

test("DesktopRestore one device reader forwards receipts and hands off on close", async t => {
  mockTimers(t, ["setTimeout"]);
  let pending = Promise.resolve();
  const locks = {
    request(_key: string, _options: LockOptions, run: () => Promise<void>) {
      pending = pending.then(run);
      return pending;
    },
  } as LockManager;
  const signals: AbortSignal[] = [];
  const receipt = create(InboxTakeResponseSchema, {
    seq: 1n, item: { case: "receipt", value: { id: "pending", state: ReceiptState.DELIVERED } },
  });
  let delivered!: () => void;
  const forwarded = new Promise<void>(resolve => { delivered = resolve; });
  let switched!: () => void;
  const handoff = new Promise<void>(resolve => { switched = resolve; });
  const inbox: InboxClient = {
    async *take(_, options) {
      const signal = options!.signal!;
      signals.push(signal);
      if (signals.length === 1) yield receipt;
      else switched();
      if (!signal.aborted) await new Promise<void>(resolve => signal.addEventListener("abort", () => resolve()));
    },
    async ack() { return assert.fail("no clock advance"); },
  };
  const channels = new Set<BroadcastChannel>();
  function open(index: number) {
    const channel = {
      onmessage: null,
      close() { channels.delete(channel); },
      postMessage(data: unknown) {
        for (const c of channels) if (c !== channel) c.onmessage?.({ data } as MessageEvent);
      },
    } as BroadcastChannel;
    channels.add(channel);
    return watchInbox(inbox, null, new ConversationPlaces(), item => {
      if (index === 1 && item.item.case === "receipt" && item.item.value.id === "pending") delivered();
    }, undefined, { locks, channel });
  }
  const first = open(0);
  const second = open(1);
  await forwarded;
  assert.equal(signals.length, 1);
  first.stop();
  await handoff;
  assert.deepEqual(signals.map(signal => signal.aborted), [true, false]);
  second.stop();
  await pending;
  assert.equal(channels.size, 0);
});

test("A restored Shipper draft uses the original target and prompt after a mapping change", async t => {
  const { app, tabs, root, input, draw } = fixture(t);
  const pane = tabs[0].panes[0];
  pane.draftPromptId = "seen-a";
  const shipper = { ...row, serviceRole:"shipper", repositoryId:"mapped", archiveKind:"none" as const };
  app.rows = [{ ...shipper, id:"canonical", archiveId:"canonical", key:"session:canonical" }];
  const sent: unknown[] = [];
  app.clients.inbox.send = async ({message}) => {
    const say = message?.body?.case === "say" && message.body.value;
    sent.push(say && [say.id, say.text, say.observedPromptId]);
    return create(InboxSendResponseSchema, { receipt: { id:message?.id, state:ReceiptState.DELIVERED } });
  };
  for (const id of ["canonical", row.id]) {
    const requested: unknown[] = [];
    app.clients.sessions.watchConversation = async function* (request, options) {
      requested.push(request.id);
      const signal = options!.signal!;
      yield create(SessionsWatchConversationResponseSchema, {
        transcript: request.id, seq: 1n, state:{session:{id, serviceRole:"shipper", repositoryId:"mapped"}},
        items:[{kind:"prompt", promptId:"other", text:"What about B?"}, {kind:"reply", text:"Holding B."}],
      });
      if (!signal.aborted) await new Promise<void>(resolve => signal.addEventListener("abort", () => resolve()));
    };
    await draw(0);
    await act(turn);
    assert.deepEqual(requested, tabs.map(() => "a"));
    if (id !== row.id) {
      assert.equal(root.querySelectorAll(".dock-input").length, 0);
      act(() => render(null, root));
    }
  }
  const box = input();
  assert.ok(box, "an exact watch can recover an unlisted Shipper draft");
  assert.equal(box.value, pane.draft);
  act(() => {
    box.value += " edited";
    box.dispatchEvent(new Event("input", {bubbles:true}));
    box.dispatchEvent(new KeyboardEvent("keydown", {key:"Enter", bubbles:true}));
  });
  await until(t.signal, () => sent.length > 0, "original Shipper request", {step:() => act(turn)});
  assert.deepEqual(sent, [["a", "draft-one edited", "seen-a"]]);
  await until(t.signal, () => !pane.draft, "clear accepted draft", {step:() => act(turn)});
  assert.equal(pane.draftPromptId, undefined);
  await draw(0);
  assert.ok(input(), "keep the verified thread open for the reply");
});

test("DesktopRestore retries an unanswered Say from its saved pane without another copy of the draft", async (t) => {
  const { app, tabs, root, input, draw } = fixture(t);
  window.localStorage.setItem("vada.device", "desktop");
  const messages: unknown[] = [];
  const references: unknown[] = [];
  const restart = async (index: number) => {
    act(() => render(null, root));
    const clients = createClients(createRouterTransport(() => {}));
    clients.sessions.watchConversation = app.clients.sessions.watchConversation;
    clients.inbox.send = async ({ message }) => {
      messages.push([message?.id, message?.deviceSeq, message?.body]);
      const say = message?.body?.case === "say" && message.body.value;
      references.push(say && [say.id, say.observedPromptId]);
      throw new Error("lost reply");
    };
    app.clients = clients;
    await draw(index);
  };
  const send = async () => {
    const before = messages.length;
    await act(async () => {
      input().dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true }));
    });
    await until(t.signal, () => messages.length > before, "Say request", { step: () => act(turn) });
  };
  app.rows = [{ ...row, serviceRole:"shipper", repositoryId:"early" }];
  tabs[0].panes[0].draftPromptId = "first";
  tabs[1].panes[0].draft = "draft-one";
  await restart(0);
  await send();
  const storage = window.localStorage;
  const values = Array.from({ length: storage.length }, (_, i) => storage.getItem(storage.key(i)!)!);
  assert.ok(values.every((value) => !value.includes("draft-one")));
  app.rows = [{ ...app.rows[0], repositoryId:"verified", project:"/root", host:"other" }];
  await restart(1);
  assert.equal(messages.length, 1);
  await send();
  assert.notDeepEqual(messages[1], messages[0]);
  await restart(0);
  await send();
  assert.deepEqual(messages[2], messages[0]);
  assert.deepEqual(references, [["a", "first"], ["a", ""], ["a", "first"]]);
  tabs[0].panes[0].draft = "draft-one ";
  await restart(0);
  await send();
  assert.notDeepEqual(messages[3], messages[0]);
});

test("An open Shipper keeps its watch and reply when only the canonical ID is listed", async t => {
  const { app, tabs, draw, root, input } = fixture(t);
  tabs.splice(1);
  tabs[0].panes[0].draft = "";
  const shipper = { ...row, serviceRole: "shipper", archiveKind: "none" as const };
  app.rows = [shipper];
  const watches: string[] = [];
  app.clients.sessions.watchConversation = async function* ({id}, options) {
    watches.push(id!);
    yield create(SessionsWatchConversationResponseSchema, {
      transcript: id, seq: 1n, state: { session: { id, serviceRole: "shipper" } },
      items: [{ kind: "reply", text: "Still held." }],
    });
    const signal = options!.signal!;
    if (!signal.aborted) await new Promise<void>(resolve => signal.addEventListener("abort", () => resolve()));
  };
  await draw(0);
  await act(turn);
  const box = input();
  assert.ok(box);
  app.rows = [{ ...shipper, id: "canonical", archiveId: "canonical", key: "session:canonical" }];
  await draw(0);
  await act(turn);
  assert.match(root.textContent!, /Still held/);
  assert.equal(input() === box, true);
  assert.deepEqual(watches, ["a"]);
});

test("A saved unlisted Shipper without a draft uses one exact watch through the next reply", async t => {
  const { app, tabs, draw, root, input } = fixture(t);
  tabs.splice(1);
  tabs[0].panes[0].draft = "";
  app.rows = [];
  const watches: AbortSignal[] = [];
  let reply!: () => void;
  const next = new Promise<void>(resolve => { reply = resolve; });
  app.clients.sessions.watchConversation = async function* ({id}, options) {
    const signal = options!.signal!;
    watches.push(signal);
    yield create(SessionsWatchConversationResponseSchema, {
      transcript: id, seq: 1n, state: { session: { id, serviceRole: "shipper" } },
      items: [{ kind: "prompt", text: "Why held?" }],
    });
    await next;
    yield create(SessionsWatchConversationResponseSchema, {
      transcript: id, seq: 2n, items: [{ kind: "reply", text: "Waiting for review." }],
    });
    if (!signal.aborted) await new Promise<void>(resolve => signal.addEventListener("abort", () => resolve()));
  };
  await draw(0);
  await act(turn);
  assert.ok(input());
  assert.match(root.textContent!, /Why held/);
  await act(async () => { reply(); await turn(); });
  assert.match(root.textContent!, /Waiting for review/);
  assert.equal(watches.length, 1);
  assert.equal(watches[0].aborted, false);
  act(() => render(null, root));
  assert.ok(watches[0].aborted);
});

test("Restoring the same words about another Shipper answer leaves the old request behind", async t => {
  const { app, tabs, root, input, draw } = fixture(t);
  tabs.splice(1);
  const pane = tabs[0].panes[0];
  window.localStorage.setItem("vada.device", "desktop");
  app.rows = [{ ...row, serviceRole: "shipper" }];
  const sent: unknown[] = [];
  for (const observed of ["A", "B"]) {
    pane.draftPromptId = observed;
    const clients = createClients(createRouterTransport(() => {}));
    clients.sessions.watchConversation = app.clients.sessions.watchConversation;
    clients.inbox.send = async ({ message }) => {
      const say = message?.body?.case === "say" && message.body.value;
      sent.push(say && say.observedPromptId);
      throw new Error("lost reply");
    };
    app.clients = clients;
    await draw(0);
    const count = sent.length;
    await act(async () => {
      input().dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true }));
    });
    await until(t.signal, () => sent.length > count, "Shipper request", { step: () => act(turn) });
    act(() => render(null, root));
  }
  assert.deepEqual(sent, ["A", "B"]);
});

test("Find keeps a visible Shipper answer eligible for a follow-up and excludes an offscreen match", async t => {
  const { root, view } = fixture(t);
  const conversation = applyDelta(null, create(SessionsWatchConversationResponseSchema, {
    transcript: "a", seq: 1n, state: { session: { id: "a", serviceRole: "shipper" } },
    items: [{ kind: "prompt", promptId: "why", text: "Why held?" },
      { kind: "reply", text: "Waiting for review." }],
  }));
  const find = { query: "review", matches: findMatches(conversation.items, "review"), current: 0 };
  let handle!: ReaderHandle;
  await act(() => render(<Reader desktop={view(0, 0)} conversation={conversation} seenAt={1000} open={false}
    find={find} register={value => { if (value) handle = value; }} />, root));
  const reader = root.querySelector<HTMLElement>(".reader")!;
  const answer = reader.querySelector<HTMLElement>(".reply")!;
  assert.equal(answer.querySelector("mark")?.textContent, "review");
  reader.getBoundingClientRect = () => new window.DOMRect(0, 0, 500, 300);
  answer.getBoundingClientRect = () => new window.DOMRect(10, 100, 300, 80);
  const reference = () => observedPrompt({ ...row, serviceRole: "shipper" }, handle.visibleReply());
  assert.equal(reference(), "why");
  answer.getBoundingClientRect = () => new window.DOMRect(10, -100, 300, 80);
  assert.equal(reference(), "");
});

test("Moved unselected split keeps its draft and hands focus and sends to the unique new address", async t => {
  const { app, tabs, root, view, streams } = fixture(t);
  document.hasFocus = () => true;
  const pair = tabs[0];
  const right = tabs[1].panes[0];
  pair.panes.push(right);
  tabs.splice(1);
  const original: Row = { ...row, key: "pane:host:%2", kind: "pane", id: "%2", archiveId: "b" };
  right.target = rowTarget(original);
  const moved = { ...original, host: "next", id: "%7", key: "pane:next:%7" };
  const watches: [string | undefined, string | undefined, AbortSignal][] = [];
  app.clients.panes.watchConversation = async function* (request, options) {
    const signal = options!.signal!;
    watches.push([request.host, request.pane, signal]);
    yield create(WatchConversationResponseSchema, {
      transcript: "same", seq: 1n, state: { pane: { vadaId: "b" } },
      items: [{ kind: "reply", text: "moved transcript" }],
    });
    if (!signal.aborted) await new Promise<void>(resolve => signal.addEventListener("abort", () => resolve()));
  };
  const sent: unknown[] = [];
  app.clients.inbox.send = async ({ message }) => {
    const value = message?.body?.case === "sendText" && message.body.value;
    sent.push(value && [value.host, value.pane, value.expectedSession, value.text]);
    return create(InboxSendResponseSchema, { receipt: { id: message?.id, state: ReceiptState.DELIVERED } });
  };
  const show = async () => {
    await act(async () => {
      render(<>{pair.panes.map(pane => {
        const base = view(0, 0);
        const owner = { ...base.owner!, pane: pair.selectedPane };
        return <DesktopContext.Provider key={pane.id} value={{ ...base, pane, owner,
          onReading(anchor) { pane.anchor = anchor; }, onDraft(text) { setPaneDraft(pane, text); } }}>
          <App {...app} />
        </DesktopContext.Provider>;
      })}</>, root);
      await turn();
    });
    await act(turn);
  };
  app.rows = [row, original];
  pair.selectedPane = right.id;
  await show();
  const reader = () => root.querySelector<HTMLElement>("[data-retained=two] .reader")!;
  const item = reader().querySelector<HTMLElement>("[data-entry]")!;
  Object.defineProperty(reader(), "scrollHeight", { value: 1500 });
  reader().scrollTop = 23;
  item.getBoundingClientRect = () => new window.DOMRect(0, -23, 100, 90);
  act(() => { reader().dispatchEvent(new Event("scroll")); });
  assert.deepEqual(right.anchor, { entry: item.dataset.entry, offset: -23 });
  pair.selectedPane = pair.panes[0].id;
  await show();
  assert.equal(restoreConversation(right, { ...app, rows: [original, moved] }).availability, "missing");
  app.rows = [row, { ...original, archiveId: "other" }, moved];
  await show();
  const boxes = () => Array.from(root.querySelectorAll<HTMLTextAreaElement>(".dock-input textarea"));
  const [peer, draft] = boxes();
  assert.equal(draft.value, "draft-two");
  assert.ok(document.activeElement === peer);
  pair.selectedPane = right.id;
  await show();
  assert.ok(document.activeElement === draft);
  assert.equal(reader().scrollTop, 23);
  assert.ok(boxes()[0] === peer && boxes()[1] === draft);
  assert.equal(streams.length, 1);
  assert.deepEqual(watches.map(([host, pane, signal]) => [host, pane, signal.aborted]),
    [["host", "%2", true], ["next", "%7", false]]);
  await act(async () => { draft.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true })); });
  await until(t.signal, () => sent.length > 0, "moved send", { step: () => act(turn) });
  assert.deepEqual(sent, [["next", "%7", "b", "draft-two"]]);
});
