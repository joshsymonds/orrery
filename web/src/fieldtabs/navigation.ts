import { useLayoutEffect, useMemo, useState } from "preact/hooks";
import { appId, durableSession, rowTarget, validWorkspace, version, type WindowState } from "../desktop/contracts";
import { overlayOpen } from "../desktop/focus";
import { closeTab, describe, newTab, openConversationTab, reopen, selectedPane, tabDirection } from "../desktop/tabs";
import type { Row } from "../rows";
import { formatAddress } from "../router";
import type { FieldItem, FieldOptions, FieldTabs } from "./types";

interface Draft { id: string; project: string }
interface OpenOptions {
  copy?: boolean;
  from?: string;
  draft?: string;
  edited?: boolean;
}
interface LocalTabs {
  selected: string | null;
  order: string[];
  drafts: Draft[];
  closed: string[];
  browser: WindowState;
}

function read(key: string): LocalTabs {
  const empty: LocalTabs = {selected:null, order:[], drafts:[], closed:[],
    browser:{id:"browser", tabs:[], pins:[], recent:[], selected:null}};
  try {
    const raw = window.sessionStorage.getItem(key);
    if (!raw) return empty;
    const saved: LocalTabs = JSON.parse(raw);
    const ids = (list: string[]) => Array.isArray(list) && list.every(id => typeof id === "string") &&
      new Set(list).size === list.length;
    if (!ids(saved.order) || !Array.isArray(saved.closed) || !saved.closed.every(id => typeof id === "string") ||
        !Array.isArray(saved.drafts) ||
        !saved.drafts.every(d => d.id && typeof d.project === "string") || !ids(saved.drafts.map(d => d.id))) return empty;
    const profile = {profile:key, service:"browser"};
    if (!validWorkspace({...profile, appId, version, revision:0, windows:[saved.browser]}, profile)) return empty;
    saved.closed = [...new Set(saved.closed)];
    return saved;
  } catch { return empty; }
}

// Keep starter slots between readers when restoring a browser session.
function order(local: LocalTabs) {
  const ids = local.browser.tabs.map(tab => tab.id);
  const slots = new Set(local.drafts.map(d => d.id));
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

function items(local: LocalTabs, sessions: ReturnType<typeof indexRows>): FieldItem[] {
  const tabs = new Map(local.browser.tabs.map(tab => [tab.id, tab]));
  const result: FieldItem[] = [];
  for (const id of local.order) {
    const tab = tabs.get(id);
    if (!tab) {
      const draft = local.drafts.find(d => d.id === id);
      if (!draft) continue;
      result.push({id, project:draft.project, kind:"draft", label:"New conversation",
        pinned:false, waiting:false, completed:false, unread:false});
      continue;
    }
    const pane = selectedPane(tab);
    const session = durableSession(pane.target) ?? undefined;
    const row = session ? sessions.get(session) : undefined;
    const info = describe(tab,row ? [row] : []);
    result.push({id, kind:"reader", session, row, pinned:local.browser.pins.includes(id),
      label:info.label, project:info.folder || info.directory,
      waiting:info.waiting, completed:info.stopped, unread:info.unread});
  }
  return result.sort((a,b) => Number(b.pinned) - Number(a.pinned));
}

export function useFieldTabs(scope: string, rows: Row[], options: FieldOptions = {}): FieldTabs {
  // Preserve the browser storage key used before native Fields moved out.
  const key = "vada.field.tabs." + JSON.stringify([scope,null]);
  const sessions = useMemo(() => indexRows(rows),[rows]);
  const [, setVersion] = useState(0);
  const draw = () => setVersion(n => n+1);
  const local = useMemo(() => read(key), [key]);
  const win = local.browser;
  local.order = order(local);
  const openIds = new Set(local.order);
  local.closed = local.closed.filter(id => !openIds.has(id));
  if (local.selected && !local.order.includes(local.selected)) local.selected = null;

  function save() {
    try {
      window.sessionStorage.setItem(key, JSON.stringify(local));
    } catch { /* Retain this window's working copy if storage is disabled. */ }
    draw();
  }
  function select(id: string | null) {
    if (id !== null && !local.order.includes(id)) return;
    local.selected = id;
    if (id && win.selected !== id && win.tabs.some(t => t.id === id)) {
      win.selected = id;
    }
    save();
  }
  function cycle(step: -1 | 1) {
    const pins = new Set(win.pins);
    const list = [null,...[...local.order].sort((a,b) => Number(pins.has(b)) - Number(pins.has(a)))];
    select(list[(list.indexOf(local.selected) + step + list.length) % list.length]);
  }
  function close(id: string) {
    const list = items(local,sessions);
    const index = list.findIndex(item => item.id === id);
    if (index < 0 || list[index].pinned) return;
    if (list[index].kind === "reader") closeTab(win,id);
    local.closed.unshift(id);
    local.order = local.order.filter(item => item !== id);
    if (local.selected === id) select(list[index+1]?.id ?? list[index-1]?.id ?? null);
    else save();
  }
  function restore(id: string) {
    if (!local.drafts.some(d => d.id === id)) reopen(win,id);
    local.closed = local.closed.filter(item => item !== id);
    local.order.push(id);
    select(id);
  }
  function lastClosed() {
    const recent = win.recent;
    return local.closed.find(id => local.drafts.some(d => d.id === id) || recent.some(t => t.id === id)) ?? recent[0]?.id;
  }
  function undo() {
    const id = lastClosed();
    if (id) restore(id);
  }
  function open(row: Row, {copy, from, draft, edited}: OpenOptions = {}) {
    const target = rowTarget(row);
    const session = durableSession(target);
    if (!session) return;
    const match = openConversationTab(win,target);
    const existing = copy ? undefined : match;
    // Ordinary opens prefer an original to a closed copy. Undo, in contrast,
    // restores exactly the tab that closed, including its independent state.
    const recent = copy || existing ? undefined : openConversationTab({...win, selected:null,
      tabs:[...win.recent].sort((a,b) => Number(b.copy.startsWith("1:")) - Number(a.copy.startsWith("1:")))},target);
    const index = draft ? local.order.indexOf(draft) : -1;
    const activate = !edited && (!draft || local.selected === draft);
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
        const previous = win.selected;
        reopen(win,tab.id);
        if (!activate && previous) win.selected = previous;
        local.order.push(tab.id);
        local.closed = local.closed.filter(id => id !== tab.id);
      }
      tab.selectedPane = pane.id;
      if (activate) select(tab.id);
      else save();
      return tab.id;
    }
    const tab = newTab(target, [...win.tabs,...win.recent], undefined,win.tabs);
    const slot = index < 0 ? local.order.length : edited ? index+1 : index;
    const before = local.order.slice(slot).find(id => win.tabs.some(t => t.id === id));
    local.order.splice(slot,0,tab.id);
    const position = win.tabs.findIndex(t => t.id === before);
    win.tabs.splice(position < 0 ? win.tabs.length : position,0,tab);
    if (activate || !win.selected) win.selected = tab.id;
    if (activate) local.selected = tab.id;
    const source = from ?? match?.tab.id;
    if (copy && source) options.onCopy?.(source,tab.id);
    save();
    return tab.id;
  }
  function draft(id: string, project: string) {
    if (!id || win.recent.some(t => t.id === id) || win.tabs.some(t => t.id === id)) return;
    if (local.order.includes(id)) return select(id);
    if (!local.drafts.some(d => d.id === id)) local.drafts.push({id,project});
    restore(id);
  }
  function pin(id: string) {
    if (!win.tabs.some(tab => tab.id === id)) return;
    if (win.pins.includes(id)) win.pins = win.pins.filter(item => item !== id);
    else win.pins.push(id);
    save();
  }
  function newInbox() {
    const inbox = new URL(window.location.href);
    inbox.hash = formatAddress({view:"inbox",entry:null});
    window.open(inbox.href,"_blank","noopener");
  }
  useLayoutEffect(() => {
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
  return {items:items(local,sessions), selected:local.selected, cycle, select, close, canReopen:!!lastClosed(), reopen:undo,
    open:(row,copy,from) => open(row,{copy,from}), draft, started:(id,row,edited) => open(row,{draft:id,edited}), pin, newInbox};
}
