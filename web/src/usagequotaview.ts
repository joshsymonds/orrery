import type { UsageAccountSnapshot_Source } from "./gen/orrery/v1/usage_pb";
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

// Project at render time, including offline ticks and resume. No read or write here.
export function projectQuota(state: QuotaState, _now: number, _actions: StoredActions): QuotaView {
  return { mode: state.unavailable ? "Unavailable" : state.mode, rows: [] };
}

// The same projection feeds all three surfaces, even without a stored account.
export type UsageTableInput =
  | { rows: readonly BandRow[]; quota?: QuotaView }
  | { rows?: undefined; quota: QuotaView };

export type UsageRailInput = { onOpen: () => void } & (
  | { row: BandRow; quota?: QuotaView }
  | { row?: undefined; quota: QuotaView }
);
