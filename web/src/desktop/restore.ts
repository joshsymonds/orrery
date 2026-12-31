import { hostOffline } from "../hostreach";
import type { Row } from "../rows";
import type { AppInputs, ViewContext } from "./context";
import { durableSession, rowTarget, type Pane } from "./contracts";

export type Resolution =
  | { availability: "pending" | "missing" }
  | { availability: "ready"; row: Row };
export type RestoreConversation = (pane: Pane, app: AppInputs) => Resolution;

// Native snapshots clone panes. Keep the opening only in this renderer,
// scoped to its client and the freshly allocated native pane ID.
const openings = new WeakMap<AppInputs["clients"], Map<string, string>>();

function liveKey(row: Row) {
  if (row.kind === "pane" && !row.archiveId && row.liveIdentity && !row.unreachable) {
    return JSON.stringify([row.host, row.id, row.liveIdentity]);
  }
}

function liveRow(pane: Pane, app: AppInputs, identity?: string) {
  const target = pane.target;
  if (!identity || target.kind !== "pane" || target.session || app.host === null || app.rowsComplete === false ||
      app.answered === false || app.listFailed || app.suspended ||
      hostOffline(app.host?.hosts.find(entry => entry.name === target.host), app.now)) return;
  const matches = app.rows.filter(row => row.kind === "pane" && row.host === target.host && row.id === target.pane);
  const row = matches[0];
  if (matches.length === 1 && liveKey(row) === identity) return row;
}

export function bindLivePane(pane: Pane, row: Row, app: AppInputs): boolean {
  const key = liveKey(row);
  if (pane.draft || pane.anchor || !key || !liveRow(pane, app, key)) return false;
  const active = openings.get(app.clients) ?? new Map<string, string>();
  if (active.has(pane.id)) return false;
  active.set(pane.id, key);
  openings.set(app.clients, active);
  return true;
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
    const row = liveRow(pane, app, openings.get(app.clients)?.get(pane.id));
    if (row) return { availability: "ready", row };
    forgetLivePane(app.clients, pane.id);
  }
  const matches = session === null ? [] : app.rows.filter(row => durableSession(rowTarget(row)) === session);
  // A conversation may have moved to another host or ceased to be
  // pane-backed. Its old host/pane alone never identifies it.
  if (matches.length === 1) return { availability: "ready", row: matches[0] };
  const complete = app.rowsComplete ?? (app.answered !== false && !app.listFailed);
  return { availability: complete ? "missing" : "pending" };
};

export function ownsRow(view: ViewContext | null, row: Row): view is ViewContext {
  const session = durableSession(rowTarget(row));
  if (!view) return false;
  if (session) return durableSession(view.pane.target) === session;
  const key = liveKey(row);
  const target = view.pane.target;
  return target.kind === "pane" && !target.session && row.kind === "pane" && target.host === row.host &&
    target.pane === row.id && !!key && openings.get(view.app.clients)?.get(view.pane.id) === key;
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
