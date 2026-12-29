import assert from "node:assert/strict";
import { test, type TestContext } from "node:test";
import { Code, ConnectError } from "@connectrpc/connect";
import { render } from "preact";
import { act } from "preact/test-utils";
import { createClients, createTransport } from "../client";
import type { Row } from "../rows";
import { installTestDom, removeTestDom } from "../testdom";
import { appId, version, type DesktopBridge, type HostEvent, type Tab, type WindowState } from "./contracts";
import accents from "./accents.json";
import { connectLabels, DesktopLabels, editTab, renderLabelControls, tabTitle } from "./labels";

const row: Row = {
  key: "session:s", id: "s", archiveId: "s", kind: "session", archiveKind: "headless",
  label: "Notes", project: "/work/app", host: "box", state: "waiting", summary: "",
  question: "Ready?", questionHash: "", tool: "", changed: 30, seen: 0, unseen: true, archived: false, putOff: false,
};

function copy(id: string): Tab {
  return {
    id, copy: id, label: null, accent: null, selectedPane: id, divider: 0.5,
    panes: [{ id, target: { kind: "session", session: "s" }, availability: "ready", source: "solid",
      opacity: 1, draft: id, anchor: null }],
  };
}

function host(window: string, tabs: Tab[]) {
  const scope = { window, service: "https://example.test", profile: "labels" };
  let win: WindowState = { id: window, tabs, pins: [], selected: tabs[0].id, recent: [] };
  let listener: (event: HostEvent) => void;
  let revision = 0;
  const titles: string[] = [];
  const snapshot = (next: WindowState) => {
    win = next;
    listener({ ...scope, appId, version, request: "sync", kind: "snapshot",
      state: { appId, version, service: scope.service, profile: scope.profile, revision: ++revision, windows: [win] } });
  };
  const bridge: DesktopBridge = {
    scope,
    subscribe(fn) {
      listener = fn;
      return () => { listener = () => {}; };
    },
    async invoke(command) {
      if (command.kind === "title") {
        titles.push(command.title);
        return { ...scope, appId, version, request: command.request, kind: "ok" };
      }
      assert.equal(command.kind, "update");
      assert.equal(command.revision, revision);
      snapshot(command.next);
      return { ...scope, appId, version, request: command.request, kind: "ok" };
    },
  };
  return { bridge, titles, snapshot, read: () => win };
}

function mount(t: TestContext) {
  const dom = installTestDom();
  const root = document.createElement("div");
  document.body.append(root);
  t.after(async () => {
    render(null, root);
    await removeTestDom(dom);
  });
  return root;
}

test("DesktopLabels authoritative propagation", async t => {
  mount(t);
  const first = host("a", [copy("1")]);
  const second = host("b", [copy("2"), { ...copy("3"), label: "Private" }]);
  let inbox = [row];
  let remote = [row];
  let wake!: () => void;
  const changed = new Promise<void>(resolve => { wake = resolve; });
  const a = connectLabels(first.bridge, () => inbox, rows => { inbox = rows; }, () => {});
  const b = connectLabels(second.bridge, () => remote, () => assert.fail("remote write"), () => {
    b.refreshTitle(inbox);
    remote = structuredClone(inbox);
    wake();
  });
  t.after(() => { a.close(); b.close(); });
  first.snapshot(first.read());
  second.snapshot(second.read());
  const before = a.generation();
  a.finish(before, row, "Review", { kind: "done", answer: {} });
  await changed;
  assert.equal(inbox[0].label, "Review");
  assert.equal(tabTitle(first.read().tabs[0], { rows: inbox }, ""), "Review");
  assert.deepEqual(second.read().tabs.map(tab => tabTitle(tab, { rows: remote }, "")), ["Review · 2", "Private"]);
  a.finish(before, row, "Older", { kind: "done", answer: {} });
  assert.equal(inbox[0].label, "Review");
  assert.deepEqual(first.titles, ["Review · Vada"]);
  assert.deepEqual(second.titles, ["Review · 2 · Vada"]);
  a.refreshTitle([{ ...row, label: "Notes · Vada" }]);
  assert.equal(first.titles.at(-1), "Notes · Vada");
  assert.equal(document.title, "Notes · Vada");
});

test("DesktopLabels refusal and external update", async t => {
  const root = mount(t);
  let rows = [row];
  let reloads = 0;
  const tab = copy("1");
  const win = host("a", [tab]);
  const session = connectLabels(win.bridge, () => rows, next => { rows = next; }, () => reloads++);
  t.after(() => session.close());
  const clients = createClients(createTransport({ baseUrl: win.bridge.scope.service }));
  const calls: unknown[] = [];
  clients.control.rename = async request => {
    calls.push(request);
    throw new ConnectError("too long", Code.InvalidArgument);
  };
  let report!: (kind: string) => void;
  const reported = new Promise<string>(resolve => { report = resolve; });
  const draw = () => render(renderLabelControls({
    title: "Conversation",
    view: {
      app: { clients, rows, now: 0 }, bridge: win.bridge, window: win.read(), tab,
      pane: tab.panes[0],
      history: { address: { view: "inbox", entry: null }, back() {}, forward() {}, onAddress() {} },
      owner: null, onReading() {}, onDraft() {}, onDelivery() {},
      onRename(_row, _title, outcome) { report(outcome.kind); },
    },
  }), root);
  await act(draw);
  await act(() => Array.from(root.querySelectorAll("button")).find(b => b.textContent === "Rename conversation")!.click());
  const input = root.querySelector("input")!;
  await act(() => {
    input.value = "Rejected";
    input.dispatchEvent(new Event("input", { bubbles: true }));
  });
  await act(async () => {
    input.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true }));
    assert.equal(await reported, "refused");
  });
  assert.deepEqual(calls, [{ id: "s", title: "Rejected" }]);
  assert.match(root.querySelector('[role="alert"]')!.textContent!, /too long/);
  assert.equal(root.querySelector("input")!.value, "Rejected");
  assert.equal(rows[0].label, "Notes");
  assert.equal(reloads, 0);
  session.finish(session.generation(), row, "Uncertain", { kind: "unknown" });
  assert.equal(reloads, 1);
  assert.equal(rows[0].label, "Notes");
  rows = [{ ...row, label: "External" }];
  await act(draw);
  assert.equal(root.querySelector("input")!.value, "Rejected");
  assert.equal(tabTitle(tab, { rows }, ""), "External");
});

test("DesktopLabels clear override", async t => {
  const root = mount(t);
  const tab = { ...copy("2"), label: "Mine", accent: "#64dcb6" };
  await act(() => render(<DesktopLabels title="Changed" tab={tab}
    edit={async patch => { Object.assign(tab, patch); }} />, root));
  await act(() => Array.from(root.querySelectorAll("button")).find(b => b.textContent === "Label this tab only")!.click());
  const input = root.querySelector("input")!;
  assert.equal(input.value, "Mine");
  await act(() => {
    input.value = " ";
    input.dispatchEvent(new Event("input", { bubbles: true }));
  });
  await act(async () => { root.querySelector("form")!.dispatchEvent(new Event("submit", { cancelable: true })); });
  assert.equal(tabTitle(tab, { rows: [{ ...row, label: "Changed" }] }, ""), "Changed · 2");
  assert.equal(tab.accent, "#64dcb6");
});

test("DesktopLabels pairs each color with its own glyph and clears the accent only on request", async t => {
  const root = mount(t);
  const tab = { ...copy("2"), accent: accents.Mint.toUpperCase() };
  const changes: (string | null)[] = [];
  await act(() => render(<DesktopLabels title="Notes" tab={tab}
    edit={async patch => { changes.push(patch.accent!); }} />, root));
  assert.equal(root.querySelector('[aria-pressed="true"]')?.getAttribute("aria-label"), "Mint");
  const paths = new Set<string>();
  for (const name of Object.keys(accents)) {
    const button = root.querySelector<HTMLButtonElement>(`[aria-label="${name}"]`)!;
    assert.ok(button.getAttribute("aria-description"));
    paths.add(button.querySelector("svg.tab-ribbon path")!.getAttribute("d")!);
    await act(async () => button.click());
  }
  assert.equal(paths.size, Object.keys(accents).length);
  await act(async () => root.querySelector<HTMLButtonElement>('[aria-label="None"]')!.click());
  assert.deepEqual(changes, [...Object.values(accents), null]);
  assert.equal(tab.accent, accents.Mint.toUpperCase());
});

test("DesktopLabels accent survives transfer and reopen", async t => {
  const a = host("a", [copy("1"), copy("2")]);
  const b = host("b", [copy("3")]);
  for (const win of [a, b]) {
    const session = connectLabels(win.bridge, () => [row], () => {}, () => {});
    t.after(() => session.close());
    win.snapshot(win.read());
  }
  const second = a.read().tabs[1];
  const root = mount(t);
  await act(() => render(<DesktopLabels title="Notes" tab={second}
    edit={patch => editTab(a.bridge, second, patch)} />, root));
  await act(async () => { root.querySelector<HTMLButtonElement>('[aria-label="Mint"]')!.click(); });
  await editTab(a.bridge, second, { label: "Mine" });
  assert.equal(a.read().tabs[1].label, "Mine");
  a.snapshot({ ...a.read(), pins: ["2"] });
  await editTab(a.bridge, a.read().tabs[0], { accent: "#bb98ff" });
  assert.deepEqual(a.read().pins, ["2"]);
  assert.equal(a.read().tabs[0].accent, "#bb98ff");
  const moved = structuredClone(a.read().tabs[1]);
  a.snapshot({ ...a.read(), tabs: [a.read().tabs[0]], pins: [] });
  await assert.rejects(editTab(a.bridge, second, { label: "lost" }), /unavailable/);
  b.snapshot({ ...b.read(), tabs: [...b.read().tabs, moved] });
  await editTab(b.bridge, moved, { label: "Review" });
  b.snapshot({ ...b.read(), recent: [b.read().tabs[1]], tabs: [b.read().tabs[0]] });
  b.snapshot({ ...b.read(), tabs: [...b.read().tabs, ...structuredClone(b.read().recent)], recent: [] });
  assert.deepEqual(b.read().tabs[1], { ...second, label: "Review", accent: "#64dcb6" });
  assert.equal(b.read().tabs[0].accent, null);
});
