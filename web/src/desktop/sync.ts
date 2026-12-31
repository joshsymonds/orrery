import { create, fromJson, toJson } from "@bufbuild/protobuf";
import type { Client } from "@connectrpc/connect";
import {
  SharedTabSchema, TabsSyncResponseSchema, type SharedTab, type Tabs, type TabTarget,
} from "../gen/vada/v1/tabs_pb";
import type { Target, WindowState, Workspace } from "./contracts";
import { closeTab, newTab, type Controls } from "./tabs";

// Only the shared projection goes over Connect. The host remains authoritative
// for pane identities, drafts, reading positions, focus and closed history.
export function strip(win: WindowState, published: SharedTab[] = []): SharedTab[] {
  // A landing Field starts private. Once shared, clearing its label or pin
  // edits the same tab. Only closing it should remove its ID.
  return win.tabs.filter(t => !t.copy.startsWith("home:") || !!t.label || win.pins.includes(t.id) ||
    published.some(tab => tab.id === t.id))
    .sort((a,b) => Number(win.pins.includes(b.id)) - Number(win.pins.includes(a.id)))
    .map(tab => create(SharedTabSchema, {
      id: tab.id, window: win.id, pinned: win.pins.includes(tab.id),
      accent: tab.accent ?? "", label: tab.label ?? "",
      targets: tab.panes.map(({target}) => {
        if (target.kind === "session") return {session:target.session};
        if (target.kind === "pane") return {session:target.session ?? "", pane:target.pane, host:target.host};
        return {inbox:true};
      }),
    }));
}

function destination(p: TabTarget): Target {
  if (p.inbox) return {kind:"inbox"};
  if (p.pane) return {kind:"pane", pane:p.pane, host:p.host, session:p.session || null};
  return {kind:"session", session:p.session};
}

function encode(tabs: SharedTab[]) {
  return JSON.stringify(toJson(TabsSyncResponseSchema, create(TabsSyncResponseSchema,{tabs})));
}

export function applyStrip(win: WindowState, remote: SharedTab[], sent = strip(win)) {
  const ids = new Set(remote.map(t => t.id));
  for (const tab of sent) if (!ids.has(tab.id)) closeTab(win, tab.id);
  const local = win.tabs.map((tab,index) => ({tab,index})).filter(({tab}) => !ids.has(tab.id));
  const restored = remote.map(item => {
    const existing = [...win.tabs, ...win.recent].find(t => t.id === item.id);
    if (existing) return {...existing,label:item.label || null,accent:item.accent || null};
    const tab = newTab(destination(item.targets[0]), win.tabs);
    tab.id = item.id;
    if (item.targets[1]) tab.panes.push(newTab(destination(item.targets[1]), []).panes[0]);
    tab.accent = item.accent || null;
    tab.label = item.label || null;
    return tab;
  });
  win.recent = win.recent.filter(t => !ids.has(t.id));
  win.tabs = restored;
  for (const {tab,index} of local) win.tabs.splice(index,0,tab);
  win.pins = remote.filter(t => t.pinned).map(t => t.id);
  win.selected ??= win.tabs[0]?.id ?? null;
}

// Each renderer writes its own window. A transfer is a change of window,
// never a close. Phone opens join the first window. The checkpoint survives
// a restart offline, so edits are replayed against the last applied strip.
export function syncTabs(client: Client<typeof Tabs>, id: string, controls: Controls, latest: () => Workspace | undefined) {
  const legacy = "vada.tabs." + id;
  const key = controls.owner ? legacy + "." + controls.owner : legacy;
  let running = false, again = false, stopped = false;
  const abort = new AbortController();
  let previous: SharedTab[] | undefined;
  try {
    const store = window.localStorage;
    const prior = key !== legacy && store.getItem(legacy);
    if (prior && !store.getItem(key)) {
      const checkpoint = fromJson(TabsSyncResponseSchema, JSON.parse(prior));
      if (checkpoint.tabs.every(t => controls.legacy(t.id))) {
        store.setItem(key,prior);
        store.removeItem(legacy);
      }
    }
    const saved = store.getItem(key);
    if (saved) previous = fromJson(TabsSyncResponseSchema, JSON.parse(saved)).tabs;
  } catch { /* A missing checkpoint merges the open tabs on first contact. */ }
  function checkpoint(tabs: SharedTab[]) {
    previous = tabs;
    try { window.localStorage.setItem(key, encode(tabs)); } catch { /* Use the in-memory checkpoint. */ }
  }
  async function sync() {
    if (stopped) return;
    if (running) { again = true; return; }
    const state = latest();
    const own = state?.windows.find(w => w.id === id);
    if (!state || !own) return;
    const moved = new Set(state.windows.filter(w => w.id !== id).flatMap(w => w.tabs.map(t => t.id)));
    const before = previous?.filter(t => !moved.has(t.id)) ?? [];
    const after = strip(own, before);
    const sent = encode(after);
    running = true;
    try {
      const reply = await client.sync(encode(before) === sent ? {} : {before, after, initial:!previous},
        {signal:abort.signal, timeoutMs:10000});
      if (stopped) return;
      if (!previous || encode(previous) !== sent) checkpoint(after);
      const received = reply.tabs.filter(t => !moved.has(t.id) && (t.window === id ||
        (state.windows[0].id === id && !state.windows.some(w => w.id === t.window))));
      if (encode(received) === sent) return;
      await controls.edit((win, current) => {
        // A later gesture must win over an in-flight read, including on a
        // host revision conflict. Never hold the host queue during the RPC.
        if (stopped || encode(strip(win, after)) !== sent || current.windows.length !== state.windows.length) return;
        applyStrip(win, received, after);
      });
      const applied = latest()?.windows.find(w => w.id === id);
      if (applied && encode(strip(applied, received)) === encode(received.map(t => ({...t, window:id})))) {
        if (encode(previous ?? []) !== encode(received)) checkpoint(received);
      }
    } catch { /* Keep working locally while offline. Retry on the next tick or edit. */ }
    finally {
      running = false;
      if (again) { again = false; void sync(); }
    }
  }
  const timer = setInterval(sync, 2000);
  window.addEventListener("online", sync);
  window.addEventListener("focus", sync);
  return {
    changed: sync,
    stop() {
      stopped = true;
      abort.abort();
      clearInterval(timer);
      window.removeEventListener("online", sync);
      window.removeEventListener("focus", sync);
    },
  };
}
