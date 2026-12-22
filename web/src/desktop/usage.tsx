import { Icon } from "../glyphs";
import { accountName, providerName, quotaPercent } from "../usageband";
import { type BandRow, dollarsText, type SpendTotals } from "../usagemodel";
import { resetTip, untilText } from "../usagepopover";
import { nodeSubscription } from "../usagequotaview";
import type { QuotaRowView, QuotaView } from "../usagequotaview";

interface Gauge {
  label: string;
  percent: number | null;
  reset: number | null;
  note?: string;
  slot: number;
}

interface Group {
  provider: string;
  account: string;
  note?: string;
  windows: Gauge[];
  extra: number;
}

const slots = new Map([["current", 0], ["weekly", 1], ["5h", 0], ["primary", 0], ["7d", 1], ["secondary", 1], ["7d_oi", 2]]);

function snapshotGroup(row: QuotaRowView, view: QuotaView, now: number, extra: number): Group {
  const windows = row.windows.map(w => ({
    label: w.claim === "7d_oi" ? "Fable" : w.label.replace(/^(Primary|Secondary) /, ""),
    percent: quotaPercent(w),
    reset: typeof w.reset === "number" ? now + w.reset : null,
    note: w.limited ? "Limited" : w.freshness === "No reading yet" || w.freshness === "Stale" || w.freshness === "Expired" ? w.freshness : undefined,
    slot: slots.get(w.claim) ?? 3,
  })).sort((a,b) => a.slot - b.slot);
  return {
    provider: providerName(row.provider) + (nodeSubscription(row.provider) ? " · used" : ""),
    account: row.kind === "account" ? accountName(row, view) : row.label,
    note: row.unavailable && view.mode !== "Unavailable" ? "Unavailable" : undefined,
    windows, extra,
  };
}

// The strip has one place per provider. Prefer the verified current account,
// then the default, then an account with readings. The popover retains every row.
function priority(row: QuotaRowView): number {
  if (row.kind === "source") return 0;
  if (row.current) return 4;
  if (row.isDefault) return 3;
  return row.windows.some(w => quotaPercent(w) !== null) ? 2 : 1;
}

export function usageGroups(rows: readonly BandRow[], view: QuotaView | undefined, now: number): Group[] {
  if (!view) {
    const row = rows.find(r => r.isDefault) ?? rows.find(r => !r.none) ?? rows[0];
    if (!row) return [];
    return [{
      provider: "Claude", account: row.account.name, extra: rows.length - 1,
      note: row.limited ? "Limited" : row.stale !== null ? "Stale" : undefined,
      windows: row.windows.flatMap((w,i) => w ? [{label: ["5h","7d","Fable"][i], percent:w.percent, reset:w.reset, slot:i}] : []),
    }];
  }
  const providers = [...new Set(view.rows.map(r => r.provider))].sort();
  return providers.map(provider => {
    const candidates = view.rows.filter(r => r.provider === provider);
    const selected = candidates.reduce((a,b) => priority(b) > priority(a) ? b : a);
    return snapshotGroup(selected, view, now, candidates.length - 1);
  });
}

interface Readout {
  groups: Group[];
  now: number;
  spend: SpendTotals | null;
  status: string;
}

function Metric({gauge, now}: {gauge: Gauge; now: number}) {
  const {label, percent, reset, note} = gauge;
  return <span class={`u-metric u-${gauge.slot}`} title={[note, reset && resetTip(reset,now)].filter(Boolean).join(" · ")}>
    <span class="u-label">{label}</span>
    <span class="u-bar"><i style={{width: Math.max(0, Math.min(percent ?? 0, 100)) + "%"}}/></span>
    <strong>{percent === null ? "—" : percent + "%"}</strong>
  </span>;
}

function Name({group}: {group: Group}) {
  return <span class="u-name" title={group.account}>{group.provider}
    <span class="u-account">{group.account}</span>
    {group.extra > 0 && <small>+{group.extra}</small>}
  </span>;
}

// Providers can omit a window or assign either duration to the primary slot.
// The clock follows the next known reset for this account, independent of slot.
function nextReset(windows: Gauge[], now: number) {
  let next: {label: string; at: number} | undefined;
  for (const {label, reset} of windows) {
    if (reset !== null && reset > now && (!next || reset < next.at)) next = {label, at:reset};
  }
  return next;
}

function countdown(at: number, now: number): string {
  const hours = Math.floor((at - now) / 3600);
  if (hours >= 24) return `${Math.floor(hours / 24)}d ${hours % 24}h`;
  return at - now < 60 ? "<1m" : untilText(at,now);
}

export function UsageStrip({groups, now, spend, status, open, toggle}: Readout & {open: boolean; toggle: () => void}) {
  return <button class="u-strip" type="button" aria-label="Account usage" aria-haspopup="dialog" aria-expanded={open}
    onPointerDown={event => event.stopPropagation()} onClick={toggle}>
    <span class="u-groups">
      {status && <span>{status}</span>}
      {groups.map(group => {
        const next = nextReset(group.windows, now);
        const note = group.note || group.windows.find(w => w.note)?.note ||
          (!group.windows.length ? "No readings" : !next ? "Reset unknown" : "");
        return <span key={group.provider} class="u-provider">
          <Name group={group}/>
          {group.windows.map(gauge => <Metric gauge={gauge} now={now}/>)}
          {note && <span class="u-note">{note}</span>}
          {next && <span class="u-clock" title={next.label + " " + resetTip(next.at, now)}>
            <Icon name="clock"/>{countdown(next.at, now)}
          </span>}
        </span>;
      })}
    </span>
    {spend && <span class="u-total"><span>Billed 7d</span><b>{dollarsText(spend.billed)}</b></span>}
    <span class="u-caret"><Icon name="chevronDown"/></span>
  </button>;
}

const localTime = new Intl.DateTimeFormat(undefined, {weekday:"short", hour:"numeric", minute:"2-digit"});

export function UsageDetail({groups, now, spend, status, close}: Readout & {close: () => void}) {
  return <div class="u-detail">
    <header><b>Account usage</b><button type="button" aria-label="Close usage" onClick={close}>×</button></header>
    {status && <p>{status}</p>}
    {groups.map(group => <div key={group.provider} class="u-group">
      <div class="u-header"><Name group={group}/>{group.note}</div>
      {group.windows.map(gauge => <div class="u-row">
        <Metric gauge={gauge} now={now}/>
        <span>{gauge.note && <small>{gauge.note} </small>}{gauge.reset ? localTime.format(gauge.reset*1000) : !gauge.note && "Reset unknown"}</span>
      </div>)}
    </div>)}
    {spend && <div class="u-bill"><span>Billed over 7 days</span><strong>{dollarsText(spend.billed)}</strong></div>}
    <footer>Percent used · Local reset times</footer>
  </div>;
}
