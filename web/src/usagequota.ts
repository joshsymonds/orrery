import type {
  UsageAccountSnapshot_Identity,
  UsageAccountSnapshot_Row,
  UsageReadingsResponse,
} from "./gen/orrery/v1/usage_pb";

// Local cache key only. Opaque keys and providers can themselves contain separators.
export type QuotaKey = string & { readonly quotaKey: unique symbol };

export function quotaKey(identity: UsageAccountSnapshot_Identity | undefined): QuotaKey | undefined {
  if (!identity?.provider || !identity.key.value) return undefined;
  return JSON.stringify([identity.provider, identity.key.case, identity.key.value]) as QuotaKey;
}

// One cache per serving controller. Rows retain the generated windows (including both
// observation clocks) and source metadata, not values derived at read time.
export interface QuotaState {
  mode: "Unread" | "Legacy" | "Complete" | "Incomplete";
  revision: bigint;
  rows: ReadonlyMap<QuotaKey, UsageAccountSnapshot_Row>;
  // Request order fences errors independently of publication order. A failure
  // overlays the last accepted inventory rather than replacing its mode or rows.
  attempt: bigint;
  unavailable: boolean;
}

export const emptyQuota: QuotaState = {
  mode: "Unread",
  revision: 0n,
  rows: new Map(),
  attempt: 0n,
  unavailable: false,
};

export type QuotaResult =
  | { attempt: bigint; ok: true; response: UsageReadingsResponse }
  | { attempt: bigint; ok: false };

// Request order controls the failure overlay, never which publication wins. Even
// an unchanged publication can supersede an outstanding request's eventual error.
export function transitionQuota(state: QuotaState, result: QuotaResult): QuotaState {
  const newerAttempt = result.attempt > state.attempt;
  const ordered = newerAttempt ? { ...state, attempt: result.attempt } : state;
  if (!result.ok) return newerAttempt ? { ...ordered, unavailable: true } : state;

  const snapshot = result.response.accountSnapshot;
  if (!snapshot) {
    if (state.revision > 0n || !newerAttempt) return ordered;
    return { ...ordered, mode: "Legacy", unavailable: false };
  }
  if (snapshot.revision <= state.revision) return ordered;

  const rows = new Map<QuotaKey, UsageAccountSnapshot_Row>(snapshot.complete ? [] : state.rows);
  for (const row of snapshot.rows) {
    const key = quotaKey(row.identity);
    if (!key) continue;
    // Only omitted claims survive. Metadata and each included observation are
    // whole replacements, including absent markers, periods and measurements.
    const windows = new Map(rows.get(key)?.windows.map((window) => [window.claim, window]));
    for (const window of row.windows) windows.set(window.claim, window);
    rows.set(key, { ...row, windows: [...windows.values()] });
  }
  for (const { identity, claim, periodKey } of snapshot.removals) {
    const key = quotaKey(identity);
    if (!key) continue;
    if (claim === undefined) {
      if (periodKey === undefined) rows.delete(key);
      continue;
    }
    const row = rows.get(key);
    if (!row) continue;
    const windows = row.windows.filter((window) =>
      window.claim !== claim || (periodKey !== undefined && window.periodKey !== periodKey),
    );
    if (windows.length !== row.windows.length) rows.set(key, { ...row, windows });
  }
  return {
    mode: snapshot.complete ? "Complete" : "Incomplete",
    revision: snapshot.revision,
    rows,
    attempt: ordered.attempt,
    unavailable: !newerAttempt && state.unavailable,
  };
}
