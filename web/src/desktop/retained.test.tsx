import assert from "node:assert/strict";
import { test, type TestContext } from "node:test";
import { create } from "@bufbuild/protobuf";
import { createRouterTransport } from "@connectrpc/connect";
import { render } from "preact";
import { act } from "preact/test-utils";
import { App } from "../app";
import { createClients } from "../client";
import { MarkSeenResponseSchema, PaneSchema, WatchConversationResponseSchema } from "../gen/vada/v1/vada_pb";
import { rowsFrom } from "../rows";
import { mockTimers } from "../testclock";
import { installTestDom, removeTestDom } from "../testdom";
import { turn } from "../testwait";
import { DesktopContext, type ViewContext } from "./context";
import { rowTarget } from "./contracts";
import { bindLivePane } from "./restore";
import { seenTarget } from "./retained";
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
  const source = create(PaneSchema, { host: "box", id: "%3", session: "work", claudeSession: "first", vadaId });
  const row = { ...rowsFrom([source], [])[0], liveIdentity: source.claudeSession, unseen: true };
  const tab = newTab(rowTarget(row), []);
  const pane = tab.panes[0];
  const clients = createClients(createRouterTransport(() => {}));
  const views: unknown[] = [];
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
  const draw = async (selected = true) => {
    const view: ViewContext = {
      app, tab, pane, window: { id: "w", tabs: [tab], selected: selected ? tab.id : "other", recent: [], pins: [] },
      owner: selected ? { window: "w", tab: tab.id, pane: pane.id, selection: 1 } : null,
      bridge: { scope: { window: "w", service: "test", profile: "test" }, invoke: async () => assert.fail(), subscribe: () => assert.fail() },
      history: { back() {}, forward() {}, address: { view: "inbox", entry: null }, onAddress() {} },
      // The native snapshot has not echoed the latest edits yet.
      onReading() {}, onDraft() {}, onRename() {}, onDelivery() {},
    };
    act(() => render(<DesktopContext.Provider value={view}>
      <App {...app} onViewing={v => views.push(v.value)} />
    </DesktopContext.Provider>, root));
    await act(turn);
  };
  return { app, row, draw, views, root, watches, pane, tab };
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

test("Only the selected live binding can relax the seen guard", t => {
  const { app, row, pane, tab } = setup(t);
  const guarded = { ...row, expectedSession: "" };
  const view = {
    app, pane: { ...pane, availability: "ready" }, tab,
    window: { id: "w", selected: tab.id }, bridge: { scope: { window: "w" } },
    owner: { window: "w", tab: tab.id, pane: pane.id, selection: 1 },
  } as ViewContext;
  assert.equal(seenTarget(view, guarded).expectedSession, undefined);
  assert.equal(guarded.expectedSession, "");
  assert.equal(seenTarget({ ...view, owner: null }, guarded), guarded);
  const reused = { ...guarded, liveIdentity: "other" };
  assert.equal(seenTarget(view, reused), reused);
});

test("A live bare reader marks seen only after input and dwell", async t => {
  const { app, draw, root } = setup(t);
  const seen: unknown[] = [];
  app.clients.panes.markSeen = async request => {
    seen.push([request.host, request.pane, request.expectedSession]);
    return create(MarkSeenResponseSchema);
  };
  await draw();
  t.mock.timers.tick(1001);
  assert.deepEqual(seen, []);
  document.dispatchEvent(new Event("pointerdown"));
  t.mock.timers.tick(999);
  assert.deepEqual(seen, []);
  await act(async () => { t.mock.timers.tick(1); await turn(); });
  assert.deepEqual(seen, [["box", "%3", undefined]]);
  assert.doesNotMatch(root.textContent!, /could not mark seen/);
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
