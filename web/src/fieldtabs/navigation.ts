import { useLayoutEffect, useMemo, useState } from "preact/hooks";
import { appId, durableSession, rowTarget, validWorkspace, version, type WindowState } from "../desktop/contracts";
import { overlayOpen } from "../desktop/focus";
import { closeTab, describe, newTab, openConversationTab, reopen, selectedPane, tabDirection } from "../desktop/tabs";
import type { Row } from "../rows";
import { formatAddress } from "../router";
import type { FieldDesktop, FieldItem, FieldOptions, FieldTabs } from "./types";

interface Draft { id: string; project: string }
interface Confirmation { id: string; session: string }
interface OpenOptions {
  copy?: boolean;
  from?: string;
  draft?: string;
  edited?: boolean;
  recovery?: Confirmation;
}
interface LocalTabs {
  selected: string | null;
  order: string[];
  drafts: Draft[];
  closed: string[];
  confirmed: Confirmation[];
  browser?: WindowState;
}

function read(key: string, native: boolean): LocalTabs {
  const empty: LocalTabs = {selected:null, order:[], drafts:[], closed:[], confirmed:[]};
  if (!native) empty.browser = {id:"browser", tabs:[], pins:[], recent:[], selected:null};
  try {
    const raw = (native ? window.localStorage : window.sessionStorage).getItem(key);
    if (!raw) return empty;
    const saved: LocalTabs = JSON.parse(raw);
    const ids = (list: string[]) => Array.isArray(list) && list.every(id => typeof id === "string") &&
      new Set(list).size === list.length;
    if (!ids(saved.order) || !Array.isArray(saved.closed) || !saved.closed.every(id => typeof id === "string") ||
        !Array.isArray(saved.drafts) ||
        !saved.drafts.every(d => d.id && typeof d.project === "string") || !ids(saved.drafts.map(d => d.id))) return empty;
    saved.confirmed ??= [];
    if (!native || !Array.isArray(saved.confirmed) || !ids(saved.confirmed.map(c => c.id)) ||
        !saved.confirmed.every(c => c.id && saved.order.includes(c.id) && typeof c.session === "string" && c.session)) {
      saved.confirmed = [];
    }
    const profile = {profile:key, service:"browser"};
    if (!native && !validWorkspace({...profile, appId, version, revision:0, windows:[saved.browser]}, profile)) return empty;
    saved.closed = [...new Set(saved.closed)];
    return saved;
  } catch { return empty; }
}

function readers(win: WindowState) {
  // Inbox tabs remain in the legacy workspace. Neither an empty host window
  // nor a local starter is represented by a synthetic Inbox.
  return win.tabs.filter(tab => selectedPane(tab).target.kind !== "inbox");
}

// Follow host ordering (including remote opens and transfers) while retaining
// local starter slots between the same conversations.
function order(local: LocalTabs, win: WindowState) {
  const ids = readers(win).map(tab => tab.id);
  const slots = new Set([...local.drafts,...local.confirmed].map(d => d.id));
  const open = new Set(ids);
  const merged: string[] = [];
  let index = 0;
  for (const id of local.order) {
    if (open.has(id)) merged.push(ids[index++]);
    else if (slots.has(id)) merged.push(id);
  }
  return merged.concat(ids.slice(index));
}

function indexRows(rows: Row[]) {
  const sessions = new Map<string,Row | undefined>();
  for (const row of rows) {
    const id = durableSession(rowTarget(row));
    if (id) sessions.set(id, sessions.has(id) ? undefined : row);
  }
  return sessions;
}

function items(local: LocalTabs, win: WindowState, sessions: ReturnType<typeof indexRows>): FieldItem[] {
  const tabs = new Map(win.tabs.map(tab => [tab.id, tab]));
  const result: FieldItem[] = [];
  for (const id of local.order) {
    const tab = tabs.get(id);
    if (!tab) {
      const draft = local.drafts.find(d => d.id === id);
      const session = local.confirmed.find(c => c.id === id)?.session;
      result.push({id, project:draft?.project ?? "", kind:draft ? "draft" : "reader", session, label:"New conversation",
        pinned:false, waiting:false, completed:false, unread:false});
      continue;
    }
    const pane = selectedPane(tab);
    const session = durableSession(pane.target) ?? undefined;
    const row = session ? sessions.get(session) : undefined;
    // Field shows just one reader, even when Inbox displays a split.
    const info = describe({...tab,panes:[pane]},row ? [row] : []);
    result.push({id, kind:"reader", session, row, pinned:win.pins.includes(id),
      label:info.label, project:info.folder || info.directory,
      waiting:info.waiting, completed:info.stopped, unread:info.unread});
  }
  return result.sort((a,b) => Number(b.pinned) - Number(a.pinned));
}

export function useFieldTabs(scope: string, rows: Row[], desktop?: FieldDesktop, options: FieldOptions = {}): FieldTabs {
  const key = "vada.field.tabs." + JSON.stringify([scope, desktop?.window.id]);
  const sessions = useMemo(() => indexRows(rows),[rows]);
  const [, setVersion] = useState(0);
  const draw = () => setVersion(n => n+1);
  const state = useMemo(() => {
    const local = read(key,!!desktop);
    return {local, win:desktop?.window ?? local.browser!, pending:0, recover:new Set(local.confirmed)};
  }, [key]);
  const {local} = state;
  if (desktop && !state.pending) state.win = desktop.window;
  local.order = order(local,state.win);
  const openIds = new Set(local.order);
  local.closed = local.closed.filter(id => !openIds.has(id));
  if (local.selected && !local.order.includes(local.selected)) local.selected = null;

  function save() {
    try {
      (desktop ? window.localStorage : window.sessionStorage).setItem(key, JSON.stringify(local));
    } catch { /* Retain this window's working copy if storage is disabled. */ }
    draw();
  }
  // Resolve gestures immediately, even within one key repeat burst. Replay
  // only the structural operation on the host's latest window. Never write
  // the preview over a concurrent pane draft, reading update or transfer.
  function track(done: Promise<void>) {
    state.pending++;
    void done.then(() => { if (!--state.pending) draw(); });
  }
  function edit(change: (win: WindowState) => void) {
    const next = structuredClone(state.win);
    change(next);
    state.win = next;
    if (!desktop) local.browser = next;
    else track(desktop.controls.edit(change));
  }
  function select(id: string | null) {
    if (id !== null && !local.order.includes(id)) return;
    local.selected = id;
    if (id && state.win.selected !== id && state.win.tabs.some(t => t.id === id)) {
      state.win = {...state.win,selected:id};
      if (desktop) track(desktop.controls.select(id));
      else local.browser = state.win;
    }
    save();
  }
  function cycle(step: -1 | 1) {
    const pins = new Set(state.win.pins);
    const list = [null,...[...local.order].sort((a,b) => Number(pins.has(b)) - Number(pins.has(a)))];
    select(list[(list.indexOf(local.selected) + step + list.length) % list.length]);
  }
  function close(id: string) {
    const list = items(local,state.win,sessions);
    const index = list.findIndex(item => item.id === id);
    if (index < 0 || list[index].pinned) return;
    if (list[index].kind === "reader") edit(win => closeTab(win,id));
    local.confirmed = local.confirmed.filter(c => c.id !== id);
    local.closed.unshift(id);
    local.order = local.order.filter(item => item !== id);
    if (local.selected === id) select(list[index+1]?.id ?? list[index-1]?.id ?? null);
    else save();
  }
  function restore(id: string) {
    if (!local.drafts.some(d => d.id === id)) edit(win => reopen(win,id));
    local.closed = local.closed.filter(item => item !== id);
    local.order.push(id);
    select(id);
  }
  function lastClosed() {
    const recent = state.win.recent.filter(t => selectedPane(t).target.kind !== "inbox");
    return local.closed.find(id => local.drafts.some(d => d.id === id) || recent.some(t => t.id === id)) ?? recent[0]?.id;
  }
  function undo() {
    const id = lastClosed();
    if (id) restore(id);
  }
  function open(row: Row, {copy, from, draft, edited, recovery}: OpenOptions = {}) {
    const target = rowTarget(row);
    const session = durableSession(target);
    if (!session) return;
    const win = state.win;
    const match = openConversationTab(win,target);
    const existing = copy ? undefined : match;
    // Ordinary opens prefer an original to a closed copy. Undo, in contrast,
    // restores exactly the tab that closed, including its independent state.
    const recent = copy || existing ? undefined : openConversationTab({...win, selected:null,
      tabs:[...win.recent].sort((a,b) => Number(b.copy.startsWith("1:")) - Number(a.copy.startsWith("1:")))},target);
    const slotId = draft ?? recovery?.id;
    const index = slotId ? local.order.indexOf(slotId) : -1;
    const activate = !edited && (!slotId || local.selected === slotId);
    if (recovery) {
      local.order = local.order.filter(id => id !== recovery.id);
      local.confirmed = local.confirmed.filter(c => c !== recovery);
    }
    if (draft && !edited) {
      if (!local.drafts.some(d => d.id === draft)) return;
      local.drafts = local.drafts.filter(d => d.id !== draft);
      local.closed = local.closed.filter(id => id !== draft);
      local.order = local.order.filter(id => id !== draft);
      if (index < 0) { save(); return; }
    }
    if (existing || recent) {
      const {tab,pane} = (existing || recent)!;
      if (recent) {
        edit(win => {
          const previous = win.selected;
          reopen(win,tab.id);
          if (!activate && previous) win.selected = previous;
        });
        local.order.push(tab.id);
        local.closed = local.closed.filter(id => id !== tab.id);
      }
      if (tab.selectedPane !== pane.id) edit(win => {
        const current = win.tabs.find(t => t.id === tab.id);
        if (current?.panes.some(p => p.id === pane.id)) current.selectedPane = pane.id;
      });
      if (activate) select(tab.id);
      else save();
      return tab.id;
    }
    const other = desktop?.windows.filter(w => w.id !== win.id).flatMap(w => [...w.tabs,...w.recent]) ?? [];
    const tab = newTab(target, [...win.tabs,...win.recent,...other], undefined,win.tabs);
    if (recovery) tab.id = recovery.id;
    if (desktop && slotId) local.confirmed.push({id:tab.id,session});
    const slot = index < 0 ? local.order.length : edited ? index+1 : index;
    const before = local.order.slice(slot).find(id => win.tabs.some(t => t.id === id));
    local.order.splice(slot,0,tab.id);
    edit(win => {
      if (win.tabs.some(t => t.id === tab.id) || win.recent.some(t => t.id === tab.id)) return;
      const position = win.tabs.findIndex(t => t.id === before);
      win.tabs.splice(position < 0 ? win.tabs.length : position,0,tab);
      if (activate || !win.selected) win.selected = tab.id;
    });
    if (activate) local.selected = tab.id;
    const source = from ?? match?.tab.id;
    if (copy && source) options.onCopy?.(source,tab.id);
    save();
    return tab.id;
  }
  // A renderer can reload after Start committed but before the queued tab
  // update reached the host. Keep just the slot and session until observed.
  // Never replay Start, revive a closed tab or reclaim one moved elsewhere.
  useLayoutEffect(() => {
    if (!desktop || !local.confirmed.length) return;
    const known = new Set(desktop.windows.flatMap(w => [...w.tabs,...w.recent].map(t => t.id)));
    const remaining = local.confirmed.filter(c => !known.has(c.id));
    if (remaining.length !== local.confirmed.length) {
      local.confirmed = remaining;
      save();
    }
    for (const confirmation of remaining) {
      const row = sessions.get(confirmation.session);
      if (row && state.recover.delete(confirmation)) open(row,{recovery:confirmation});
    }
  }, [state,desktop?.windows,sessions]);
  function draft(id: string, project: string) {
    if (!id || state.win.recent.some(t => t.id === id) || state.win.tabs.some(t => t.id === id)) return;
    if (local.order.includes(id)) return select(id);
    if (!local.drafts.some(d => d.id === id)) local.drafts.push({id,project});
    restore(id);
  }
  function pin(id: string) {
    const pin = !state.win.pins.includes(id);
    edit(win => {
      if (!win.tabs.some(tab => tab.id === id)) return;
      win.pins = win.pins.filter(item => item !== id);
      if (pin) win.pins.push(id);
    });
    save();
  }
  function newInbox() {
    if (desktop) void desktop.controls.open({kind:"inbox"},"here").then(() => options.onInbox?.());
    else {
      const inbox = new URL(window.location.href);
      inbox.hash = formatAddress({view:"inbox",entry:null});
      window.open(inbox.href,"_blank","noopener");
    }
  }
  useLayoutEffect(() => {
    if (options.active === false || desktop?.active === false) return;
    const key = (event: KeyboardEvent) => {
      if (event.defaultPrevented || event.isComposing || event.keyCode === 229 || event.altKey ||
          event.ctrlKey === event.metaKey) return;
      const step = tabDirection(event);
      const key = event.key.toLowerCase();
      if (!step && key !== "t" && (key !== "w" || event.shiftKey)) return;
      const starter = local.drafts.some(d => d.id === local.selected);
      if (options.blocked?.() ?? overlayOpen(starter ? '[role="dialog"][aria-label="Start a session"]' : undefined)) return;
      event.preventDefault();
      if (step) cycle(step);
      else if (!event.repeat) {
        if (key === "w") { if (local.selected) close(local.selected); }
        else if (event.shiftKey) undo();
        else newInbox();
      }
    };
    window.addEventListener("keydown",key);
    return () => window.removeEventListener("keydown",key);
  });
  return {items:items(local,state.win,sessions), selected:local.selected, cycle, select, close, canReopen:!!lastClosed(), reopen:undo,
    open:(row,copy,from) => open(row,{copy,from}), draft, started:(id,row,edited) => open(row,{draft:id,edited}), pin, newInbox,
    move:desktop?.controls.move, destinations:desktop?.windows.filter(win => win.id !== state.win.id).map(win => win.id) ?? []};
}
