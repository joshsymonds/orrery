import { useLayoutEffect, useState } from "preact/hooks";
import { pendingSays } from "../pendingsay";
import { durableSession, setPaneDraft, type Pane, type Tab, type Workspace } from "./contracts";
import { newTab, type Controls } from "./tabs";

const prefix = "vada.field.read.";

function parse(raw: string | null) {
  try { return raw && JSON.parse(raw); } catch { return null; }
}

function id(value: unknown): value is string {
  return typeof value === "string" && !!value.trim() && !value.includes("\0");
}

interface Journal {
  key: string;
  session: string;
  tab: string;
  draft: string;
  observed?: string;
  pending?: string;
  anchor: Pane["anchor"];
}

function journals(storage: Storage, scope: string) {
  const keys = new Set<string>();
  for (let i = 0; i < storage.length; i++) {
    const key = storage.key(i);
    if (key?.startsWith(prefix)) keys.add(key.replace(/\.anchor$/, ""));
  }
  const entries: Journal[] = [];
  for (const key of keys) {
    const parts = parse(key.slice(prefix.length));
    if (!Array.isArray(parts) || parts.length !== 3 || parts[0] !== scope) continue;
    const [,session,copy] = parts;
    if (!id(session) || !id(copy)) continue;
    // A Director journals each Design independently within a native tab.
    const director = parse(copy);
    const tab = Array.isArray(director) && director.length === 2 ? director[0] : copy;
    if (!id(tab)) continue;
    const saved = parse(storage.getItem(key));
    const reading = parse(storage.getItem(key+".anchor"));
    const anchor = id(reading?.entry) && Number.isFinite(reading.offset)
      ? {entry:reading.entry, offset:reading.offset} : null;
    const draft = typeof saved?.draft === "string" ? saved.draft : "";
    const observed = typeof saved?.observed === "string" ? saved.observed : undefined;
    const pending = id(saved?.pending) ? saved.pending : undefined;
    if (draft || anchor) entries.push({key,tab,session,draft,observed,pending,anchor});
  }
  return entries;
}

function fits(pane: Pane, entry: Journal) {
  return (!entry.draft || !pane.draft || (pane.draft === entry.draft &&
    pane.draftPromptId === entry.observed && pane.draftPendingId === entry.pending)) &&
    (!entry.anchor || !pane.anchor || (pane.anchor.entry === entry.anchor.entry &&
      pane.anchor.offset === entry.anchor.offset));
}

async function recover(storage: Storage, entries: Journal[], controls: Controls, active: () => boolean) {
  const says = pendingSays(storage);
  const destinations = new Map<Journal,string>();
  await controls.edit((win,state) => {
    destinations.clear();
    if (!active()) return;
    const all = state.windows.flatMap(w => [...w.tabs,...w.recent]);
    for (const entry of entries) {
      const {key,session,draft,observed,pending,anchor} = entry;
      const source = win.tabs.find(t => t.id === entry.tab) ?? win.recent.find(t => t.id === entry.tab);
      // A transfer can win the revision race. Only the current window of
      // the original tab can import its journals, including closed copies.
      if (!source || (!storage.getItem(key) && !storage.getItem(key+".anchor"))) continue;
      const matches = (tab: Tab) => tab.panes.filter(p => durableSession(p.target) === session);
      // A prior commit may already have placed the conflict copy, even
      // in a different window. Verify it below without editing its snapshot.
      const previous = storage.getItem(key+".copy");
      const existing = all.find(t => t.id === previous);
      if (existing) {
        const destination = matches(existing)[0];
        if (destination) destinations.set(entry,destination.id);
        continue;
      }
      const panes = matches(source);
      let pane = panes.find(p => p.id === source.selectedPane) ?? panes[0];
      if (!pane || !fits(pane,entry)) {
        const copy = newTab({kind:"session",session},all);
        storage.setItem(key+".copy",copy.id);
        (win.tabs.includes(source) ? win.tabs : win.recent).push(copy);
        all.push(copy);
        pane = copy.panes[0];
      }
      if (draft) {
        setPaneDraft(pane,draft,observed);
        if (pending) pane.draftPendingId = pending;
      }
      if (anchor) pane.anchor = anchor;
      destinations.set(entry,pane.id);
    }
  });
  // connectTabs reports refusals without rejecting edit(). Confirm against
  // the actual snapshot before changing the outbox or dropping any source.
  await controls.edit((_,state) => {
    if (!active() || !destinations.size) return;
    const panes = state.windows.flatMap(w => [...w.tabs,...w.recent].flatMap(t => t.panes));
    for (const [entry,destination] of destinations) {
      const pane = panes.find(p => p.id === destination);
      if (!pane || durableSession(pane.target) !== entry.session || !fits(pane,entry) ||
          (entry.draft && !pane.draft) || (entry.anchor && !pane.anchor)) continue;
      const {key,pending} = entry;
      const say = pending && says.read(pending);
      if (say && say.session === entry.session && say.pane === key) {
        says.save({...say,pane:destination});
        if (says.read(say.id)?.pane !== destination) continue;
      }
      storage.removeItem(key);
      storage.removeItem(key+".anchor");
      storage.removeItem(key+".copy");
    }
  });
}

// Dock initializes its draft and retry watcher on mount. Hold readers until
// the initial snapshot for this owner has passed through recovery.
export function useRecovery(scope: string, workspace: Workspace | undefined, controls: Controls) {
  const [ready,setReady] = useState("");
  const enabled = !!workspace && !!scope;
  useLayoutEffect(() => {
    setReady("");
    if (!enabled) return;
    let active = true;
    const run = async () => {
      try {
        const storage = window.localStorage;
        const entries = journals(storage,scope);
        if (entries.length) await recover(storage,entries,controls,() => active);
      } catch { /* Storage can be disabled. Leave the native workspace usable. */ }
      if (active) setReady(scope);
    };
    void run();
    return () => { active = false; };
  },[scope,enabled,controls]);
  return enabled && ready === scope;
}
