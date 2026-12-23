import { useEffect, useRef, useState } from "preact/hooks";
import { AccountAdd } from "../accountadd";
import { removeAccount } from "../accountstable";
import { couldNotTell, nothingChanged } from "../accountswrite";
import type { Clients } from "../actions";
import { ageText } from "../inboxrow";
import { setDefault } from "../usageuse";
import { Icon } from "../glyphs";
import { QuotaRows, accountName, providerName, quotaPercent } from "../usageband";
import { type BandRow, dollarsText, type SpendTotals } from "../usagemodel";
import { SpendFoot, resetTip, untilText } from "../usagepopover";
import type { QuotaRowView, QuotaView } from "../usagequotaview";

interface Gauge {
  label: string;
  percent: number | null;
  reset: number | null;
  note?: string;
  status?: string;
  slot: number;
}

interface UsageItem {
  key: string;
  provider: string;
  account: string;
  note?: string;
  windows: Gauge[];
  stored?: BandRow;
  current?: boolean;
  isDefault?: boolean;
  source?: string;
}

interface Group extends Pick<UsageItem, "provider" | "account" | "windows" | "note"> {
  extra: number;
  items: UsageItem[];
}

const slots = new Map([["current", 0], ["weekly", 1], ["5h", 0], ["primary", 0], ["7d", 1], ["secondary", 1], ["7d_oi", 2]]);

function snapshotItem(row: QuotaRowView, view: QuotaView, now: number, stored?: BandRow): UsageItem {
  const windows = row.windows.map(w => ({
    label: w.claim === "7d_oi" ? "Fable" : w.label.replace(/^(Primary|Secondary) /, ""),
    percent: quotaPercent(w), status: w.status,
    reset: typeof w.reset === "number" ? now + w.reset : null,
    note: w.limited ? "Limited" : w.freshness === "No reading yet" || w.freshness === "Stale" || w.freshness === "Expired" ? w.freshness : undefined,
    slot: slots.get(w.claim) ?? 3,
  })).sort((a,b) => a.slot - b.slot);
  return {
    key: row.key, provider: providerName(row.provider),
    account: row.kind === "account" ? accountName(row, view) : row.label,
    source: row.sources.map(s => [s.host,s.seat].filter(Boolean).join(" · ")).filter(Boolean).join(", "),
    note: row.unavailable ? "Unavailable" : undefined,
    windows, stored, current: row.kind === "account" && row.current,
    isDefault: stored?.isDefault ?? (row.kind === "account" && row.isDefault),
  };
}

function priority(item: UsageItem): number {
  if (item.current) return 4;
  if (item.isDefault) return 3;
  return item.windows.some(w => w.percent !== null) ? 2 : 1;
}

// Only a verified link to a still-listed account can put actions beside a sample.
// Keep unlinked stored accounts reachable even before their first successful ping.
export function usageGroups(rows: readonly BandRow[], view: QuotaView | undefined, now: number): Group[] {
  const byID = new Map(rows.map(row => [row.account.id, row]));
  const items: UsageItem[] = [];
  if (view) for (const row of view.rows) {
    const stored = row.kind === "account" && row.storedAccountId ? byID.get(row.storedAccountId) : undefined;
    if (stored) byID.delete(stored.account.id);
    items.push(snapshotItem(row, view, now, stored));
  }
  for (const stored of byID.values()) {
    const {id,name,provider} = stored.account;
    const display = provider === "openai" ? "Codex" : providerName(provider === "anthropic" || !provider ? "claude" : provider);
    items.push({
      key: "stored:"+id, provider: display,
      account:name, stored, isDefault:stored.isDefault,
      note: stored.limited ? "Limited" : stored.stale !== null ? "Stale" : undefined,
      windows: view ? [] : stored.windows.flatMap((w,i) => w ? [{label:["5h","7d","Fable"][i],percent:w.percent,reset:w.reset,slot:i}] : []),
    });
  }
  return [...new Set(items.map(item => item.provider))].sort().map(provider => {
    const members = items.filter(item => item.provider === provider);
    const selected = members.reduce((a,b) => priority(b) > priority(a) ? b : a);
    return {...selected, extra:members.length-1, items:members};
  });
}

interface Readout {
  groups: Group[];
  now: number;
  spend: SpendTotals | null;
  status: string;
}

const paths: Record<string,string> = {
  Antigravity:"M2 19C8 17 8 5 12 5s4 12 10 14M8 18q4-7 8 0",
  Claude:Array.from({length:13},(_,i) => {
    const a = i*2*Math.PI/13;
    return "M12 12l"+10*Math.cos(a)+" "+10*Math.sin(a);
  }).join(""),
  Codex:"M4 5l7 7-7 7m9 0h7",
  "Muse Code":"M3 10v4m4.5-9v14M12 2v20m4.5-15v10M21 10v4",
};

function ProviderMark({name}: {name:string}) {
  return <svg class="u-mark" viewBox="0 0 24 24" aria-hidden="true"><path d={paths[name] ?? "M4 12h16M12 4v16"}/></svg>;
}

function Metric({gauge, now, placeholder}: {gauge: Gauge; now: number; placeholder?: boolean}) {
  const {label, percent, reset, note} = gauge;
  return <span class={`${placeholder ? "u-empty" : "u-metric"} u-${gauge.slot}`} data-empty={percent === null}
    title={[label, note, reset ? resetTip(reset,now) : !note && "Reset unknown"].filter(Boolean).join(" · ")}>
    <span class="u-label">{label}</span>
    <span class="u-bar"><i style={{width: Math.max(0, Math.min(percent ?? 0, 100)) + "%"}}/></span>
    <strong>{percent === null ? "—" : percent + "%"}</strong>
  </span>;
}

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

function columnLabels(provider: string): string[] {
  if (provider === "Claude") return ["5h","7d","Fable"];
  if (provider === "Codex") return ["Primary","Secondary"];
  return ["Current","Weekly"];
}

export function UsageStrip({groups, now, spend, status, open, selected, toggle}: Readout & {
  open: boolean; selected?: string; toggle: (provider?: string) => void;
}) {
  return <div class="u-strip" onPointerDown={event => event.stopPropagation()}>
    {status && <span class="u-status" role="status">{status}</span>}
    <div class="u-groups" style={{"--providers": Math.max(1,groups.length)}}>
      {groups.map(group => {
        const next = nextReset(group.windows, now);
        const note = group.note || group.windows.find(w => w.note === "Limited" || w.note === "Stale")?.note ||
          (!group.windows.length ? "No readings" : !next ? group.windows.every(w => w.note === "No reading yet") ? "No data" : "Reset unknown" : "");
        return <button key={group.provider} type="button" class="u-provider" data-provider={group.provider}
          aria-haspopup="dialog" aria-expanded={open && selected === group.provider} onClick={() => toggle(group.provider)}>
          <ProviderMark name={group.provider}/>
          <span class="u-name" title={group.account}>
            <b>{group.provider}{group.extra > 0 && <small>{group.extra+1}</small>}</b>
            <span class="u-account">{group.account}</span>
          </span>
          <span class="u-gauges">
            {columnLabels(group.provider).map((label,slot) => {
              const w = group.windows.find(gauge => gauge.slot === slot);
              return <Metric key={slot} gauge={w ?? {label,slot,reset:null,percent:null,note:"No reading yet"}} now={now} placeholder={!w}/>;
            })}
          </span>
          <span class="u-next">
            {note ? <span class="u-note">{note}</span> : <span><Icon name="clock"/> Resets</span>}
            {next && <span class="u-clock" title={next.label + " " + resetTip(next.at, now)}>{countdown(next.at, now)}</span>}
          </span>
        </button>;
      })}
    </div>
    <button type="button" class="u-total" aria-label="Account usage" aria-haspopup="dialog" aria-expanded={open} onClick={() => toggle()}>
      {spend && <span>Billed 7d<b>{dollarsText(spend.billed)}</b></span>}
      <Icon name="chevronDown"/>
    </button>
  </div>;
}

interface DetailProps extends Readout {
  selected?: string;
  select: (provider: string) => void;
  close: () => void;
  onAccounts: () => void;
  quota?: QuotaView;
  clients: Clients;
  refresh: () => Promise<void>;
}

type Prompt = {kind:"add"} | {kind:"use" | "remove" | "clear"; item: UsageItem};
const access = new Map([["active","Active"], ["expired","Expired"], ["rejected","Rejected"]]);

function AccountLine({item, now, ask}: {item: UsageItem; now:number; ask:(prompt: Prompt)=>void}) {
  const {stored, windows, provider} = item;
  const account = stored?.account;
  const ping = account?.lastPingAt;
  const state = access.get(account?.accessStatus ?? "") ?? "Unknown";
  const next = nextReset(windows,now);
  const note = item.note || windows.find(w => w.note === "Limited" || w.note === "Stale")?.note;
  const detail = [account?.plan, item.source, item.current && "Current", note].filter(Boolean).join(" · ");
  return <div class="u-record" data-default={item.isDefault} data-account={account?.id}>
    <div class="u-who"><b>{item.account}</b>{detail && <span title={detail}>{detail}</span>}</div>
    <span class="u-access" data-state={state}>{state}</span>
    <span class="u-ping" title={ping === undefined ? "No recorded ping" : new Date(Number(ping)*1000).toLocaleString()}>
      {ping === undefined ? "—" : ageText(Number(ping), now)+" ago"}
    </span>
    {columnLabels(provider).map((label,slot) => {
      const gauge = windows.find(w => w.slot === slot);
      return <Metric key={slot} gauge={gauge ?? {label,slot,percent:null,reset:null,note:"No reading yet"}} now={now}/>;
    })}
    <span class="u-reset" title={next && next.label+" "+resetTip(next.at,now)}>{next ? countdown(next.at,now) : "—"}</span>
    <div class="u-actions">
      {item.isDefault ? <strong><Icon name="check"/> Default</strong> :
        account && state !== "Expired" && state !== "Rejected" &&
          <button type="button" class="u-use" aria-label={"Use "+account.name} onClick={() => ask({kind:"use",item})}>Use</button>}
      {account && <button type="button" class="u-delete" aria-label={"Remove "+account.name} title={"Remove "+account.name}
        onClick={() => ask({kind:stored.isDefault ? "clear" : "remove",item})}>
        <svg viewBox="0 0 24 24" aria-hidden="true"><path d="M3 6h18M9 6V3h6v3M6 6l1 15h10l1-15M10 10v7m4-7v7"/></svg>
      </button>}
    </div>
  </div>;
}

export function UsageDetail({groups, selected, select, status, now, spend, clients, quota, close, onAccounts, refresh}: DetailProps) {
  const root = useRef<HTMLDivElement>(null);
  const dialog = useRef<HTMLDialogElement>(null);
  const [prompt,setPrompt] = useState<Prompt|null>(null);
  const [notice,setNotice] = useState("");
  const [busy,setBusy] = useState(false);
  const group = groups.find(g => g.provider === selected) ?? groups.find(g => g.provider === "Claude") ?? groups[0];
  const provider = group?.provider ?? "Claude";
  const labels = columnLabels(provider);
  const items = group?.items ?? [];
  const overage = group?.windows.find(w => w.label === "overage");
  const target = prompt && prompt.kind !== "add" ? prompt.item : undefined;
  const account = target?.stored?.account;
  // Do not transfer a confirmation to a new link, a renamed account or a changed default.
  const invalid = target && !items.some(i => i.key === target.key && i.stored && i.stored.account.id === account?.id &&
    i.stored.account.name === account.name && i.isDefault === target.isDefault && i.stored.account.accessStatus === account.accessStatus);
  useEffect(() => {
    if (!prompt || (invalid && !busy)) {
      dialog.current?.close();
      if (invalid) setPrompt(null);
    } else if (!dialog.current?.open) dialog.current?.showModal();
  },[prompt,invalid,busy]);
  useEffect(() => {
    const key = (event: KeyboardEvent) => {
      if (event.key !== "Escape") return;
      if (!prompt) close();
      else if (!busy) setPrompt(null);
    };
    const outside = (event: Event) => {
      if (!prompt && event.target instanceof Node && !root.current?.contains(event.target)) close();
    };
    document.addEventListener("keydown",key);
    document.addEventListener("pointerdown",outside);
    return () => {
      document.removeEventListener("keydown",key);
      document.removeEventListener("pointerdown",outside);
    };
  },[prompt,busy,close]);

  const ask = (action: Prompt) => { setNotice(""); setPrompt(action); };
  const reread = async () => { await refresh(); return null; };
  const confirm = async () => {
    if (!account || !prompt || invalid || busy) return;
    setBusy(true);
    if (prompt.kind === "remove") {
      const note = await removeAccount(clients,account,() => {},reread);
      if (!note) await refresh();
      setNotice(note?.text ?? account.name+" removed.");
    } else {
      const clear = prompt.kind === "clear";
      const outcome = await setDefault(clients.accounts,clear ? "" : account.id);
      await refresh();
      setNotice(outcome.kind === "refused" ? outcome.reason+" "+nothingChanged : outcome.kind === "unknown" ? couldNotTell :
        clear ? "Default cleared. You can now remove "+account.name+"." : account.name+" is the default account.");
    }
    setBusy(false);
    setPrompt(null);
  };
  const remove = prompt?.kind === "remove";
  const clear = prompt?.kind === "clear";
  return <div class="upop u-detail" role="dialog" aria-label="Account usage" ref={root}>
    <header><h2>Account usage</h2>
      {overage && <span class="u-overage">Overage <b>{overage.percent === null ? overage.status || "—" : overage.percent+"%"}</b></span>}
      {spend && <span>Billed 7d <b>{dollarsText(spend.billed)}</b></span>}
      <button type="button" aria-label="Close usage" onClick={close}><Icon name="close"/></button>
    </header>
    <div class="u-tabs">
      {groups.map(g => <button type="button" key={g.provider} data-provider={g.provider} aria-pressed={provider === g.provider}
        onClick={() => {setNotice("");select(g.provider);}}>
        <ProviderMark name={g.provider}/>{g.provider}<small>{g.extra+1}</small>
      </button>)}
    </div>
    {status && <p role="status">{status}</p>}
    {notice && <p role="status">{notice}</p>}
    <div class="u-table" data-provider={provider} style={{"--columns":labels.length}}>
      <div class="u-record u-head">
        <span>Account</span><span>Access</span><span>Last ping</span>
        {labels.map(label => <span key={label}>{label}</span>)}<span>Next reset</span>
      </div>
      <div class="u-rows" key={provider}>
        {items.map(item => <AccountLine key={item.key} item={item} now={now} ask={ask}/>)}
      </div>
    </div>
    <footer>
      <div><span>Unpinned directories use the default account.</span>
        <button class="u-link" type="button" onClick={onAccounts}>Accounts and routes</button>
      </div>
      <button type="button" class="u-primary" onClick={() => ask({kind:"add"})}><Icon name="plus"/>Add account</button>
    </footer>
    {(quota || spend) && <details class="u-breakdown">
      <summary>Window details and billing</summary>
      {quota && <QuotaRows view={quota} detail now={now}/>}
      {spend && <SpendFoot spend={spend}/>}
    </details>}
    <dialog class="u-confirm" ref={dialog} aria-labelledby="usage-action" onCancel={event => {event.preventDefault(); if(!busy) setPrompt(null);}}>
      {prompt?.kind === "add" ? <>
        <h2 id="usage-action">Add a Claude account</h2>
        <AccountAdd clients={clients} added={() => {select("Claude"); void refresh();}} reread={reread}
          close={note => { setPrompt(null); setNotice(note ?? ""); }}/>
      </> : account && <>
        <h2 id="usage-action">{remove ? "Remove "+account.name+"?" : clear ? "Clear the default account?" : "Use "+account.name+" by default?"}</h2>
        <p>{remove ? "This removes the account from Orrery." : clear ?
          account.name+" is the default. Choose another account first or clear the default to use your own login. This step keeps the account." :
          "New requests from unpinned directories will use "+account.name+". Pinned directories stay as they are."}</p>
        <div class="u-buttons">
          <button type="button" disabled={busy} onClick={() => setPrompt(null)}>Cancel</button>
          <button type="button" disabled={busy || !!invalid} class={remove ? "u-danger" : "u-primary"} onClick={() => void confirm()}>
            {remove ? "Remove account" : clear ? "Clear default" : "Make default"}
          </button>
        </div>
      </>}
    </dialog>
  </div>;
}
