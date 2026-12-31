import assert from "node:assert/strict";
import { test, type TestContext } from "node:test";
import { create } from "@bufbuild/protobuf";
import { createRouterTransport } from "@connectrpc/connect";
import { render } from "preact";
import { act } from "preact/test-utils";
import { App } from "../app";
import { createClients } from "../client";
import { HostStatusResponseSchema, MarkSeenResponseSchema, PaneSchema, WatchConversationResponseSchema } from "../gen/vada/v1/vada_pb";
import { rowsFrom } from "../rows";
import { mockTimers } from "../testclock";
import { installTestDom, removeTestDom } from "../testdom";
import { turn, until } from "../testwait";
import { DesktopContext, type ViewContext } from "./context";
import { rowTarget } from "./contracts";
import { bindLivePane } from "./restore";
import { renderClient } from "../fieldworkspace";
import { fixture } from "./fixture";
import { newTab } from "./tabs";

function setup(t: TestContext, vadaId = "") {
  mockTimers(t, ["Date", "setTimeout", "setInterval"]);
  const dom = installTestDom();
  document.hasFocus = () => true;
  const root = document.createElement("div");
  document.body.append(root);
  t.after(async () => {
    act(() => render(null, root));
    await removeTestDom(dom);
  });
  const source = create(PaneSchema, { host: "box", id: "%3", session: "work", changed: 10n, claudeSession: "first", vadaId });
  const row = { ...rowsFrom([source], [])[0], liveIdentity: source.claudeSession, unseen: true };
  const tab = newTab(rowTarget(row), []);
  const pane = tab.panes[0];
  const clients = createClients(createRouterTransport(() => {}));
  clients.panes.markSeen = async () => create(MarkSeenResponseSchema);
  const views: unknown[] = [];
  const local: string[] = [];
  const app = { clients, rows: [row], now: 1 };
  if (!vadaId) assert.ok(bindLivePane(pane, row, app));
  const watches: AbortSignal[] = [];
  clients.panes.watchConversation = async function* (request, options) {
    const signal = options!.signal!;
    watches.push(signal);
    yield create(WatchConversationResponseSchema, {
      transcript: "same", seq: 1n, state: { pane: { ...source, id: request.pane!, host: request.host! } },
      items: [{ kind: "reply", text: "original reply" }],
    });
    if (!signal.aborted) await new Promise<void>(resolve => signal.addEventListener("abort", () => resolve()));
  };
  const draw = async (selected = true, ownerScope = "owner") => {
    const host = create(HostStatusResponseSchema, { host: "box", ownerScope });
    const view: ViewContext = {
      app, tab, pane, window: { id: "w", tabs: [tab], selected: selected ? tab.id : "other", recent: [], pins: [] },
      owner: selected ? { window: "w", tab: tab.id, pane: pane.id, selection: 1 } : null,
      bridge: { scope: { window: "w", service: "test", profile: "test" }, invoke: async () => assert.fail(), subscribe: () => assert.fail() },
      history: { back() {}, forward() {}, address: { view: "inbox", entry: null }, onAddress() {} },
      // The native snapshot has not echoed the latest edits yet.
      onReading() {}, onDraft() {}, onRename() {}, onDelivery() {},
    };
    act(() => render(<DesktopContext.Provider value={view}>
      <App {...app} host={host} onViewing={v => views.push(v.value)} onSeen={r => local.push(r.liveIdentity!)} />
    </DesktopContext.Provider>, root));
    await act(turn);
  };
  return { app, row, draw, views, root, watches, pane, tab, local, source };
}

test("Retiring the selected live reader clears its presence", async t => {
  const { app, draw, views, root } = setup(t);
  await draw();
  assert.equal(views.at(-1), "%3");
  app.rows = [];
  await draw();
  assert.match(root.textContent!, /Conversation unavailable/);
  assert.equal(views.at(-1), undefined);
});

test("A hidden retirement leaves the selected reader’s presence alone", async t => {
  const { app, draw, views } = setup(t);
  await draw();
  await draw(false);
  views.length = 0;
  app.rows = [];
  await draw(false);
  assert.deepEqual(views, []);
});

test("a listed live pane cannot mark a replacement seen while the first snapshot is delayed", async t => {
  const { app, draw, local, source, root } = setup(t);
  const calls: unknown[] = [];
  app.clients.panes.markSeen = async request => {
    calls.push(request);
    return create(MarkSeenResponseSchema);
  };
  let release!: () => void;
  const held = new Promise<void>(resolve => { release = resolve; });
  app.clients.panes.watchConversation = async function* (_, options) {
    await held;
    yield create(WatchConversationResponseSchema, {
      transcript: "same", seq: 1n, state: { pane: { ...source, claudeSession: "replacement" } },
    });
    const signal = options!.signal!;
    if (!signal.aborted) await new Promise<void>(resolve => signal.addEventListener("abort", () => resolve()));
  };
  await draw();
  document.dispatchEvent(new Event("pointerdown"));
  await act(async () => { t.mock.timers.tick(1001); await turn(); });
  await act(async () => { release(); await turn(); });
  assert.match(root.textContent!, /Conversation unavailable/);
  assert.deepEqual(calls, []);
  assert.deepEqual(local, []);
});

const liveRequest = { host: "box", live: { pane: "%3", claudeSession: "first", changed: 10n } };

async function pendingRead(t: TestContext, failure = "refused", reader = setup(t)) {
  const { app, draw } = reader;
  const calls: unknown[] = [];
  let release!: () => void;
  const held = new Promise<void>(resolve => { release = resolve; });
  app.clients.panes.markSeen = async request => {
    calls.push(request);
    if (calls.length > 1) return create(MarkSeenResponseSchema);
    await held;
    if (failure === "refused") throw new Error("changed");
    return create(MarkSeenResponseSchema, { queued: true });
  };
  await draw();
  document.dispatchEvent(new Event("pointerdown"));
  await act(async () => { t.mock.timers.tick(1001); await turn(); });
  assert.deepEqual(calls, [liveRequest]);
  const fail = () => act(async () => { release(); await turn(); });
  return { ...reader, calls, fail };
}

for (const failure of ["refused", "queued"]) {
  for (const order of ["before", "after", "without"]) {
    test(`A ${failure} live read ${order} a seen refresh offers Retry until confirmed`, async t => {
      const { app, row, draw, local, root, calls, fail } = await pendingRead(t, failure);
      const refresh = async () => {
        app.rows = [{ ...row, seen: row.changed, unseen: false }];
        await draw();
      };
      if (order === "after") await refresh();
      await fail();
      if (order === "before") await refresh();
      assert.deepEqual(local, []);
      assert.match(root.textContent!, /could not mark seen.*Retry/);
      await act(async () => { root.querySelector<HTMLButtonElement>('[role=alert] button')!.click(); await turn(); });
      assert.deepEqual(calls, [liveRequest, liveRequest]);
      assert.deepEqual(local, ["first"]);
      assert.doesNotMatch(root.textContent!, /could not mark seen|Retry/);
    });
  }
}

test("A late live failure cannot offer Retry on the next verified activity", async t => {
  const reader = setup(t);
  let advance!: () => void;
  const next = new Promise<void>(resolve => { advance = resolve; });
  reader.app.clients.panes.watchConversation = async function* (_, options) {
    const pane = reader.source;
    yield create(WatchConversationResponseSchema, { transcript: "same", seq: 1n, state: { pane } });
    await next;
    yield create(WatchConversationResponseSchema, {
      transcript: "same", seq: 2n, state: { pane: { ...pane, changed: 11n } },
      items: [{ kind: "reply", text: "next activity" }],
    });
    const signal = options!.signal!;
    if (!signal.aborted) await new Promise<void>(resolve => signal.addEventListener("abort", () => resolve()));
  };
  const { app, row, draw, local, root, calls, fail } = await pendingRead(t, "refused", reader);
  app.rows = [{ ...row, changed: 11 }];
  await draw();
  await act(async () => { advance(); await turn(); });
  assert.match(root.textContent!, /next activity/);
  await fail();
  assert.doesNotMatch(root.textContent!, /could not mark seen|Retry/);
  assert.deepEqual(local, []);
  await act(async () => { t.mock.timers.tick(1001); await turn(); });
  assert.deepEqual(calls, [liveRequest, { host: "box", live: { ...liveRequest.live, changed: 11n } }]);
});

for (const change of ["replacement", "durable", "owner"]) {
  test(`A late live failure cannot offer Retry in another reader (${change})`, async t => {
    const { app, row, draw, pane, source, root, calls, fail, local } = await pendingRead(t);
    if (change === "replacement") {
      source.claudeSession = "replacement";
      app.rows = [{ ...row, liveIdentity: source.claudeSession }];
      await draw();
      assert.match(root.textContent!, /Conversation unavailable/);
      assert.ok(bindLivePane(pane, app.rows[0], app));
    } else if (change === "durable") {
      source.vadaId = "durable";
      app.rows = [{ ...row, archiveId: source.vadaId }];
      pane.target = rowTarget(app.rows[0]);
    }
    await draw(true, change === "owner" ? "other" : "owner");
    assert.match(root.textContent!, /original reply/);
    await fail();
    assert.doesNotMatch(root.textContent!, /could not mark seen|Retry/);
    assert.deepEqual(local, []);
    assert.deepEqual(calls, [liveRequest]);
  });
}

for (const session of ["", "durable"]) test("Input and dwell mark a pane seen " +
  (session ? "with a durable guard" : "without an address-only write"), async t => {
  const { app, draw, root, local } = setup(t, session);
  const seen: unknown[] = [];
  app.clients.panes.markSeen = async request => {
    seen.push(request);
    return create(MarkSeenResponseSchema);
  };
  await draw();
  t.mock.timers.tick(1001);
  assert.deepEqual(seen, []);
  document.dispatchEvent(new Event("pointerdown"));
  t.mock.timers.tick(999);
  assert.deepEqual(seen, []);
  assert.deepEqual(local, []);
  await act(async () => { t.mock.timers.tick(1); await turn(); });
  assert.deepEqual(local, ["first"]);
  assert.deepEqual(seen, session ? [{ host: "box", pane: "%3", expectedSession: session }] : [liveRequest]);
  assert.doesNotMatch(root.textContent!, /could not mark seen/);
});

test("returning to the Field only clears the verified live occupant at the read timestamp", async t => {
  const { app, row, source, root } = setup(t);
  const { state, bridge } = fixture();
  Object.assign(state.windows[0], { tabs: [], selected: null });
  const host = create(HostStatusResponseSchema, { ownerScope: "owner", host: "box",
    hosts: [{ name: "box", reachable: true }] });
  app.clients.host.status = async () => host;
  const calls: unknown[] = [];
  app.clients.panes.markSeen = async request => {
    calls.push(request);
    return create(MarkSeenResponseSchema);
  };
  const draw = async (changed: number, liveIdentity = source.claudeSession) => {
    app.rows = [{ ...row, changed, liveIdentity }];
    await act(async () => {
      render(renderClient({ ...app, host, answered: true }, { bridge }), root);
      await turn();
    });
    await act(turn);
  };
  const marker = () => root.querySelector<HTMLElement>(".fp-node")!;
  const click = async (element: HTMLElement) => {
    await act(async () => { element.click(); await turn(); });
    await act(turn);
  };
  await draw(10);
  assert.match(marker().textContent!, /Unread/);
  await click(marker());
  await act(turn);
  assert.match(root.textContent!, /original reply/);
  document.dispatchEvent(new Event("pointerdown"));
  await act(async () => { t.mock.timers.tick(1001); await turn(); });
  await click(root.querySelector<HTMLElement>("[data-home] [role=tab]")!);
  assert.doesNotMatch(marker().textContent!, /Unread/);
  await draw(11);
  assert.match(marker().textContent!, /Unread/);
  await draw(10, "replacement");
  assert.match(marker().textContent!, /Unread/);
  assert.deepEqual(calls, [liveRequest]);
});

test("A verified bare read reaches another open Field and survives reload in just this scope", async t => {
  let peer: HTMLElement;
  t.after(() => act(() => render(null,peer)));
  const { app, row, root } = setup(t);
  const host = create(HostStatusResponseSchema, { ownerScope:"owner", host:"box",
    hosts:[{name:"box",reachable:true}] });
  app.rows = [{...row,changed:10}];
  peer = document.body.appendChild(document.createElement("div"));
  const mount = async (node: HTMLElement, scope = {}, ownerScope = host.ownerScope) => {
    const {bridge,state} = fixture({window:node === peer ? "right" : "left",
      profile:"fixture",service:"https://fixture.test",...scope});
    Object.assign(state.windows[0], {tabs:[],selected:null});
    const status = {...host,ownerScope};
    app.clients.host.status = async () => status;
    await act(async () => {
      render(renderClient({...app,host:status,answered:true},{bridge}),node);
      await turn();
    });
    await act(turn);
  };
  const unread = (node:HTMLElement) => node.querySelector(".fp-node")!.textContent!.includes("Unread");
  await mount(root);
  await mount(peer);
  assert.ok(unread(peer));
  await act(async () => { root.querySelector<HTMLElement>(".fp-node")!.click(); await turn(); });
  await act(turn);
  await until(t.signal, () => root.textContent!.includes("original reply"), "live watch", {step:()=>act(turn)});
  const storage = window.localStorage;
  const before = new Map(Array.from({length:storage.length},(_,i) => storage.key(i)!).map(k => [k,storage.getItem(k)]));
  document.dispatchEvent(new Event("pointerdown"));
  await act(async () => { t.mock.timers.tick(1001); await turn(); });
  // happy-dom shares one document. Relay the actual changed keys as Chromium
  // would to the other renderer, without redrawing its inventory.
  await act(() => {
    for (let i=0; i<storage.length; i++) {
      const key = storage.key(i)!;
      const newValue = storage.getItem(key);
      if (newValue !== before.get(key)) window.dispatchEvent(Object.assign(new Event("storage"),{key,newValue}));
    }
  });
  const otherWindow = unread(peer);
  await act(() => render(null,root));
  await mount(root);
  assert.deepEqual({otherWindow,reloaded:unread(root)}, {otherWindow:false,reloaded:false});
  for (const [scope,owner] of [[{},"other"],[{profile:"other"},"owner"],[{service:"https://other.test"},"owner"]] as const) {
    await act(() => render(null,root));
    await mount(root,scope,owner);
    assert.ok(unread(root));
  }
  for (const change of [{host:"elsewhere"},{id:"%4"},{liveIdentity:""},{liveIdentity:"next"},{changed:11}]) {
    await act(() => render(null,root));
    app.rows = [{...row,changed:10,...change}];
    await mount(root);
    assert.ok(unread(root));
  }
});

for (const field of ["draft", "anchor"]) test("Hidden durable move keeps the newer " + field, async t => {
  const { app, row, draw, root, watches, pane } = setup(t, "durable");
  pane.draft = "old";
  await draw();
  const input = () => root.querySelector<HTMLTextAreaElement>(".dock-input textarea")!;
  const reader = () => root.querySelector<HTMLElement>(".reader")!;
  const item = reader().querySelector<HTMLElement>("[data-entry]")!;
  Object.defineProperty(reader(), "scrollHeight", { value: 1500 });
  reader().scrollTop = 23;
  item.getBoundingClientRect = () => new window.DOMRect(0, -23, 100, 90);
  act(() => {
    input().value = "new";
    input().dispatchEvent(new Event("input", { bubbles: true }));
    reader().dispatchEvent(new Event("scroll"));
  });
  await draw(false);
  app.rows = [{ ...row, host: "next", id: "%7", key: "pane:next:%7" }];
  await draw(false);
  await draw();
  assert.deepEqual(watches.map(signal => signal.aborted), [true, false]);
  if (field === "draft") assert.equal(input().value, "new");
  else assert.equal(reader().scrollTop, 23);
});
