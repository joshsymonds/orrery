import type { JSX } from "preact";

import { Icon, StateGlyph } from "./glyphs";
import { type BandRow, dollarsText, type LastCell, levelOf, type SpendTotals, type WindowDraw } from "./usagemodel";
import { inUsageBand, nodeSubscription } from "./usagequotaview";
import type { QuotaRowView, QuotaView, QuotaWindowView, UsageTableInput } from "./usagequotaview";

// The hue class of each window column, in the order of windowClaims: 5h, 7d, and Fable for 7d_oi.
const windowHues = ["d5", "d7", "fb"] as const;

const secondsPerMinute = 60;
const secondsPerHour = 3600;
const secondsPerDay = 86400;

// durationText is a span of seconds in its largest whole unit: days, then hours, then minutes. It never reads under a
// minute.
function durationText(seconds: number): string {
  const days = Math.floor(seconds / secondsPerDay);
  if (days > 0) {
    return `${days}d`;
  }
  const hours = Math.floor(seconds / secondsPerHour);
  if (hours > 0) {
    return `${hours}h`;
  }
  return `${Math.max(1, Math.floor(seconds / secondsPerMinute))}m`;
}

// untilText is the time from now to at. A time that has passed reads as none left.
function untilText(at: number, now: number): string {
  return durationText(Math.max(0, at - now));
}

// lastText is what a row's last column reads: the time until its limit lifts when it is limited, its age when it is
// stale, the time to its 7d reset, or nothing. A lift with no reset reads nothing.
function lastText(last: LastCell, now: number): string {
  switch (last.kind) {
    case "lifts":
      return last.at === null ? "" : untilText(last.at, now);
    case "age":
      return `${durationText(Math.max(0, now - last.at))} ago`;
    case "reset":
      return untilText(last.at, now);
    case "none":
      return "";
  }
}

// marker draws a row's mark in its name: the limited glyph in a limited account's place, and otherwise the dot.
function marker(row: BandRow): JSX.Element {
  if (row.limited) {
    return (
      <span class="limg">
        <StateGlyph state="limited" />
      </span>
    );
  }
  return <span class="udot" />;
}

// windowCell draws one window column of a row: its value right-aligned over a bar that fills the column, in the level's
// class. A window with no number draws an empty cell, so the columns stay aligned.
function windowCell(draw: WindowDraw | null, hue: (typeof windowHues)[number]): JSX.Element {
  if (draw === null || draw.percent === null) {
    return <span key={hue} />;
  }
  const level = draw.level === "warn" || draw.level === "crit" ? ` ${draw.level}` : "";
  const width = Math.min(Math.max(draw.percent, 0), 100);
  return (
    <span key={hue} class={`uv ${hue}${level}`}>
      <span class="v">{`${draw.percent}%`}</span>
      <span class="bar">
        <i style={{ width: `${width}%` }} />
      </span>
    </span>
  );
}

export function snapshotView(quota?: QuotaView): QuotaView | undefined {
  return quota?.mode === "Legacy" || quota?.mode === "Unread" ? undefined : quota;
}

export function providerName(provider: string): string {
  if (provider === "antigravity") return "Antigravity";
  if (provider === "muse") return "Muse Code";
  return provider === "claude" ? "Claude" : provider === "codex" ? "Codex" : provider;
}

function quotaNotice(view: QuotaView): string {
  if (view.mode === "Unavailable") return "Unavailable";
  if (view.rows.length) return "";
  return view.mode === "Complete" ? "No quota accounts" : "Inventory incomplete";
}

function provenance(row: QuotaRowView): string {
  return row.sources.map((source) => [source.host && `host ${source.host}`, source.seat && `seat ${source.seat}`]
    .filter(Boolean).join(" · ") || (row.kind === "source" ? source.key.slice(-8) : "")).filter(Boolean).join(", ");
}

function quotaName(row: QuotaRowView, view: QuotaView): string {
  const provider = providerName(row.provider);
  if (nodeSubscription(row.provider)) return [provider, row.label, "used"].join(" · ");
  if (row.kind === "source") {
    const source = provenance(row);
    const duplicate = view.rows.some((other) => other.kind === "source" && other.key !== row.key &&
      other.provider === row.provider && provenance(other) === source);
    return [provider, "Account unknown", source, (!source || duplicate) && row.sourceKey].filter(Boolean).join(" · ");
  }
  return [provider, accountName(row, view)].join(" · ");
}

function markers(row: QuotaRowView): string {
  return [row.kind === "account" && row.current && "Current", row.kind === "account" && row.isDefault && "Default",
    row.unavailable && "Unavailable"].filter(Boolean).join(" · ");
}

export function quotaPercent(window: QuotaWindowView): number | null {
  return window.reset === "Expired" || window.freshness === "Expired" || window.freshness === "No reading yet"
    ? null : window.percent;
}

function value(window: QuotaWindowView, detail: boolean): string {
  const label = !detail && window.claim === "7d_oi" ? "Fable" : window.label;
  if (window.reset === "Expired" || window.freshness === "Expired") return `${label} Expired`;
  if (window.freshness === "No reading yet") return `${label} No reading yet`;
  const reading = window.percent === null ? window.status ?? (window.limited ? "Limited" : "Percentage unknown") : `${window.percent}%`;
  const notes = !detail ? [window.reset === "Reset unknown" && window.reset, window.freshness === "Stale" && "Stale",
    window.percent !== null && window.limited && "Limited"] : [];
  return [`${label} ${reading}`, ...notes].filter(Boolean).join(" · ");
}

export function quotaSummary(view: QuotaView): string {
  if (view.rows.length && !view.rows.some(inUsageBand)) return [quotaNotice(view), "Unattributed readings"].filter(Boolean).join(" · ");
  return [quotaNotice(view), ...view.rows.filter(inUsageBand).map((row) => [quotaName(row, view),
    row.windows.map((window) => value(window, false)).join(" · "), markers(row)].filter(Boolean).join(" "))]
    .filter(Boolean).join("; ");
}

function evidence(window: QuotaWindowView, now: number): JSX.Element | null {
  if (window.freshness === "No reading yet") return null;
  const age = window.age === null ? "Age unknown" : `${window.age}s ago`;
  if (window.reset === "Expired" || window.freshness === "Expired") return <span>{age}</span>;
  const reset = typeof window.reset === "number" ? `Resets in ${window.reset}s` : window.reset;
  return (
    <span title={typeof window.reset === "number" ? new Date((now + window.reset) * 1000).toLocaleString() : undefined}>
      {[reset, age, window.freshness, window.percent !== null && window.status,
        window.limited === undefined ? "Limit unknown" : window.limited ? "Limited" : "Not limited"].filter(Boolean).join(" · ")}
    </span>
  );
}

export function accountName(row: Extract<QuotaRowView, { kind: "account" }>, view: QuotaView): string {
  const duplicate = view.rows.some(other => other.kind === "account" && other.key !== row.key &&
    other.provider === row.provider && other.label === row.label);
  return [row.label, (duplicate || !row.label) && row.accountKey.slice(-8)].filter(Boolean).join(" · ");
}

const quotaColumns = {
  claude: [
    { claim: "5h", label: "5h", hue: "d5" },
    { claim: "7d", label: "7d", hue: "d7" },
    { claim: "7d_oi", label: "Fable", hue: "fb" },
  ],
  codex: [
    { claim: "primary", label: "Primary", hue: "d5" },
    { claim: "secondary", label: "Secondary", hue: "d7" },
  ],
};

function AccountBand({ view }: { view: QuotaView }): JSX.Element {
  const accounts = view.rows.filter(inUsageBand);
  return (
    <span class="quota-list">
      {quotaNotice(view)}
      {Array.from(new Set(accounts.map(row => row.provider)), provider => {
        const group = accounts.filter(row => row.provider === provider);
        const claude = provider === "claude";
        const subscription = nodeSubscription(provider);
        const columns = subscription ? Array.from(new Set(group.flatMap(row => row.windows.map(w => w.claim))))
          .sort().map(claim => ({
            claim, label: claim === "current" ? "Current" : claim === "weekly" ? "Weekly" : claim,
            hue: claim === "weekly" ? "d7" : "d5",
          })) : (claude ? quotaColumns.claude : quotaColumns.codex).filter(column =>
          group.some(row => row.windows.some(w => w.claim === column.claim)));
        return (
          <span key={provider} class={`quota-group ${provider}`} data-columns={columns.length}>
            <span class="quota-head">
              <span>{providerName(provider)}{subscription && " · used"}</span>
              {columns.map(({ claim, label, hue }) => (
                <span key={claim} class={hue}>{label}</span>
              ))}
              <span>Resets</span>
            </span>
            {group.map(row => {
              const reset = subscription ? row.windows.map(w => w.reset).filter((v): v is number => typeof v === "number")
                .sort((a, b) => a - b)[0] : row.windows.find(w => w.claim === (claude ? "7d" : "primary"))?.reset;
              return (
                <span class="quota-row" key={row.key}>
                  <strong class={row.kind === "account" && (row.isDefault || row.current) ? "active" : ""} title={quotaName(row, view)}>
                    {row.kind === "account" ? accountName(row, view) : row.label}
                    {subscription && !row.unavailable && row.windows.every(w => w.freshness === "No reading yet") && <small>No reading yet</small>}
                    {markers(row) && <small>{markers(row)}</small>}
                  </strong>
                  {columns.map(({ claim, hue }) => {
                    const w = row.windows.find(window => window.claim === claim);
                    if (!w) return <span key={claim} class="quota-empty">—</span>;
                    const percent = quotaPercent(w);
                    const level = w.limited ? "crit" : percent === null ? "" : levelOf(percent);
                    const duration = provider === "codex" ? w.label.split(" ")[1] : "";
                    const reading = percent !== null ? percent + "%" : w.freshness === "Expired" ? "Expired" :
                      w.freshness === "No reading yet" ? "—" : w.status ?? "—";
                    return (
                      <span key={w.claim} class={`quota-window uv ${hue} ${level}`} title={value(w, false)}>
                        <span class="v">{duration && duration + " "}{reading}</span>
                        {percent !== null && <span class="bar"><i style={{ width: `${percent}%` }} /></span>}
                        {w.freshness === "Stale" && <small>Stale</small>}
                      </span>
                    );
                  })}
                  <span class="quota-reset">{typeof reset === "number" ? durationText(reset) : reset === "Expired" ? "Expired" : "—"}</span>
                </span>
              );
            })}
          </span>
        );
      })}
      {!accounts.length && !!view.rows.length && <span>Unattributed readings ({view.rows.length})</span>}
    </span>
  );
}

export function QuotaRows({ view, now, detail = false }: { view: QuotaView; now: number; detail?: boolean }): JSX.Element {
  if (!detail) return <AccountBand view={view} />;
  const sources = view.rows.filter(row => !inUsageBand(row));
  const renderRow = (row: QuotaRowView) => (
    <span class="quota-row" key={row.key}>
      <strong>{quotaName(row, view)}</strong>{" "}
      <span class="quota-windows">
        {row.windows.map((window) => {
          const percent = quotaPercent(window);
          const level = percent === null ? "" : window.limited ? "crit" : levelOf(percent);
          const hue = window.claim === "7d_oi" ? "fb" : window.claim === "7d" || window.claim === "secondary" ? "d7" : "d5";
          return (
            <span class={`quota-window uv ${hue} ${level}`} key={window.claim}>
              <span class="v">{value(window, true)}</span>
              {percent !== null && <span class="bar"><i style={{ width: `${percent}%` }} /></span>}
              {evidence(window, now)}
            </span>
          );
        })}
      </span>
      {markers(row) && <span> · {markers(row)}</span>}
      {row.kind === "account" && provenance(row) && <span>{provenance(row)}</span>}
    </span>
  );
  return (
    <div class="quota-list detail">
      {quotaNotice(view)}
      {view.rows.filter(inUsageBand).map(renderRow)}
      {sources.length > 0 && (
        <details class="quota-sources">
          <summary>Unattributed readings ({sources.length})</summary>
          {sources.map(renderRow)}
        </details>
      )}
    </div>
  );
}

// UsageBand draws the usage band under the inbox head: a table with a row for each account, in the order of rows, and
// the columns 5h, 7d and Fable, then the last column. A limited account has the limited glyph in its dot's place, and its
// last column is the time until its limit lifts. A stale account that is not limited has its age in the last column, and
// an account with no drawn reading reads no reading yet. Under the table, a line totals the seven days' spend: what the seats billed, and what they list at. The line is not drawn
// while spend is null, which it is until a Spend read lands. A press on the band is onOpen; the gear opens the accounts
// and routes page through onAccounts. popover, when given, is the usage popover, which lies beside the band at its top
// right, or under 760px is a sheet over the page.
export function UsageBand({
  rows = [],
  quota,
  legacyUnavailable,
  now,
  spend,
  onOpen,
  onAccounts,
  popover,
}: UsageTableInput & {
  now: number;
  spend: SpendTotals | null;
  onOpen: () => void;
  onAccounts: () => void;
  popover?: JSX.Element;
}): JSX.Element {
  const view = snapshotView(quota);
  return (
    <section class="uband" aria-label="usage" onClick={() => onOpen()}>
      <div class="ugrid">
        <span class="hd nm">
          {view ? "Usage" : "Claude"}
          <button
            type="button"
            class="ctlq"
            aria-label="Accounts and routes"
            title="Accounts and routes"
            onClick={(event) => {
              // The gear is a control of the band, so its press does not also open the band.
              event.stopPropagation();
              onAccounts();
            }}
          >
            <Icon name="gear" />
          </button>
        </span>
        {view ? (
          <button type="button" class="quota-trigger" aria-label={quotaSummary(view)}>
            <QuotaRows view={view} now={now} />
          </button>
        ) : (
          <>
            <span class="hd c5">5h</span>
            <span class="hd c7">7d</span>
            <span class="hd cf">Fable</span>
            <span class="hd">resets</span>
            {rows.map((row) => {
              const classes = ["urow", row.none ? "span" : ""].filter((name) => name !== "");
              return (
                <div
                  key={row.account.id}
                  class={classes.join(" ")}
                  title={row.account.plan === "" ? row.account.name : `${row.account.name} · ${row.account.plan}`}
                >
                  <span class="uname">
                    {marker(row)}
                    <span class="t">{row.account.name}</span>
                  </span>
                  {row.windows.map((draw, index) => windowCell(draw, windowHues[index]))}
                  <span class={row.last.kind === "age" ? "urs stale" : "urs"}>{lastText(row.last, now)}</span>
                  {row.none && <span class="note">no reading yet</span>}
                </div>
              );
            })}
          </>
        )}
      </div>
      {legacyUnavailable && <strong role="status">Unavailable</strong>}
      {spend !== null && (
        <div class="uspend">
          <span class="lbl">Billed 7d</span> <span class="amt">{dollarsText(spend.billed)}</span>{" "}
          <span>list {dollarsText(spend.list)}</span>
        </div>
      )}
      {popover}
    </section>
  );
}
