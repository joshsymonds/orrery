import { useLayoutEffect, useState } from "preact/hooks";
import { draftDigest, pendingSays, type PendingSay } from "../pendingsay";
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
  copyId: string;
  messages: string[];
  session: string;
  tab: string;
  draft: string;
  observed?: string;
  pending?: string;
  anchor: Pane["anchor"];
}

function journals(storage: Storage, scope: string, arriving: Set<string>) {
  // Acceptance clears the draft before a final receipt. The outbox may be
  // the only surviving reference to that journal.
  const accepted = new Map<string,PendingSay[]>();
  for (const say of pendingSays(storage).matching(s => s.accepted && s.pane.startsWith(prefix))) {
    const group = accepted.get(say.pane) ?? [];
    group.push(say);
    accepted.set(say.pane,group);
  }
  const keys = new Set<string>();
  for (let i = 0; i < storage.length; i++) {
    const key = storage.key(i);
    if (key?.startsWith(prefix)) keys.add(key.replace(/\.anchor$/, ""));
  }
  for (const key of accepted.keys()) keys.add(key);
  const entries: Promise<Journal>[] = [];
  for (const key of keys) {
    const parts = parse(key.slice(prefix.length));
    if (!Array.isArray(parts) || parts.length !== 3 || parts[0] !== scope) continue;
    const [,session,copy] = parts;
    if (!id(session) || !id(copy)) continue;
    // A Director journals each Design independently within a native tab.
    const director = parse(copy);
    const tab = Array.isArray(director) && director.length === 2 ? director[0] : copy;
    if (!id(tab) || !arriving.has(tab)) continue;
    const saved = parse(storage.getItem(key));
    const reading = parse(storage.getItem(key+".anchor"));
    const anchor = id(reading?.entry) && Number.isFinite(reading.offset)
      ? {entry:reading.entry, offset:reading.offset} : null;
    let draft = typeof saved?.draft === "string" ? saved.draft : "";
    const observed = typeof saved?.observed === "string" ? saved.observed : undefined;
    let pending = id(saved?.pending) ? saved.pending : undefined;
    const sent = accepted.get(key)?.filter(s => s.session === session) ?? [];
    const acceptedDraft = sent.find(s => s.id === pending);
    if (acceptedDraft) {
      if (acceptedDraft.text === draft) draft = "";
      pending = undefined;
    }
    const messages = sent.map(s => s.id);
    if (pending && draft) messages.push(pending);
    if (!draft && !anchor && !messages.length) continue;
    // A stable ID keeps conflict recovery idempotent even at quota, without
    // requiring a second localStorage write before committing the native tab.
    const previous = storage.getItem(key+".copy");
    entries.push(draftDigest(key).then(digest => ({
      key,tab,session,draft,observed,pending,anchor,messages,copyId:previous ?? "field-"+digest,
    })));
  }
  return Promise.all(entries);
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
      if (!source || (!storage.getItem(key) && !storage.getItem(key+".anchor") &&
          !entry.messages.some(id => says.read(id)?.pane === key))) continue;
      const matches = (tab: Tab) => tab.panes.filter(p => durableSession(p.target) === session);
      // A prior commit may already have placed the conflict copy, even
      // in a different window. Verify it below without editing its snapshot.
      const existing = all.find(t => t.id === entry.copyId);
      if (existing) {
        const destination = matches(existing)[0];
        if (destination) destinations.set(entry,destination.id);
        continue;
      }
      const panes = matches(source);
      let pane = panes.find(p => p.id === source.selectedPane) ?? panes[0];
      if (!pane || !fits(pane,entry)) {
        const copy = newTab({kind:"session",session},all);
        copy.id = entry.copyId;
        // Keep old reading positions available without starting a live
        // reader for every Design visited in a Director tab.
        const open = (draft || entry.messages.length) && win.tabs.includes(source);
        (open ? win.tabs : win.recent).push(copy);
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
      const {key,messages} = entry;
      let saved = true;
      for (const id of messages) {
        const say = says.read(id);
        if (!say || say.session !== entry.session || say.pane !== key) continue;
        says.save({...say,pane:destination});
        if (says.read(id)?.pane !== destination) saved = false;
      }
      if (!saved) continue;
      storage.removeItem(key);
      storage.removeItem(key+".anchor");
      storage.removeItem(key+".copy");
    }
  });
}

// Dock initializes its draft and retry watcher on mount. Hold readers until
// the initial snapshot for this owner has passed through recovery. On
// transfer, only the arriving tabs must wait. Existing readers stay mounted.
export function useRecovery(scope: string, workspace: Workspace | undefined, controls: Controls) {
  const [ready,setReady] = useState<{scope:string; tabs:Set<string>}>();
  const win = workspace?.windows.find(w => w.id === controls.scope.window);
  const tabs = win ? [...win.tabs,...win.recent].map(t => t.id) : [];
  const membership = JSON.stringify(tabs);
  const enabled = !!win && !!scope;
  const initial = ready?.scope !== scope;
  const arriving = new Set(tabs.filter(id => initial || !ready.tabs.has(id)));
  useLayoutEffect(() => {
    if (!enabled) { setReady(undefined); return; }
    let active = true;
    const run = async () => {
      try {
        if (arriving.size) {
          const storage = window.localStorage;
          const entries = await journals(storage,scope,arriving);
          if (active && entries.length) await recover(storage,entries,controls,() => active);
        }
      } catch { /* Storage can be disabled. Leave the native workspace usable. */ }
      if (active) setReady({scope,tabs:new Set(tabs)});
    };
    void run();
    return () => { active = false; };
  },[scope,enabled,controls,membership]);
  if (!enabled || initial) return false;
  return arriving.size ? arriving : true;
}
