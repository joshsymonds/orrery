import assert from "node:assert/strict";
import { test } from "node:test";
import { createRouterTransport } from "@connectrpc/connect";
import { createClients } from "../client";
import type { Row } from "../rows";
import { rowTarget, type Tab } from "./contracts";
import { sourceTitle } from "./labels";
import { fixture } from "./fixture";
import { connectTabs } from "./tabs";
import { bindLiveCopy, bindLivePane, bindLiveTransfer, forgetLivePane, liveBindings, liveTitleRows,
  restoreConversation, stageLivePane } from "./restore";

const row: Row = {
  key: "pane:box:%1", kind: "pane", host: "box", id: "%1", liveIdentity: "first", archiveId: "",
  archiveKind: "none", project: "/one", label: "Original", state: "idle", summary: "", question: "",
  questionHash: "", tool: "", changed: 1, seen: 1, unseen: false, archived: false, putOff: false,
};
function inputs(rows = [row]) {
  return { rows, clients: createClients(createRouterTransport(() => {})), now: 1 };
}
function split(id: string): Tab {
  const pane = { id, target: rowTarget(row), source: "solid", opacity: 1, availability: "ready", anchor: null, draft: "" } as const;
  return { id, copy: id, panes: [pane, { ...pane, id: id + "-other", target: {kind:"session", session:"other"} }],
    selectedPane: id + "-other", divider: 0.5, label: null, accent: null };
}

test("A move carries a live split with draft and anchor only to the accepting renderer", () => {
  const source = inputs();
  const tab = split("moving");
  const pane = tab.panes[0];
  assert.ok(bindLivePane(pane, row, source));
  pane.draft = "unsent";
  pane.anchor = { entry: "here", offset: 17 };
  const saved = structuredClone(tab);
  const offer = structuredClone(liveBindings(tab, source));
  assert.deepEqual(offer.map(binding => binding.pane), [pane.id]);
  const destination = inputs();
  bindLiveTransfer(saved, offer, destination);
  assert.equal(restoreConversation(saved.panes[0], destination).availability, "ready");
  assert.deepEqual(saved, tab);
  assert.equal(restoreConversation(saved.panes[0], inputs()).availability, "missing");
  assert.equal(restoreConversation(pane, source).availability, "ready");
});

test("A stale offer cannot attach to a replacement or revive after a later poll", () => {
  const source = inputs();
  const tab = split("moving");
  const pane = tab.panes[0];
  assert.ok(bindLivePane(pane, row, source));
  const offer = liveBindings(tab, source);
  for (const rows of [[{ ...row, liveIdentity: "second" }], [row, row], [], [{ ...row, archiveId: "linked" }]]) {
    const destination = inputs(rows);
    bindLiveTransfer(tab, offer, destination);
    assert.equal(restoreConversation(pane, { ...destination, rows: [row] }).availability, "missing");
  }
  const destination = inputs();
  const cancel = bindLiveTransfer(tab, offer, destination);
  cancel();
  assert.equal(restoreConversation(pane, destination).availability, "missing");
  forgetLivePane(source.clients, pane.id);
  assert.deepEqual(liveBindings(tab, source), []);
});

test("Duplicate binds the unselected side independently and a conflict rolls back only its attempt", () => {
  const app = inputs();
  const original = split("original");
  assert.ok(bindLivePane(original.panes[0], row, app));
  original.panes[0].anchor = { entry: "here", offset: 1 };
  const copy = split("copy");
  copy.panes[0].anchor = original.panes[0].anchor;
  const cancel = bindLiveCopy(original, copy, app);
  assert.equal(restoreConversation(copy.panes[0], app).availability, "ready");
  cancel();
  assert.equal(restoreConversation(copy.panes[0], app).availability, "missing");
  bindLiveCopy(original, copy, app);
  forgetLivePane(app.clients, original.panes[0].id);
  assert.equal(restoreConversation(copy.panes[0], app).availability, "ready");
  const retired = split("retired");
  bindLiveCopy(original, retired, app);
  assert.equal(restoreConversation(retired.panes[0], app).availability, "missing");
});

test("Retired tabs never take the title of a replacement, even after it links to a session", () => {
  const app = inputs();
  const tab = split("selected");
  tab.selectedPane = tab.panes[0].id;
  const title = () => sourceTitle(tab, { rows: liveTitleRows(tab, app.rows, app) }, "Conversation");
  assert.ok(bindLivePane(tab.panes[0], row, app));
  assert.equal(title(), "Original");
  for (const archiveId of ["", "linked"]) {
    app.rows = [{ ...row, label: "Replacement", liveIdentity: "second", archiveId }];
    assert.equal(title(), "Conversation");
  }
  app.rows = [row];
  assert.equal(title(), "Conversation");
});

test("A fresh window waits for its first list before accepting a live identity", () => {
  const source = inputs();
  const tab = split("moving");
  const pane = tab.panes[0];
  assert.ok(bindLivePane(pane, row, source));
  const offer = liveBindings(tab, source);
  for (const liveIdentity of ["first", "second"]) {
    const destination = inputs([{ ...row, liveIdentity }]);
    const loading = { ...destination, answered: false, rowsComplete: false, rows: [] };
    bindLiveTransfer(tab, offer, loading);
    assert.equal(restoreConversation(pane, loading).availability, "pending");
    assert.deepEqual(liveBindings(tab, loading), []);
    assert.equal(restoreConversation(pane, destination).availability, liveIdentity === "first" ? "ready" : "missing");
  }
});

test("An open conflict leaves no usable binding on the discarded pane", async t => {
  const { state, bridge, event } = fixture();
  const app = inputs();
  const invoke = bridge.invoke;
  let discarded: Tab | undefined;
  bridge.invoke = async command => {
    if (command.kind === "update" && !discarded) {
      discarded = command.next.tabs.at(-1)!;
      state.revision++;
      return { ...event, request: command.request, kind: "conflict" };
    }
    return invoke(command);
  };
  const controls = connectTabs(bridge, () => {}, assert.fail, () => {});
  t.after(controls.start());
  await controls.open(rowTarget(row), "here", { app });
  assert.ok(discarded);
  const opened = state.windows[0].tabs.at(-1)!;
  assert.notEqual(discarded.id, opened.id);
  assert.equal(restoreConversation(opened.panes[0], app).availability, "ready");
  assert.equal(restoreConversation(discarded.panes[0], app).availability, "missing");
});

test("A delayed rollback cannot remove a newer binding on the same pane", () => {
  const app = inputs();
  const pane = split("retry").panes[0];
  const rollback = stageLivePane(pane, row, app);
  assert.ok(rollback);
  assert.equal(restoreConversation(pane, app).availability, "ready");
  rollback();
  assert.equal(restoreConversation(pane, app).availability, "missing");
  assert.ok(bindLivePane(pane, row, app));
  rollback();
  assert.equal(restoreConversation(pane, app).availability, "ready");
});

test("A retired bare split cannot hide its selected durable peer at the reused address", () => {
  const tab = split("retired");
  const app = inputs([{ ...row, archiveId: "other", label: "Linked" }]);
  assert.equal(sourceTitle(tab, { rows: liveTitleRows(tab, app.rows, app) }, "Conversation"), "Linked");
});

test("An offer needs one identity for the exact native pane and address", () => {
  const source = inputs();
  const tab = split("moving");
  const pane = tab.panes[0];
  assert.ok(bindLivePane(pane, row, source));
  const offer = liveBindings(tab, source);
  for (const entries of [undefined, [...offer, ...offer], [{ ...offer[0], pane: "different" }]]) {
    const destination = inputs();
    bindLiveTransfer(tab, entries, destination);
    assert.equal(restoreConversation(pane, destination).availability, "missing");
  }
  const other = { ...row, host: "elsewhere" };
  const destination = inputs([other]);
  pane.target = rowTarget(other);
  bindLiveTransfer(tab, offer, destination);
  assert.equal(restoreConversation(pane, destination).availability, "missing");
});
