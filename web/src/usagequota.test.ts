import assert from "node:assert/strict";
import { test } from "node:test";

import { fromJson, type JsonValue } from "@bufbuild/protobuf";
import { Code, ConnectError, createRouterTransport } from "@connectrpc/connect";

import { createClients } from "./client";
import { Accounts, Routes } from "./gen/orrery/v1/accounts_pb";
import { Usage, UsageReadingsResponseSchema } from "./gen/orrery/v1/usage_pb";
import { turn } from "./testwait";
import type { UsageData } from "./usagedata";
import { createUsageReads } from "./usageload";
import { emptyQuota, type QuotaState, transitionQuota } from "./usagequota";
import { projectQuota } from "./usagequotaview";

const work = { provider: "codex", accountKey: "same" };
const login = { provider: "claude", accountKey: "same" };
const source = { provider: "codex", sourceKey: "same" };
const native = { key: "same", kind: "native", host: "A" };
const primary = { claim: "primary", periodKey: "p", observedAt: "10", utilization: 0.18 };
const secondary = { claim: "secondary", periodKey: "s", observedAt: "8", utilization: 0.25 };

function receive(state: QuotaState, attempt: bigint, accountSnapshot: JsonValue): QuotaState {
  const response = fromJson(UsageReadingsResponseSchema, { accountSnapshot });
  return transitionQuota(state, { attempt, ok: true, response });
}

test("QuotaState: partial retention and ordered recovery", () => {
  const seed = receive(emptyQuota, 1n, {
    revision: "9007199254740992", complete: true,
    rows: [
      { identity: work, label: "Work", sources: [native], current: true, isDefault: true, storedAccountId: "old",
        windows: [primary, secondary] },
      { identity: login, label: "Work", sources: [native], windows: [{ ...primary, utilization: 0.6 }] },
      { identity: source, sources: [native], windows: [{ ...primary, utilization: 0.7 }] },
    ],
  });
  const partial = receive(seed, 3n, {
    revision: "9007199254740993",
    rows: [{
      identity: work, label: "Renamed", sources: [{ ...native, host: "B" }], current: false, unavailable: true,
      windows: [{ claim: "primary", periodKey: "next", observedAt: "15", status: "rejected" }],
    }],
  });
  assert.equal(partial.revision, 9007199254740993n);
  const view = projectQuota(partial, 20, () => ["details"]);
  assert.equal(view.mode, "Incomplete");
  assert.deepEqual(view.rows.map((row) => [row.provider, row.kind, row.windows[0].percent]), [
    ["codex", "account", null], ["claude", "account", 60], ["codex", "source", 70],
  ]);
  const [row] = view.rows;
  assert.ok(row.kind === "account");
  assert.deepEqual([row.label, row.sources.map((s) => s.host), row.current, row.isDefault, row.storedAccountId, row.actions],
    ["Renamed", ["B"], false, undefined, undefined, []]);
  assert.deepEqual(row.windows.map((w) => [w.claim, w.period, w.age, w.percent, w.status]), [
    ["primary", "next", 5, null, "rejected"], ["secondary", "s", 12, 25, undefined],
  ]);
  assert.equal(projectQuota(seed, 20, () => []).rows[0].windows[0].percent, 18);
  assert.equal(transitionQuota(partial, { attempt: 2n, ok: false }).unavailable, false);

  const failed = transitionQuota(partial, { attempt: 5n, ok: false });
  // A request already superseded by the error still carries a newer publication.
  const late = receive(failed, 4n, { revision: "9007199254740994", rows: [{ identity: login, label: "New" }] });
  const unchanged = receive(late, 6n, { revision: "9007199254740994", complete: true });
  const offline = projectQuota(unchanged, 30, () => []);
  assert.equal(offline.mode, "Unavailable");
  assert.equal(offline.rows[1].label, "New");
  const recovered = receive(unchanged, 7n, { revision: "9007199254740995" });
  const online = projectQuota(recovered, 40, () => []);
  assert.equal(online.mode, "Incomplete");
  assert.deepEqual(online.rows.map((r) => r.unavailable), [true, false, false]);
  assert.equal(online.rows[0].windows[1].age, 32);
});

test("QuotaState: withdrawals and complete empty fence late replies", () => {
  const inventory = {
    complete: true, rows: [
      { identity: work, sources: [native], windows: [primary, secondary] },
      { identity: source, sources: [native], windows: [primary] },
    ],
  };
  const invalid = receive(emptyQuota, 1n, { ...inventory, revision: "0" });
  assert.equal(invalid.mode, "Unread");
  const seed = receive(invalid, 2n, { ...inventory, revision: "1" });
  const changed = receive(seed, 3n, {
    revision: "2", rows: [{ identity: work, windows: [{ ...primary, periodKey: "new" }, secondary] }],
    removals: [
      { identity: work, claim: "primary", periodKey: "p" },
      { identity: work, claim: "secondary" },
      { identity: work, periodKey: "new" },
      { identity: source },
    ],
  });
  const remaining = projectQuota(changed, 15, () => []).rows;
  assert.deepEqual(remaining.map((r) => [r.kind, r.windows.map((w) => w.period)]), [["account", ["new"]]]);
  const withdrawn = receive(changed, 4n, {
    revision: "3", rows: [{ identity: work, windows: [primary] }],
    removals: [{ identity: work, claim: "primary", periodKey: "p" }],
  });
  const delayed = receive(withdrawn, 5n, { ...inventory, revision: "1" });
  assert.deepEqual([...delayed.rows.values()].map((r) => r.windows), [[]]);
  const replaced = receive(seed, 6n, { revision: "4", complete: true, rows: [{ identity: work, windows: [secondary] }] });
  assert.deepEqual([...replaced.rows.values()].map((r) => r.windows.map((w) => w.claim)), [["secondary"]]);
  const empty = receive(replaced, 8n, { revision: "5", complete: true });
  const older = receive(empty, 7n, { ...inventory, revision: "4" });
  const equal = receive(older, 9n, { ...inventory, revision: "5" });
  assert.deepEqual([equal.mode, equal.revision, equal.rows.size], ["Complete", 5n, 0]);
  assert.equal(equal.attempt, 9n);
  assert.equal(transitionQuota(equal, { attempt: 8n, ok: false }).unavailable, false);
});

test("QuotaState: independent clocks and optional evidence", () => {
  const state = receive(emptyQuota, 1n, {
    revision: "1", rows: [
      { identity: work, windows: [
        { ...primary, durationSeconds: "604800", utilization: 0, utilizationObservedAt: "0", staleAt: "20",
          status: "allowed", limited: false, resetAt: "22" },
        { ...secondary, durationSeconds: "18000", utilization: 1 },
      ] },
      { identity: login, windows: [
        { claim: "7d_oi", observedAt: "12", status: "rejected", limited: true },
        { claim: "5h" },
        { claim: "overage", observedAt: "0", status: "rejected" },
      ] },
    ],
  });
  const at = (now: number) => projectQuota(state, now, () => []).rows.flatMap((row) => row.windows);
  const [week, hours, fable, never, overage] = at(19);
  assert.deepEqual(week, {
    claim: "primary", label: "Primary 7d", period: "p", percent: 0, age: 19, reset: 3,
    freshness: "Fresh", status: "allowed", limited: false,
  });
  assert.deepEqual([hours.label, hours.age, hours.reset, hours.percent, hours.limited, hours.freshness],
    ["Secondary 5h", 11, "Reset unknown", 100, undefined, "Unknown"]);
  assert.deepEqual([fable.label, fable.percent, fable.age, fable.status, fable.limited],
    ["Fable 7d_oi", null, 7, "rejected", true]);
  assert.deepEqual([never.freshness, never.age, never.percent], ["No reading yet", null, null]);
  assert.deepEqual([overage.age, overage.status, overage.limited], [19, "rejected", undefined]);
  const stale = at(20)[0];
  assert.deepEqual([stale.freshness, stale.percent, stale.reset], ["Stale", 0, 2]);
  for (const now of [22, 23]) {
    const expired = at(now)[0];
    assert.deepEqual([expired.freshness, expired.reset, expired.percent, expired.status, expired.limited, expired.age],
      ["Expired", "Expired", null, undefined, undefined, now]);
  }
  assert.deepEqual(at(19)[0], week, "projecting expiry must not mutate the observation");
});

test("QuotaState: native reads and verified actions only", async () => {
  const legacy = fromJson(UsageReadingsResponseSchema, { readings: [{ account: "old", claim: "5h", dropped: true }] });
  const snapshot: JsonValue = {
    revision: "2", complete: true, rows: [
      { identity: source, label: "Work", current: true, isDefault: true, storedAccountId: "stored", sources: [native],
        windows: [primary] },
      { identity: work, label: "Work", current: false, isDefault: true, storedAccountId: "stored",
        sources: [native, { key: "other", kind: "native", host: "B" }], windows: [secondary] },
      { identity: login, label: "stored", current: true, sources: [native] },
    ],
  };
  let reply: typeof legacy | null = fromJson(UsageReadingsResponseSchema, {
    accountSnapshot: snapshot, readings: [{ account: "stored", claim: "primary", utilization: 1 }],
  });
  let release!: () => void;
  const pending = new Promise<void>((resolve) => { release = resolve; });
  let releaseAccounts!: () => void;
  const pendingAccounts = new Promise<void>((resolve) => { releaseAccounts = resolve; });
  const unavailable = new ConnectError("offline", Code.Unavailable);
  let gateway = false;
  let calls = 0;
  const transport = createRouterTransport((router) => {
    router.service(Accounts, {
      list: async () => {
        if (!gateway) throw unavailable;
        await pendingAccounts;
        return {};
      },
    });
    router.service(Routes, { get: () => { if (!gateway) throw unavailable; return {}; } });
    router.service(Usage, {
      readings: () => {
        calls++;
        if (!reply) throw unavailable;
        return reply;
      },
      spend: async () => { await pending; throw unavailable; },
    });
  });
  const changes: UsageData[] = [];
  const options = {
    clients: createClients(transport), hidden: () => false, now: () => 30, onChange: (data: UsageData) => changes.push(data),
  };
  const reads = createUsageReads(options);
  reads.tick();
  await turn();
  const early = changes[0]?.quota;
  assert.ok(early, "native quota was not published while spend was pending");
  reads.tick();
  release();
  await turn();
  assert.equal(calls, 1);
  const data = reads.current();
  assert.deepEqual([data.answered, data.failed, data.readings], [false, true, []]);
  const lookups: string[] = [];
  const view = projectQuota(early, 30, (id) => { lookups.push(id); return ["details"]; });
  assert.equal(view.mode, "Complete");
  assert.deepEqual(lookups, ["stored"]);
  const [unknown, linked, unlinked] = view.rows;
  assert.ok(unknown.kind === "source" && linked.kind === "account" && unlinked.kind === "account");
  assert.deepEqual([unknown.label, unknown.actions, "current" in unknown, "isDefault" in unknown, "storedAccountId" in unknown],
    ["Account unknown", [], false, false, false]);
  assert.deepEqual([unknown.windows[0].label, unknown.windows[0].percent], ["Primary", 18]);
  assert.deepEqual([linked.sources.map((s) => s.host), linked.windows[0].percent, linked.current, linked.isDefault,
    linked.storedAccountId, linked.actions, unlinked.actions], [["A", "B"], 25, false, true, "stored", ["details"], []]);

  gateway = true;
  reply = null;
  reads.tick();
  await turn();
  const failed = changes.at(-1)?.quota;
  assert.ok(failed?.unavailable, "read failure was not published while account lookup was pending");
  assert.equal(failed.rows.size, 3);
  releaseAccounts();
  await turn();
  reply = legacy;
  reads.tick();
  await turn();
  assert.deepEqual([reads.current().quota?.revision, reads.current().quota?.unavailable, reads.current().readings],
    [2n, true, []]);
  const other = createUsageReads({ ...options, clients: createClients(transport) });
  other.tick();
  await turn();
  assert.deepEqual([other.current().quota?.mode, other.current().readings], ["Legacy", legacy.readings]);
  reply = fromJson(UsageReadingsResponseSchema, { accountSnapshot: { revision: "1", rows: [{ identity: login }] } });
  other.tick();
  await turn();
  assert.deepEqual([other.current().quota?.revision, other.current().quota?.rows.size, other.current().readings],
    [1n, 1, []]);
  reply = fromJson(UsageReadingsResponseSchema, { accountSnapshot: { revision: "3", complete: true } });
  reads.tick();
  await turn();
  const recovered = reads.current();
  assert.deepEqual([recovered.answered, recovered.failed, recovered.quota?.unavailable, recovered.quota?.rows.size],
    [true, false, false, 0]);
});
