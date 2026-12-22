import type { UsageAccountSnapshot_Source, UsageAccountSnapshot_Window } from "./gen/orrery/v1/usage_pb";
import type { BandRow } from "./usagemodel";
import type { QuotaKey, QuotaState } from "./usagequota";

// Names only, not callbacks. The accounts context supplies eligibility by stored id.
export type StoredActions = (storedAccountId: string) => readonly string[];

export interface QuotaWindowView {
  claim: string;
  label: string;
  period?: string;
  percent: number | null;
  age: number | null;
  reset: number | "Reset unknown" | "Expired";
  freshness: "No reading yet" | "Fresh" | "Stale" | "Unknown" | "Expired";
  status?: string;
  limited?: boolean;
}

export type QuotaRowView = {
  key: QuotaKey;
  provider: string;
  label: string;
  sources: readonly UsageAccountSnapshot_Source[];
  unavailable: boolean;
  windows: readonly QuotaWindowView[];
} & (
  | { kind: "account"; accountKey: string; current?: boolean; isDefault?: boolean; storedAccountId?: string; actions: readonly string[] }
  | { kind: "source"; sourceKey: string; actions: readonly [] }
);

export interface QuotaView {
  mode: QuotaState["mode"] | "Unavailable";
  rows: readonly QuotaRowView[];
}

export function nodeSubscription(provider: string): boolean {
  return provider === "antigravity" || provider === "muse";
}

export function inUsageBand(row: QuotaRowView): boolean {
  return row.kind === "account" || nodeSubscription(row.provider);
}

function windowLabel(provider: string, { claim, durationSeconds }: UsageAccountSnapshot_Window): string {
  if (nodeSubscription(provider)) return claim === "weekly" ? "Weekly" : claim === "current" ? "Current" : claim;
  if (provider === "claude" && claim === "7d_oi") return "Fable 7d_oi";
  if (provider !== "codex" || (claim !== "primary" && claim !== "secondary")) return claim;
  const slot = claim === "primary" ? "Primary" : "Secondary";
  if (durationSeconds === undefined || durationSeconds <= 0n) return slot;
  if (durationSeconds % 86400n === 0n) return `${slot} ${durationSeconds / 86400n}d`;
  if (durationSeconds % 3600n === 0n) return `${slot} ${durationSeconds / 3600n}h`;
  if (durationSeconds % 60n === 0n) return `${slot} ${durationSeconds / 60n}m`;
  return `${slot} ${durationSeconds}s`;
}

function projectWindow(provider: string, window: UsageAccountSnapshot_Window, now: number): QuotaWindowView {
  const view: QuotaWindowView = {
    claim: window.claim,
    label: windowLabel(provider, window),
    period: window.periodKey,
    percent: null,
    age: null,
    reset: "Reset unknown",
    freshness: "No reading yet",
  };
  if (window.observedAt === undefined) return view;
  const valueClock = window.utilization === undefined ? undefined : window.utilizationObservedAt;
  view.age = now - Number(valueClock ?? window.observedAt);
  if (window.resetAt !== undefined) {
    const remaining = Number(window.resetAt) - now;
    if (remaining <= 0) return { ...view, reset: "Expired", freshness: "Expired" };
    view.reset = remaining;
  }
  view.freshness = window.staleAt === undefined ? "Unknown" : now >= Number(window.staleAt) ? "Stale" : "Fresh";
  if (window.utilization !== undefined) view.percent = Math.round(100 * window.utilization);
  view.status = window.status;
  view.limited = window.limited;
  return view;
}

// Project at render time, including offline ticks and resume. No read or write here.
export function projectQuota(state: QuotaState, now: number, actions: StoredActions): QuotaView {
  const rows: QuotaRowView[] = [];
  for (const [key, row] of state.rows) {
    if (!row.identity) continue;
    const { provider, key: identity } = row.identity;
    const windows = row.windows.map((window) => projectWindow(provider, window, now));
    const common = { key, provider, windows, unavailable: row.unavailable };
    if (identity.case === "sourceKey") {
      const sources = row.sources.filter((source) => source.key === identity.value);
      if (sources.length !== 1) continue;
      const label = nodeSubscription(provider)
        ? [sources[0].seat, sources[0].host].filter(Boolean).join(" · ") : "Account unknown";
      rows.push({
        ...common, kind: "source", sourceKey: identity.value, label, sources, actions: [],
      });
    } else if (identity.case === "accountKey") {
      const storedAccountId = row.storedAccountId || undefined;
      rows.push({
        ...common, kind: "account", accountKey: identity.value, label: row.label, sources: row.sources,
        current: row.current, isDefault: row.isDefault, storedAccountId,
        actions: storedAccountId ? actions(storedAccountId) : [],
      });
    }
  }
  return { mode: state.unavailable ? "Unavailable" : state.mode, rows };
}

// The same projection feeds all three surfaces, even without a stored account.
type LegacyRefresh = { legacyUnavailable?: boolean };

export type UsageTableInput = LegacyRefresh & (
  | { rows: readonly BandRow[]; quota?: QuotaView }
  | { rows?: undefined; quota: QuotaView }
);

export type UsageRailInput = LegacyRefresh & { onOpen: () => void } & (
  | { row: BandRow; quota?: QuotaView }
  | { row?: undefined; quota: QuotaView }
);
