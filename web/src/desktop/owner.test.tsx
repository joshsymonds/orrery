import assert from "node:assert/strict";
import { test, type TestContext } from "node:test";
import { create } from "@bufbuild/protobuf";
import { act } from "preact/test-utils";
import { AccountsListResponseSchema } from "../gen/vada/v1/accounts_pb";
import { InboxListResponseSchema, InboxTakeResponseSchema } from "../gen/vada/v1/inbox_pb";
import { HostStatusResponseSchema, PanesListResponseSchema } from "../gen/vada/v1/vada_pb";
import { start } from "../main";
import { mockTimers } from "../testclock";
import { installTestDom, removeTestDom } from "../testdom";
import { turn } from "../testwait";
import type { AppInputs, ViewContext } from "./context";
import { fixture } from "./fixture";

function gate() {
  let release!: () => void;
  const wait = new Promise<void>(resolve => { release = resolve; });
  return { wait, release };
}

const status = (ownerScope: string) => create(HostStatusResponseSchema, { ownerScope });

function page(t: TestContext) {
  const win = installTestDom();
  mockTimers(t, ["setInterval"]);
  const { app: { clients }, bridge } = fixture();
  const draws: AppInputs[] = [];
  const session = {
    bridge,
    content({ view }: { view: ViewContext }) {
      draws.push(view.app);
      return <div />;
    },
  };
  let owner = "a";
  clients.host.status = async () => status(owner);
  clients.panes.list = async () => create(PanesListResponseSchema, { panes: [{ id: owner, host: "box", claudeSession: owner }] });
  clients.accounts.list = async () => create(AccountsListResponseSchema, { defaultAccount: owner });
  clients.inbox.list = async () => create(InboxListResponseSchema, { alerts: [{ id: owner }] });
  clients.inbox.take = async function* () {};
  let stop: (() => void) | undefined;
  t.after(async () => {
    stop?.();
    await removeTestDom(win);
  });
  return {
    clients, draws, current: () => draws.at(-1)!,
    async open() {
      stop = start(document.createElement("div"), clients, 5000, 1000, window, undefined, session);
      await act(turn);
    },
    switchTo(next: string) { owner = next; },
    async poll() {
      t.mock.timers.tick(5000);
      await act(turn);
    },
  };
}

test("Desktop first status never adopts inventory read before the account was known", async t => {
  const p = page(t);
  const first = gate();
  p.clients.host.status = async () => { await first.wait; return status("b"); };
  await p.open();
  assert.ok(p.draws.every(app => !app.rows.length && !app.alerts?.alerts.length && !app.usage?.defaultAccount));
  p.switchTo("b");
  first.release();
  await act(turn);
  const draws = p.draws.filter(app => app.host?.ownerScope === "b");
  assert.ok(draws.every(app => !app.rows.some(row => row.id === "a")));
  assert.deepEqual(p.current().alerts?.alerts.map(alert => alert.id), ["b"]);
  assert.equal(p.current().usage?.defaultAccount, "b");
  assert.ok(p.current().rows.some(row => row.id === "b"));
});

test("Desktop owner switch clears usage and supersedes pending account reads", async t => {
  const p = page(t);
  await p.open();
  assert.equal(p.current().usage?.defaultAccount, "a");
  const pending = gate();
  const list = p.clients.accounts.list;
  p.clients.accounts.list = async () => {
    await pending.wait;
    return create(AccountsListResponseSchema, { defaultAccount: "late" });
  };
  await p.poll();
  p.clients.accounts.list = list;
  p.switchTo("b");
  await p.poll();
  pending.release();
  await act(turn);
  const draws = p.draws.filter(app => app.host?.ownerScope === "b");
  assert.ok(draws.every(app => !app.usage?.defaultAccount || app.usage.defaultAccount === "b"));
  assert.equal(p.current().usage?.defaultAccount, "b");
});

test("Desktop owner switch drops the old notice stream", async t => {
  const p = page(t);
  const pending = gate();
  const signals: AbortSignal[] = [];
  p.clients.inbox.take = async function* (_, options) {
    signals.push(options!.signal!);
    if (signals.length > 1) return;
    await pending.wait;
    yield create(InboxTakeResponseSchema, { seq: 1n, item: { case: "alert", value: { id: "late" } } });
  };
  await p.open();
  assert.equal(signals.length, 1);
  p.switchTo("b");
  await p.poll();
  pending.release();
  await act(turn);
  assert.deepEqual(p.current().alerts?.alerts.map(a => a.id), ["b"]);
  assert.ok(signals[0].aborted);
  assert.equal(signals.length, 2);
});

test("Desktop checkout discovery supersedes a pending ordinary status and stale callbacks", async t => {
  const p = page(t);
  await p.open();
  const old = p.current();
  const pending = gate();
  const current = p.clients.host.status;
  p.clients.host.status = async request => {
    if (request.includeCheckouts) return current(request);
    await pending.wait;
    return status("a");
  };
  await p.poll();
  p.switchTo("b");
  old.onOwnerChange!(status("b"));
  await act(turn);
  pending.release();
  old.onOwnerChange!(status("c"));
  await act(turn);
  assert.equal(p.current().host?.ownerScope, "b");
  assert.ok(p.current().rows.some(row => row.id === "b"));
});

test("Desktop pane completeness is independent of headless listings", async t => {
  const p = page(t);
  p.clients.sessions.listHeadless = async () => { throw Error(); };
  await p.open();
  assert.equal(p.current().rowsComplete, false);
  assert.equal(p.current().panesComplete, true);
  assert.ok(p.current().rows.some(row => row.id === "a"));
});

test("Desktop owner switch ignores held pane and notice lists even after returning to the same owner", async t => {
  const p = page(t);
  const pending = gate();
  const panes = p.clients.panes.list;
  const notices = p.clients.inbox.list;
  p.clients.panes.list = async () => {
    await pending.wait;
    return create(PanesListResponseSchema, { panes: [{ id: "late", host: "box", claudeSession: "old" }] });
  };
  p.clients.inbox.list = async () => {
    await pending.wait;
    return create(InboxListResponseSchema, { alerts: [{ id: "late" }] });
  };
  await p.open();
  p.clients.panes.list = panes;
  p.clients.inbox.list = notices;
  for (const owner of ["b", "a"]) {
    p.switchTo(owner);
    await p.poll();
    assert.ok(p.current().rows.some(row => row.id === owner));
    assert.deepEqual(p.current().alerts?.alerts.map(alert => alert.id), [owner]);
  }
  pending.release();
  await act(turn);
  assert.ok(!p.current().rows.some(row => row.id === "late"));
  assert.deepEqual(p.current().alerts?.alerts.map(alert => alert.id), ["a"]);
});

test("Desktop partial inventory refreshes live panes while retaining durable conversation details", async t => {
  const p = page(t);
  p.clients.panes.list = async () => create(PanesListResponseSchema, { panes: [
    { id: "a", host: "box", claudeSession: "a" },
    { id: "saved", host: "box", claudeSession: "saved", vadaId: "stored" },
  ] });
  await p.open();
  const durable = p.current().rows.filter(row => row.archiveId);
  assert.ok(durable.length);
  p.clients.sessions.listHeadless = async () => { throw Error(); };
  p.clients.panes.list = async () => create(PanesListResponseSchema, { panes: [{ id: "new", host: "box", claudeSession: "new" }] });
  await p.poll();
  const app = p.current();
  assert.ok(!app.rows.some(row => row.id === "a"));
  assert.ok(app.rows.some(row => row.liveIdentity === "new"));
  assert.deepEqual(app.rows.filter(row => row.archiveId), durable);
  p.clients.panes.list = async () => { throw Error(); };
  await p.poll();
  assert.equal(p.current().panesComplete, false);
});
