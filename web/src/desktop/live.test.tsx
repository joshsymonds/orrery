import assert from "node:assert/strict";
import { test } from "node:test";
import { create } from "@bufbuild/protobuf";
import { createRouterTransport } from "@connectrpc/connect";
import { render } from "preact";
import { act } from "preact/test-utils";
import { App } from "../app";
import { createClients } from "../client";
import { HostStatusResponseSchema, PaneSchema, PanesListResponseSchema, WatchConversationResponseSchema } from "../gen/vada/v1/vada_pb";
import { rowsFrom } from "../rows";
import { installTestDom, removeTestDom } from "../testdom";
import { start } from "../main";
import { mockTimers } from "../testclock";
import { turn, until } from "../testwait";
import { fixture } from "./fixture";
import { DesktopContext, type ViewContext } from "./context";
import { rowTarget, type Pane } from "./contracts";
import { readyReader } from "./focus";
import { bindLivePane, restoreConversation } from "./restore";

const source = create(PaneSchema, { id: "%3", host: "box", claudeSession: "first", session: "work" });
const live = { ...rowsFrom([source], [])[0], liveIdentity: source.claudeSession };
function setup() {
  const pane: Pane = { id: "local", target: rowTarget(live), availability: "ready", draft: "", anchor: null,
    source: "solid", opacity: 1 };
  const clients = createClients(createRouterTransport(() => {}));
  return { pane, app: { clients, now: 1, rows: [live] } };
}

test("Only an explicit bare pane opening survives unchanged snapshots", () => {
  for (const update of [{ rows: [] }, { host: null }, { rowsComplete: false }, { rows: [live, live] },
    { rows: [{ ...live, unreachable: true }] }, { rows: [{ ...live, archiveId: "linked" }] },
    { rows: [{ ...live, liveIdentity: "second" }] }]) {
    const { pane, app } = setup();
    assert.equal(restoreConversation(pane, app).availability, "missing");
    assert.equal(bindLivePane({ ...pane, draft: "old" }, live, app), false);
    assert.ok(bindLivePane(pane, live, app));
    assert.equal(restoreConversation(structuredClone(pane), { ...app, rows: [{ ...live, label: "new" }] }).availability, "ready");
    assert.notEqual(restoreConversation(pane, { ...app, ...update }).availability, "ready");
    assert.equal(restoreConversation(pane, app).availability, "missing");
  }
});

test("A live opening cannot follow another address or client even with the same transcript", () => {
  const { pane, app } = setup();
  const other = { ...live, host: "other", key: "pane:other:%3" };
  app.rows.push(other);
  assert.equal(bindLivePane(pane, other, app), false);
  assert.ok(bindLivePane(pane, live, app));
  assert.equal(restoreConversation(pane, setup().app).availability, "missing");
  assert.equal(restoreConversation({ ...pane, target: rowTarget(other) }, app).availability, "missing");
});

test("A linked pane's composer never focuses a replacement at the same address", () => {
  const { pane } = setup();
  pane.target = rowTarget({ ...live, archiveId: "a" });
  assert.equal(readyReader({ pane } as ViewContext, { ...live, archiveId: "b" }), false);
});

for (const disconnect of [false, true]) test("Live reader retires on " + (disconnect ? "watch EOF" : "stream reuse"), async t => {
  const dom = installTestDom();
  const root = document.createElement("div");
  document.body.append(root);
  t.after(async () => {
    act(() => render(null, root));
    await removeTestDom(dom);
  });
  const { pane, app } = setup();
  const tab = { id: "tab", copy: "copy", selectedPane: pane.id, panes: [pane], divider: 0.5, label: null, accent: null };
  let saved = "";
  const view: ViewContext = {
    app, tab, pane, window: { id: "w", tabs: [tab], selected: tab.id, recent: [], pins: [] },
    owner: { window: "w", tab: tab.id, pane: pane.id, selection: 1 },
    bridge: { scope: { window: "w", service: "test", profile: "test" }, invoke: async () => assert.fail(), subscribe: () => assert.fail() },
    history: { back() {}, forward() {}, address: { view: "inbox", entry: null }, onAddress() {} },
    onReading() {}, onDraft(text) { saved = text; }, onRename() {}, onDelivery() {},
  };
  let release!: () => void;
  const next = new Promise<void>(resolve => { release = resolve; });
  const watches: AbortSignal[] = [];
  const sends: unknown[] = [];
  app.clients.inbox.send = async request => {
    sends.push(request);
    throw new Error("unsafe bare send");
  };
  app.clients.panes.watchConversation = async function* (_, options) {
    watches.push(options!.signal!);
    yield create(WatchConversationResponseSchema, { transcript: "a", seq: 1n, state: { pane: source },
      items: [{ kind: "reply", text: "original reply" }] });
    await next;
    if (disconnect) return;
    yield create(WatchConversationResponseSchema, { transcript: "a", seq: 2n,
      state: { pane: { ...source, claudeSession: "new" } }, items: [{ kind: "reply", text: "wrong" }] });
    // EOF would retire even a reader that accepted the replacement.
    const signal = options!.signal!;
    if (!signal.aborted) await new Promise<void>(resolve => signal.addEventListener("abort", () => resolve()));
  };
  const draw = async () => {
    await act(() => render(<DesktopContext.Provider value={view}><App {...app} /></DesktopContext.Provider>, root));
    await act(turn);
  };
  assert.ok(bindLivePane(pane, live, app));
  await draw();
  assert.match(root.textContent!, /original reply/);
  Object.assign(app, { rowsComplete: false, panesComplete: true, rows: [{ ...live }] });
  await draw();
  assert.match(root.textContent!, /original reply/);
  assert.deepEqual(watches.map(signal => signal.aborted), [false]);
  Object.assign(app, { rowsComplete: true, panesComplete: true });
  await draw();
  const box = root.querySelector<HTMLTextAreaElement>(".dock-input textarea")!;
  act(() => {
    box.value = "mine";
    box.dispatchEvent(new Event("input", { bubbles: true }));
  });
  await act(async () => {
    box.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true }));
    await turn();
  });
  assert.equal(saved, "mine");
  assert.deepEqual(sends, []);
  await act(async () => { release(); await turn(); });
  assert.equal(root.querySelector<HTMLTextAreaElement>("textarea[readonly]")?.value, "mine");
  pane.draft = saved;
  app.rows = [{ ...live }];
  await draw();
  assert.ok(!root.querySelector(".dock-input"));
  assert.equal(root.querySelector("textarea")?.value, "mine");
  assert.doesNotMatch(root.textContent!, /wrong/);
  assert.deepEqual(watches.map(signal => signal.aborted), [true]);
});

test("Desktop owner switch evicts old rows before rendering and fences an outstanding poll", async t => {
  mockTimers(t, ["setInterval"]);
  const dom = installTestDom();
  const root = document.createElement("div");
  const { bridge, app: { clients } } = fixture();
  let ownerScope = "first";
  let held = false;
  let release!: () => void;
  const gate = new Promise<void>(resolve => { release = resolve; });
  clients.host.status = async () => create(HostStatusResponseSchema, { ownerScope });
  clients.panes.list = async () => {
    const label = ownerScope;
    if (held && label === "first") await gate;
    return create(PanesListResponseSchema, { panes: [{ ...source, label }] });
  };
  const seen = new Set<string>();
  const stop = start(root, clients, 5000, 1000, window, undefined, {
    bridge, restore(_pane, inputs) {
      const row = inputs.rows.find(item => item.key === live.key);
      seen.add([inputs.host?.ownerScope, row?.label, row?.liveIdentity].join("/"));
      return { availability: "pending" };
    },
  });
  t.after(async () => {
    release();
    stop();
    await removeTestDom(dom);
  });
  await until(t.signal, () => seen.has("first/first/first"), "first inventory", { step: turn });
  held = true;
  t.mock.timers.tick(5000);
  await act(turn);
  ownerScope = "second";
  t.mock.timers.tick(5000);
  await act(turn);
  release();
  await act(turn);
  assert.ok(!seen.has("second/first/first"), [...seen].join(", "));
  assert.ok(seen.has("second/second/first"), [...seen].join(", "));
});

test("A partial session list preserves a verified pane, but a failed pane list retires it", () => {
  const { pane, app } = setup();
  const partial = { ...app, rowsComplete: false, panesComplete: true, listFailed: true };
  assert.ok(bindLivePane(pane, live, app));
  assert.equal(restoreConversation(pane, partial).availability, "ready");
  assert.ok(bindLivePane({ ...pane, id: "another" }, live, partial));
  const stale = { ...app, panesComplete: false };
  assert.equal(restoreConversation(pane, stale).availability, "missing");
  assert.equal(restoreConversation(pane, app).availability, "missing");
});
