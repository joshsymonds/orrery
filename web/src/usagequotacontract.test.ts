import assert from "node:assert/strict";
import { test } from "node:test";

import { fromJson } from "@bufbuild/protobuf";

import { UsageReadingsResponseSchema } from "./gen/orrery/v1/usage_pb";
import type { InboxRail } from "./inboxrail";
import type { UsageBand } from "./usageband";
import { noUsage, type UsageData } from "./usagedata";
import type { UsagePopover } from "./usagepopover";
import { quotaKey, type QuotaResult } from "./usagequota";
import type { QuotaView, StoredActions } from "./usagequotaview";
import type { UsageRailTile } from "./usagerail";

test("QuotaContract: generated presence and disjoint identities", () => {
  assert.equal(noUsage.quota?.mode, "Unread");
  assert.equal(fromJson(UsageReadingsResponseSchema, {}).accountSnapshot, undefined);
  const result: QuotaResult = {
    attempt: 3n,
    ok: true,
    response: fromJson(UsageReadingsResponseSchema, {
      accountSnapshot: {
        revision: "9007199254740993",
        rows: [
          {
            identity: { provider: "codex", accountKey: "same" },
            current: false, isDefault: false, storedAccountId: "stored",
            windows: [
              { claim: "primary", utilization: 0, limited: false, observedAt: "20", utilizationObservedAt: "10" },
              { claim: "secondary" },
            ],
          },
          { identity: { provider: "codex", sourceKey: "same" }, sources: [{ key: "same", kind: "native" }] },
          { identity: { provider: "claude", accountKey: "same" } },
          { identity: { provider: "codex/accountKey", accountKey: "same" } },
          { identity: { provider: "codex", accountKey: "accountKey/same" } },
        ],
      },
    }),
  };
  const snapshot = result.response.accountSnapshot;
  assert.ok(snapshot);
  const rows = new Map(snapshot.rows.map((row) => {
    const key = quotaKey(row.identity);
    assert.ok(key);
    return [key, row] as const;
  }));
  const data: UsageData = {
    ...noUsage,
    quota: { mode: "Incomplete", rows, revision: snapshot.revision, attempt: result.attempt, unavailable: true },
  };
  assert.equal(data.quota?.revision, 9007199254740993n);
  assert.equal(data.quota?.rows.size, 5);
  const [account, source] = snapshot.rows;
  assert.equal(source.current, undefined);
  assert.equal(source.isDefault, undefined);
  const [primary, secondary] = account.windows;
  assert.equal(secondary.utilization, undefined);
  assert.equal(secondary.limited, undefined);
  assert.deepEqual([primary.observedAt, primary.utilizationObservedAt], [20n, 10n]);

  const key = quotaKey(account.identity);
  assert.ok(key && account.identity?.key.case === "accountKey" && account.storedAccountId);
  const actions: StoredActions = (id) => id === "stored" ? ["details"] : [];
  const quota: QuotaView = {
    mode: "Unavailable",
    rows: [{
      key, provider: account.identity.provider, kind: "account", accountKey: account.identity.key.value,
      label: account.label, sources: account.sources, current: account.current, isDefault: account.isDefault,
      storedAccountId: account.storedAccountId, actions: actions(account.storedAccountId), unavailable: account.unavailable,
      windows: [{
        claim: primary.claim, label: "Primary", percent: primary.utilization ?? null, limited: primary.limited,
        age: 10, freshness: "Unknown", reset: "Reset unknown",
      }],
    }],
  };
  const table = { quota } satisfies Pick<Parameters<typeof UsageBand>[0], "rows" | "quota"> &
    Pick<Parameters<typeof UsagePopover>[0], "rows" | "quota">;
  const rail = { quota: table.quota, onOpen: () => {} } satisfies Parameters<typeof UsageRailTile>[0] &
    Parameters<typeof InboxRail>[0]["usage"];
  const row = rail.quota.rows[0];
  assert.ok(row.kind === "account");
  assert.deepEqual([row.current, row.isDefault, row.windows[0].limited, row.windows[0].percent], [false, false, false, 0]);
  assert.deepEqual(row.actions, ["details"]);
});
