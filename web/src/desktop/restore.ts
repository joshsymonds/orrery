import { hostOffline } from "../hostreach";
import type { Row } from "../rows";
import type { AppInputs, ViewContext } from "./context";
import { durableSession, rowTarget, type Pane, type Tab } from "./contracts";

export type Resolution =
  | { availability: "pending" | "missing" }
  | { availability: "ready"; row: Row };
export type RestoreConversation = (pane: Pane, app: AppInputs) => Resolution;

// Native snapshots clone panes. Keep the opening only in this renderer,
// scoped to its client and the freshly allocated native pane ID.
type Opening = { identity: string; pending: boolean };
const openings = new WeakMap<AppInputs["clients"], Map<string, Opening>>();

function liveKey(row: Row) {
  if (row.kind === "pane" && !row.archiveId && row.liveIdentity && !row.unreachable) {
    return JSON.stringify([row.host, row.id, row.liveIdentity]);
  }
}

function liveRow(pane: Pane, app: AppInputs & { panesComplete?: boolean }, identity: string) {
  const target = pane.target;
  const complete = app.panesComplete ?? (app.rowsComplete !== false && !app.listFailed);
  if (!identity || target.kind !== "pane" || target.session || app.host === null || !complete ||
      app.answered === false || app.suspended ||
      hostOffline(app.host?.hosts.find(entry => entry.name === target.host), app.now)) return;
  const matches = app.rows.filter(row => row.kind === "pane" && row.host === target.host && row.id === target.pane);
  const row = matches[0];
  if (matches.length === 1 && liveKey(row) === identity) return row;
}

export function bindLivePane(pane: Pane, row: Row, app: AppInputs): boolean {
  return !!stageLivePane(pane, row, app);
}

export function stageLivePane(pane: Pane, row: Row, app: AppInputs) {
  const key = liveKey(row);
  if (!pane.draft && !pane.anchor && key) return bind(pane, key, app);
}

function bind(pane: Pane, identity: string, app: AppInputs, pending = false) {
  if (pane.target.kind !== "pane" || pane.target.session || !identity) return;
  if (!pending && !liveRow(pane, app, identity)) return;
  const active = openings.get(app.clients) ?? new Map<string, Opening>();
  if (active.has(pane.id)) return;
  const opening = { identity, pending };
  active.set(pane.id, opening);
  openings.set(app.clients, active);
  return () => {
    if (active.get(pane.id) === opening) active.delete(pane.id);
  };
}

export function forgetLivePane(clients: AppInputs["clients"], id: string) {
  openings.get(clients)?.delete(id);
}

export function resetLivePanes(clients: AppInputs["clients"]) {
  openings.delete(clients);
}

export const restoreConversation: RestoreConversation = (pane, app) => {
  const session = durableSession(pane.target);
  if (pane.target.kind === "pane" && !session) {
    const opening = openings.get(app.clients)?.get(pane.id);
    // A newly created window can receive its offer before its first poll.
    // Only that offer may wait. An interrupted existing watch stays retired.
    if (opening?.pending && app.answered === false) return { availability: "pending" };
    if (opening) {
      const row = liveRow(pane, app, opening.identity);
      if (row) {
        opening.pending = false;
        return { availability: "ready", row };
      }
    }
    forgetLivePane(app.clients, pane.id);
  }
  const matches = session === null ? [] : app.rows.filter(row => durableSession(rowTarget(row)) === session);
  // A conversation may have moved to another host or ceased to be
  // pane-backed. Its old host/pane alone never identifies it.
  if (matches.length === 1) return { availability: "ready", row: matches[0] };
  const complete = app.rowsComplete ?? (app.answered !== false && !app.listFailed);
  return { availability: complete ? "missing" : "pending" };
};

type LiveBinding = { pane: string; identity: string };

// Revalidate each side, including an unselected split. A saved target by
// itself can never supply an identity for a move or duplicate.
export function liveBindings(tab: Tab, app: AppInputs): LiveBinding[] {
  const bindings: LiveBinding[] = [];
  for (const pane of tab.panes) {
    if (pane.target.kind !== "pane" || pane.target.session) continue;
    const identity = openings.get(app.clients)?.get(pane.id)?.identity;
    if (identity && restoreConversation(pane, app).availability === "ready") {
      bindings.push({ pane: pane.id, identity });
    }
  }
  return bindings;
}

// Install before the host can echo the snapshot. A failed acknowledgement
// or compare-and-swap must release only this attempt's new bindings.
export function bindLiveTransfer(tab: Tab, live: LiveBinding[] | undefined, app: AppInputs) {
  const rollback: (() => void)[] = [];
  for (const pane of tab.panes) {
    const matches = live?.filter(entry => entry.pane === pane.id);
    if (matches?.length !== 1) continue;
    const undo = bind(pane, matches[0].identity, app, app.answered === false);
    if (undo) rollback.push(undo);
  }
  return () => {
    for (const undo of rollback) undo();
  };
}

export function bindLiveCopy(original: Tab, copy: Tab, app: AppInputs) {
  const live = liveBindings(original, app).map(({pane, identity}) => ({
    pane: copy.panes[original.panes.findIndex(p => p.id === pane)].id, identity,
  }));
  return bindLiveTransfer(copy, live, app);
}

// sourceTitle also looks up linked panes by address. Hide every occupant
// of a retired address from this tab without changing the global inventory.
export function liveTitleRows(tab: Tab, rows: Row[], app?: AppInputs) {
  for (const pane of tab.panes) {
    const target = pane.target;
    if (target.kind !== "pane" || target.session) continue;
    if (app && restoreConversation(pane, app).availability === "ready") continue;
    // A linked occupant can still be the other side's durable conversation.
    rows = rows.filter(row => row.kind !== "pane" || row.host !== target.host || row.id !== target.pane ||
      (pane.id !== tab.selectedPane && !!row.archiveId));
  }
  return rows;
}

export function ownsRow(view: ViewContext | null, row: Row): view is ViewContext {
  const session = durableSession(rowTarget(row));
  if (!view) return false;
  if (session) return durableSession(view.pane.target) === session;
  const key = liveKey(row);
  const target = view.pane.target;
  const opening = openings.get(view.app.clients)?.get(view.pane.id);
  return target.kind === "pane" && !target.session && row.kind === "pane" && target.host === row.host &&
    target.pane === row.id && !!key && !opening?.pending && opening?.identity === key;
}

export function selected(view: ViewContext) {
  return view.owner?.window === view.bridge.scope.window && view.owner.window === view.window.id &&
    view.owner.tab === view.tab.id &&
    view.owner.pane === view.pane.id && view.window.selected === view.tab.id &&
    view.tab.selectedPane === view.pane.id;
}

// Explicit retry and foreground reads can overtake a poll. The invocation
// order also fences headless-only snapshots whose server sequence is zero.
export function desktopRowReads() {
  let latest = 0;
  let sequence = 0n;
  return () => {
    const ticket = ++latest;
    return (answer: { complete: boolean; seq: bigint }) => {
      if (ticket !== latest || (answer.complete && answer.seq < sequence)) return false;
      if (answer.complete) sequence = answer.seq;
      return true;
    };
  };
}
