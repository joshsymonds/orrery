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

// Transition seam for the readings loader. Reconciliation follows in the cache task.
export function transitionQuota(state: QuotaState, _result: QuotaResult): QuotaState {
  return state;
}
