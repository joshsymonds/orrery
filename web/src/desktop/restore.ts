import type { Row } from "../rows";
import type { AppInputs, ViewContext } from "./context";
import { durableSession, rowTarget, type Pane } from "./contracts";

export type Resolution =
  | { availability: "pending" | "missing" }
  | { availability: "ready"; row: Row };
export type RestoreConversation = (pane: Pane, app: AppInputs) => Resolution;

export const restoreConversation: RestoreConversation = (pane, app) => {
  const session = durableSession(pane.target);
  const matches = session === null ? [] : app.rows.filter(row => durableSession(rowTarget(row)) === session);
  // A conversation may have moved to another host or ceased to be
  // pane-backed. Its old host/pane alone never identifies it.
  if (matches.length === 1) return { availability: "ready", row: matches[0] };
  const complete = app.rowsComplete ?? (app.answered !== false && !app.listFailed);
  return { availability: complete ? "missing" : "pending" };
};

export function ownsRow(view: ViewContext | null, row: Row): view is ViewContext {
  const session = durableSession(rowTarget(row));
  return !!view && session !== null && durableSession(view.pane.target) === session;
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
