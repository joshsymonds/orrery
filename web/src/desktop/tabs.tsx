import { createContext, type ComponentChildren } from "preact";
import { useLayoutEffect, useRef, useState } from "preact/hooks";
import { Icon, serviceIcon } from "../glyphs";
import { lastPathElement } from "../titleparts";
import { parseQuestion } from "../question";
import { waitsOnYou, type Row } from "../rows";
import type { DesktopSession, AppInputs, ViewContext } from "./context";
import { appId, durableSession, rowTarget, setPaneDraft, validEvent, version, type Command, type DesktopBridge,
  type HostEvent, type Pane, type Tab, type Target, type WindowState, type Workspace } from "./contracts";
import { assignmentOrder, drawing, Ribbon } from "./ribbons";
import { defaultBackground, paneTint, saveTint, showBackground } from "./appearance";
import { overlayOpen } from "./focus";
import { legacyOwners } from "./adoption";
import { bindLiveCopy, bindLiveTransfer, liveBindings, stageLivePane, restoreConversation } from "./restore";
import { copySuffix, renderLabelControls, sourceTitle } from "./labels";

export const tabActions = createContext<((row: Row, where: "background" | "window") => void) | null>(null);
const uid = () => crypto.randomUUID();
export function selectedPane(tab: Tab) {
  return tab.panes.find(p => p.id === tab.selectedPane)!;
}

export function resolveRow(target: Target, rows: Row[]) {
  const session = durableSession(target);
  if (session) return rows.find(row => durableSession(rowTarget(row)) === session);
  if (target.kind === "pane") return rows.find(row => row.kind === "pane" &&
    row.host === target.host && row.id === target.pane && !row.archiveId);
}

function keyOf(target: Target) {
  return durableSession(target) ?? JSON.stringify(target);
}

// The row color and the click destination must agree, including when a
// conversation has several copies or occupies the other side of a split.
export function openConversationTab(w: WindowState, target: Target, app?:AppInputs) {
  if (target.kind !== "session" && target.kind !== "pane") return;
  const key = keyOf(target);
  const match = (pane: Pane) => keyOf(pane.target) === key && (durableSession(target) ||
    (app && restoreConversation(pane,app).availability === "ready"));
  const tab = w.tabs.find(t => t.id === w.selected && t.panes.some(match)) ??
    w.tabs.find(t => t.panes.some(match));
  if (!tab) return;
  const active = selectedPane(tab);
  return {tab, pane: match(active) ? active : tab.panes.find(match)!};
}

export function describe(tab: Tab, rows: Row[], field?: string, app?: AppInputs) {
  const resolve = (pane:Pane) => {
    if (!app || pane.target.kind !== "pane" || pane.target.session) return resolveRow(pane.target,rows);
    const result = restoreConversation(pane,app);
    if (result.availability === "ready") return result.row;
  };
  const selected = selectedPane(tab);
  const target = selected.target;
  const row = resolve(selected);
  // The selected pane names a split, but either side can need a reply.
  const panes = tab.panes.map(p => p === selected ? row : resolve(p));
  const waiting = panes.some(r => r && waitsOnYou(r));
  const fallback = row?.label || (target.kind === "inbox" ? field || "Field" : "Conversation");
  const title = sourceTitle(tab, { rows }, fallback);
  const label = (tab.label || title) + copySuffix(tab);
  const fleet = row?.serviceRole === "scheduler";
  return { title, label, serviceRole: row?.serviceRole,
    directory: fleet ? "Fleet" : row?.serviceRole === "shipper" && row.project && row.host
      ? row.project + " · " + row.host : row?.project || row?.host || "Vada",
    folder: fleet ? "Fleet" : row?.project && (lastPathElement(row.project) || row.project),
    waiting, unread: panes.some(r => r?.unseen),
    stopped: panes.some(r => r && !r.serviceRole && (r.ended || ["stopped", "failed", "interrupted", "idle", "done"].includes(r.state))) };
}

// Pick from the visible workspace, excluding closed tabs. Once every color
// is in use, reuse the least common one and keep a duplicate distinct.
function nextAccent(open: Tab[], avoid?: string | null) {
  const counts = new Map<string,number>();
  for (const {accent} of open) {
    if (accent) {
      const color = accent.toLowerCase();
      counts.set(color, (counts.get(color) ?? 0) + 1);
    }
  }
  const count = (color: string) => counts.get(color) ?? 0;
  return assignmentOrder.filter(color => color !== avoid?.toLowerCase())
    .reduce((best,color) => count(color) < count(best) ? color : best);
}

function copyKey(target: Target, all: Tab[], id: string) {
  const copies = all.filter(t => keyOf(selectedPane(t).target) === keyOf(target));
  const number = copies.reduce((max, t) => Math.max(max, Number(t.copy.split(":")[0]) || 1), 0) + 1;
  return number + ":" + id;
}

function newPane(target: Target, original?: Pane): Pane {
  const id = uid();
  if (original) {
    saveTint(id, paneTint(original.id));
    const copy = {...original, id};
    setPaneDraft(copy, "");
    return copy;
  }
  const {tint, ...background} = defaultBackground();
  saveTint(id, tint);
  return {id, target, availability:"pending", ...background, draft:"", anchor:null};
}

export function newTab(target: Target, all: Tab[], original?: Tab, open = all): Tab {
  const id = uid();
  const panes: Pane[] = original ? original.panes.map(p => newPane(p.target, p)) : [newPane(target)];
  return { id, copy: copyKey(target, all, id), panes, label: original?.label ?? null, accent: nextAccent(open, original?.accent),
    selectedPane: panes[original ? original.panes.indexOf(selectedPane(original)) : 0].id, divider: original?.divider ?? .5 };
}

type Edit = (w: WindowState, state: Workspace) => void;
type Payload<C = Command> = C extends Command ? Omit<C, "appId" | "version" | "request" | keyof DesktopBridge["scope"]> : never;

// Serialize gestures with draft/anchor updates. A transfer never splices the
// source here. Only the host's atomic snapshot can move ownership.
export function connectTabs(bridge: DesktopBridge, draw: (state: Workspace) => void,
  report: (message: string) => void, focus: (active: boolean) => void, owner = "", currentApp?: () => AppInputs) {
  let state: Workspace;
  let full: Workspace;
  let welcomed = false;
  let alpha = false;
  // A profile can reconnect to the same service as another owner. Keep
  // parked tabs in the host file, outside the renderer and phone projection.
  let adopt: ReturnType<typeof legacyOwners> | undefined;
  const legacy = (id:string) => !owner || (adopt ??= legacyOwners(bridge.scope.profile))(id,owner);
  const mine = (tab:Tab) => tab.owner ? tab.owner === owner : legacy(tab.id);
  const selectionKey = JSON.stringify(["vada.desktop.selected",owner,bridge.scope.window]);
  let selected: string | null = null;
  try { if (owner) selected = window.localStorage.getItem(selectionKey); } catch { /* Use host selection. */ }
  function project(win: WindowState): WindowState {
    const tabs = win.tabs.filter(mine);
    const has = (id:string | null) => tabs.some(t => t.id === id);
    const active = has(win.selected) ? win.selected : has(selected) ? selected : tabs[0]?.id ?? null;
    if (owner && win.id === bridge.scope.window && active && selected !== active) {
      selected = active;
      try { window.localStorage.setItem(selectionKey,active); } catch { /* Keep in memory. */ }
    }
    return {...win,tabs,recent:win.recent.filter(mine),pins:win.pins.filter(has),selected:active};
  }
  function receiveState(next: Workspace) {
    full = next;
    state = {...next,windows:next.windows.map(project)};
    if (welcomed && own()) draw(state);
  }
  function combine(next: WindowState, original: WindowState): WindowState {
    const parked = original.tabs.filter(t => !mine(t));
    const tabs = [...next.tabs,...parked];
    return {...next,tabs,selected:next.selected ?? parked[0]?.id ?? null,
      pins:[...next.pins,...original.pins.filter(id => parked.some(t => t.id === id))],
      recent:[...next.recent,...original.recent.filter(t => !mine(t))]};
  }
  let pending = Promise.resolve();
  const own = () => state.windows.find(w => w.id === bridge.scope.window)!;
  // Persist the first edit immediately. During a burst only the newest draft and
  // reading position per pane matter. Never put a backlog of obsolete disk writes
  // ahead of a gesture, and drain pending edits before a move or window close.
  const saves = new Map<string, Edit>();
  let timer: ReturnType<typeof setTimeout> | undefined;
  function queue(action: () => Promise<void>) {
    pending = pending.then(action).catch(() => report("Window update failed. Check the connection and try again."));
    return pending;
  }
  function flush() {
    if (!saves.size) return pending;
    const edits = Array.from(saves.values());
    saves.clear();
    return queue(() => update((win, current) => {
      for (const edit of edits) edit(win, current);
    }));
  }
  function save(key: string, edit: Edit) {
    saves.set(key, edit);
    if (timer !== undefined) return;
    queueMicrotask(flush);
    const checkpoint = () => {
      if (!saves.size) {
        timer = undefined;
        return;
      }
      flush();
      timer = setTimeout(checkpoint, 150);
    };
    timer = setTimeout(checkpoint, 150);
  }
  function enqueue(action: () => Promise<void>) {
    flush();
    return queue(action);
  }
  let greeting: {request:string; finish:()=>void} | undefined;
  async function send(command: Payload) {
    const request = uid();
    const ordered = command.kind === "hello" && new Promise<void>(finish => {
      greeting = {request,finish};
    });
    const reply = await bridge.invoke({ ...bridge.scope, appId, version, request, ...command });
    if (!validEvent(reply, bridge.scope) || reply.request !== request || reply.kind === "refused" ||
        reply.kind === "cancelled") throw new Error("Host refused request");
    if (ordered && reply.kind === "welcome") {
      alpha = reply.capabilities.includes("alpha");
      await ordered;
    }
    else receive(reply);
    return reply;
  }
  function receive(event: HostEvent) {
    if (!validEvent(event, bridge.scope)) return;
    switch (event.kind) {
      case "welcome":
        if (event.request === greeting?.request) greeting.finish();
        break;
      case "snapshot":
        if (state && state.revision > event.state.revision) return;
        receiveState(event.state);
        break;
      case "offer":
        void enqueue(async () => {
          const source = state?.windows.find(w => w.id === event.source);
          const tab = source?.tabs.find(t => t.id === event.tab);
          const accept = tab && source?.id !== bridge.scope.window;
          // The committed snapshot can arrive before the invoke reply.
          const undo = accept && currentApp && "live" in event
            ? bindLiveTransfer(tab,event.live,currentApp()) : undefined;
          const result = await send({ kind: "ack", transfer: event.transfer, decision: accept ? "accept" : "reject" })
            .catch(error => { undo?.(); throw error; });
          if (result.kind !== "committed") undo?.();
          else if (state.revision < result.revision) await hello();
        });
        break;
      case "activated": case "deactivated": focus(event.kind === "activated"); break;
      case "cancelled": report("Move cancelled. The tab stays in its original window."); break;
      case "closing":
        void enqueue(async () => {
          if (own().pins.length) report("Unpin tabs before closing this window.");
          else await send(owner ? { kind: "close", owner } : { kind: "close" });
        });
    }
  }
  const hello = () => send({ kind: "hello", requested: ["windows", "title", "transfer", "state", "alpha"] });
  async function update(edit: Edit) {
    for (;;) {
      const revision = state.revision;
      const next = structuredClone(own());
      edit(next, state);
      if (owner) for (const tab of [...next.tabs,...next.recent]) tab.owner = owner;
      if (JSON.stringify(next) === JSON.stringify(own())) return;
      const complete = combine(next,full.windows.find(w => w.id === next.id)!);
      const reply = await send({ kind: "update", revision, next:complete });
      if (reply.kind !== "conflict") {
        if (state.revision === revision) {
          receiveState({ ...full, revision: revision + 1, windows: full.windows.map(w => w.id === next.id ? complete : w) });
        }
        return;
      }
      if (state.revision === revision) await hello();
      if (state.revision === revision) throw new Error("Missing fresh snapshot");
    }
  }
  async function createWindow() {
    const destination = uid();
    const created = await send({ kind: "create", newWindow: destination });
    if (created.kind === "conflict") throw new Error("Window creation conflicted");
    if (!state.windows.some(w => w.id === destination)) await hello();
    return destination;
  }
  async function transfer(tab: string, destination?: string) {
    const current = own().tabs.find(t => t.id === tab);
    if (!current) return;
    const live = currentApp && liveBindings(current,currentApp());
    const result = await send({ kind: "transfer", tab, destination:destination ?? uid(), transfer: uid(),
      ...(live?.length ? {live} : {}),
      revision:state.revision, ...(!destination ? {create:true as const} : {}) });
    if (result.kind === "conflict") report("Window changed. Try moving the tab again.");
  }
  return {
    start() {
      const unsubscribe = bridge.subscribe(receive);
      void enqueue(async () => {
        await hello();
        // The host delivers the snapshot before any initial transfer offers.
        // Queue those acknowledgements before rendering can enqueue a home.
        // Commit one-time adoption before readers, recovery and strip sync.
        if (owner && own()) await update(() => {});
        welcomed = true;
        if (own()) draw(state);
      });
      return () => {
        greeting?.finish();
        clearTimeout(timer);
        timer = undefined;
        flush();
        unsubscribe();
      };
    },
    scope: bridge.scope, owner, legacy, save, flush, get alpha() { return alpha; },
    edit: (edit: Edit) => enqueue(() => update(edit)),
    title: (title: string) => enqueue(async () => { await send({ kind: "title", title }); }),
    newWindow: () => enqueue(async () => { await createWindow(); }),
    move: (tab: string, destination?: string) => enqueue(() => transfer(tab, destination)),
    open: (target: Target, where: "background" | "window" | "here" | "select",
      options: {original?: Tab; app?: AppInputs} = {}) => enqueue(async () => {
      let id = "";
      let rollback: (() => void) | undefined;
      await update((w, snapshot) => {
        // A conflict discards the proposed pane IDs. Never let a losing
        // opening become authority for another pane or a future attempt.
        rollback?.();
        rollback = undefined;
        id = "";
        const app = currentApp?.() ?? options.app;
        const all = snapshot.windows.flatMap(win => [...win.tabs, ...win.recent]);
        if (where === "select") {
          const existing = openConversationTab(w, target, app);
          if (existing) {
            w.selected = existing.tab.id;
            existing.tab.selectedPane = existing.pane.id;
            return;
          }
        }
        const tab = newTab(target, all, options.original, w.tabs);
        if (options.original && app) {
          rollback = bindLiveCopy(options.original,tab,app);
        } else if (target.kind === "pane" && !target.session && app) {
          const row = resolveRow(target,(options.app ?? app).rows);
          rollback = row && stageLivePane(selectedPane(tab),row,app);
          if (!rollback) {
            report("Live pane unavailable. Refresh the conversation list.");
            return;
          }
        }
        w.tabs.push(tab);
        id = tab.id;
        if (where === "here" || where === "select" || !w.selected) w.selected = id;
      }).catch(error => { rollback?.(); throw error; });
      if (where === "window" && id) await transfer(id);
    }),
  };
}
export type Controls = ReturnType<typeof connectTabs>;

export function closeTab(w: WindowState, id: string) {
  const index = w.tabs.findIndex(t => t.id === id);
  if (index < 0 || w.pins.includes(id)) return;
  w.recent.unshift(...w.tabs.splice(index, 1));
  if (w.selected === id) w.selected = (w.tabs[index] ?? w.tabs.at(-1))?.id ?? null;
}

export function reopen(w: WindowState, id: string) {
  const index = w.recent.findIndex(t => t.id === id);
  if (index < 0) return;
  w.tabs.push(...w.recent.splice(index, 1));
  w.selected = id;
}

function tabGroups(w: WindowState) {
  const pinned: Tab[] = [], open: Tab[] = [];
  for (const tab of w.tabs) (w.pins.includes(tab.id) ? pinned : open).push(tab);
  return { pinned, open };
}

export function tabDirection(e: KeyboardEvent) {
  if (e.defaultPrevented || e.isComposing || e.keyCode === 229 || e.altKey) return 0;
  // Gnomon's keyd translates Cmd+Shift+[ and ] into Ctrl+Shift+Tab and Ctrl+Tab.
  if (e.ctrlKey && !e.metaKey && e.key === "Tab") return e.shiftKey ? -1 : 1;
  if (e.metaKey && e.shiftKey && !e.ctrlKey) {
    if (e.key === "[" || e.key === "{" || e.code === "BracketLeft") return -1;
    if (e.key === "]" || e.key === "}" || e.code === "BracketRight") return 1;
  }
  return 0;
}

export const textSizes = { min:14, default:18, max:24 };

export interface StripProps extends DesktopSession {
  tabRows?: Row[];
  fieldTitles?: ReadonlyMap<string,string>;
  app: AppInputs;
  window: WindowState;
  revision: number;
  controls: Controls;
  windows: WindowState[];
  views: ViewContext[];
  navigation?: Partial<Pick<History, "back" | "forward">>;
  textSize?: { value: number; change: (size: number) => void };
  labels?: (props: {view: ViewContext; title: string}) => ComponentChildren;
}
const dragType = "application/x-vada-tab";
export function DesktopTabs({ app, tabRows = app.rows, fieldTitles, window: w, controls, windows, views, navigation, bridge, textSize, labels = renderLabelControls }: StripProps) {
  const groups = tabGroups(w);
  const ownsKeys = views.some(view => view.owner);
  useLayoutEffect(() => {
    if (!ownsKeys) return;
    const cycle = (e: KeyboardEvent) => {
      if (e.ctrlKey !== e.metaKey && !e.altKey && !e.defaultPrevented && !e.isComposing && e.keyCode !== 229) {
        const key = e.key.toLowerCase();
        if ((key === "w" && !e.shiftKey) || key === "t") {
          e.preventDefault();
          if (e.repeat || overlayOpen()) return;
          if (key === "t" && !e.shiftKey) void controls.open({kind:"inbox"}, "here");
          else void controls.edit(win => {
            if (key === "w" && win.selected) closeTab(win, win.selected);
            if (key === "t" && win.recent.length) reopen(win, win.recent[0].id);
          });
          return;
        }
      }
      if (w.tabs.length < 2) return;
      const step = tabDirection(e);
      if (!step || overlayOpen()) return;
      e.preventDefault();
      // Resolve against the queued state so rapid presses advance once each.
      void controls.edit(win => {
        const { pinned, open } = tabGroups(win);
        const tabs = [...pinned, ...open];
        const i = tabs.findIndex(tab => tab.id === win.selected);
        if (i >= 0) win.selected = tabs[(i + step + tabs.length) % tabs.length].id;
      });
    };
    window.addEventListener("keydown", cycle);
    return () => window.removeEventListener("keydown", cycle);
  }, [ownsKeys, controls, w.tabs.length]);
  const [background, setBackground] = useState("");
  useLayoutEffect(() => {
    if (background && w.selected === background) {
      const tab = w.tabs.find(t => t.id === background);
      if (tab) showBackground(tab.selectedPane);
      setBackground("");
    }
  }, [background,w.selected]);
  const [popup, show] = useState("");
  const [query, search] = useState("");
  const [undo, setUndo] = useState("");
  useLayoutEffect(() => {
    if (!undo) return;
    const dismiss = () => setUndo("");
    const timer = window.setTimeout(dismiss, 6000);
    return () => window.clearTimeout(timer);
  }, [undo]);
  const bar = useRef<HTMLDivElement>(null);
  const drag = useRef<{tab: string; token: string} | null>(null);
  // Wayland can report the last in-window coordinates on dragend.
  // Track exits from the document separately from moves between children.
  const outsideWindow = useRef(false);
  useLayoutEffect(() => {
    const enter = () => { outsideWindow.current = false; };
    const leave = (e: DragEvent) => {
      if (!e.relatedTarget) outsideWindow.current = true;
    };
    document.addEventListener("dragenter", enter);
    document.addEventListener("dragleave", leave);
    return () => {
      document.removeEventListener("dragenter", enter);
      document.removeEventListener("dragleave", leave);
    };
  }, []);
  const channel = useRef<BroadcastChannel>();
  const menu = w.tabs.find(t => t.id === popup);
  const open = (name: string) => { setUndo(""); search(""); show(name); };
  const edit = (action: Edit) => { show(""); void controls.edit(action); };
  const close = (id: string) => {
    if (w.pins.includes(id)) return;
    setUndo(id);
    edit(win => closeTab(win, id));
  };
  useLayoutEffect(() => {
    const reveal = () => bar.current?.querySelector('.dt-tab:has([aria-selected="true"])')
      ?.scrollIntoView?.({inline:"nearest", block:"nearest"});
    reveal();
    window.addEventListener("resize", reveal);
    return () => window.removeEventListener("resize", reveal);
  }, [w.selected, w.pins.join()]);
  useLayoutEffect(() => {
    if (typeof BroadcastChannel === "undefined") return;
    const bus = new BroadcastChannel("vada-tabs-" + bridge.scope.profile);
    channel.current = bus;
    bus.onmessage = ({ data }) => {
      if (drag.current && data?.token === drag.current.token && typeof data.destination === "string") {
        const {tab} = drag.current;
        drag.current = null;
        void controls.move(tab, data.destination);
      }
    };
    return () => bus.close();
  }, [controls]);
  useLayoutEffect(() => {
    if (!popup) return;
    const outside = (e: Event) => { if (!bar.current?.contains(e.target as Node)) show(""); };
    document.addEventListener("pointerdown", outside);
    bar.current?.querySelector("input")?.focus();
    return () => document.removeEventListener("pointerdown", outside);
  }, [popup]);
  const info = new Map(w.tabs.map(t => [t.id, describe(t,tabRows,fieldTitles?.get(t.selectedPane),app)]));
  const names = new Map<string,Set<string>>();
  for (const {label,directory} of info.values()) {
    if (!names.has(label)) names.set(label,new Set());
    names.get(label)!.add(directory);
  }
  function item(tab: Tab) {
    const { label, directory, folder, serviceRole, waiting, unread, stopped } = info.get(tab.id)!;
    const subtitle = folder && (names.get(label)!.size > 1 ? directory : folder);
    const status = waiting ? "Waiting for you" :
      [stopped && "Stopped", unread && "Unread activity"].filter(Boolean).join(" · ") || undefined;
    const pinned = w.pins.includes(tab.id);
    const home = selectedPane(tab).target.kind === "inbox";
    const mark = !home && !serviceRole && !pinned && tab.panes.length === 1 ? drawing(tab.accent) : undefined;
    const description = [status, mark?.name].filter(Boolean).join(" · ");
    return <div class="dt-tab" data-service={serviceRole} key={tab.id} draggable data-tab={tab.id} data-tab-id={tab.id} data-home={home || undefined} data-pinned={pinned || undefined}
      data-waiting={waiting || undefined} data-stopped={stopped && !waiting || undefined} data-unread={unread || undefined}
      style={tab.accent ? {"--tab-color": tab.accent} : undefined}
      title={(status ? status + " · " : "") + label + " — " + directory} onContextMenu={e => { e.preventDefault(); open(tab.id); }}
      onMouseDown={e => { if (e.button === 1) e.preventDefault(); }}
      onAuxClick={e => { if (e.button === 1) { e.preventDefault(); close(tab.id); } }}
      onDragStart={e => {
        outsideWindow.current = false;
        drag.current = {tab:tab.id, token:uid()};
        e.dataTransfer!.effectAllowed = "move";
        e.dataTransfer!.setData(dragType, JSON.stringify(drag.current));
      }}
      onDragEnd={e => {
        if (e.dataTransfer?.dropEffect === "none" && drag.current &&
          (outsideWindow.current || e.clientX < 0 || e.clientY < 0 || e.clientX >= innerWidth || e.clientY >= innerHeight)) {
          drag.current = null;
          void controls.move(tab.id);
        }
      }}>
      <button role="tab" aria-label={label + " — " + directory} aria-description={description || undefined} aria-selected={tab.id === w.selected}
        onClick={() => edit(win => { if (win.tabs.some(t => t.id === tab.id)) win.selected = tab.id; })}>
        <span aria-hidden="true">{home ? <svg viewBox="0 0 20 20" width="20" height="20" fill="none" stroke="currentColor" stroke-width="1.6"><path d="M3 3h14v14H3z M10 3v14 M3 10h14"/></svg> : serviceRole ? serviceIcon(serviceRole) : pinned ? label.trim().split(/\s+/).map(word => word[0]).join("").slice(0,2).toUpperCase()
          : tab.panes.length === 2 ? "◫" : mark ? <Ribbon mark={mark} /> : <Icon name="chat" />}</span>
        {!pinned && <span class="dt-lines"><b>{label}</b>{subtitle && <small dir="rtl"><bdi>{subtitle}</bdi></small>}</span>}
        {status && <i aria-hidden="true" />}
        {tab.id === w.selected && <svg class="tab-corner" aria-hidden="true" viewBox="0 0 63 44" fill="none" stroke="currentColor" stroke-width="1.6">
          <path d="M1 44V15Q1 1 15 1H63 M3.65 44V15Q3.65 3.65 15 3.65H63 M6.3 44V15Q6.3 6.3 15 6.3H63" />
        </svg>}
      </button>
      {!pinned && <button aria-label="Close tab" onClick={() => close(tab.id)}><Icon name="close" /></button>}
    </div>;
  }
  const selectedTab = w.tabs.find(tab => tab.id === w.selected);
  const inInbox = !selectedTab || selectedPane(selectedTab).target.kind === "inbox";
  const waiting = app.rows.filter(waitsOnYou);
  const waitingTitle = waiting.length + " waiting for you";
  const choices = popup === "recent" ? w.recent : w.tabs;
  const matches = (text: string) => text.toLowerCase().includes(query.trim().toLowerCase());
  const view = views.find(v => v.tab === menu && v.pane.id === menu?.selectedPane);
  return <div class="dt-bar" ref={bar} onKeyDown={e => {
    if (popup && e.key === "Escape") { e.preventDefault(); show(""); }
  }} onDragOver={e => {
    if (e.dataTransfer?.types.includes(dragType)) { e.preventDefault(); e.dataTransfer.dropEffect = "move"; }
  }} onDrop={e => {
    const raw = e.dataTransfer?.getData(dragType);
    if (!raw) return;
    e.preventDefault();
    let data;
    try { data = JSON.parse(raw); } catch { return; }
    if (typeof data?.token !== "string" || !data.token || typeof data.tab !== "string") return;
    if (data.token !== drag.current?.token) {
      channel.current?.postMessage({ token: data.token, tab: data.tab, destination: w.id });
      return;
    }
    if (data.tab !== drag.current?.tab) return;
    drag.current = null;
    const before = (e.target as Element).closest<HTMLElement>("[data-tab]")?.dataset.tab;
    edit(win => {
      const index = win.tabs.findIndex(t => t.id === data.tab);
      if (index < 0 || before === data.tab) return;
      const [moving] = win.tabs.splice(index, 1);
      const target = win.tabs.findIndex(t => t.id === before);
      win.tabs.splice(target < 0 ? win.tabs.length : target, 0, moving);
    });
  }}>
    <div class="dt-pins" role="tablist" aria-label="Pinned tabs">{groups.pinned.map(item)}</div>
    <div class="dt-flow" role="tablist" aria-label="Open tabs">{groups.open.map(item)}</div>
    <button aria-label="New tab" title="New Field tab" onClick={() => {
      open("");
      void controls.open({kind:"inbox"}, "here");
    }}><Icon name="plus" /></button>
    <div class="dt-actions">
      {navigation && <button aria-label="Go back" disabled={!navigation.back} onClick={navigation.back}>←</button>}
      {navigation && <button aria-label="Go forward" disabled={!navigation.forward} onClick={navigation.forward}>→</button>}
      {!inInbox && waiting.length > 0 && <button class="dt-waiting" aria-label={waitingTitle} title={waitingTitle}
        aria-expanded={popup === "waiting"} onClick={() => open(popup === "waiting" ? "" : "waiting")}>
        <Icon name="question" />{waiting.length}<span>waiting for you</span>
      </button>}
    </div>
    <button aria-label="Recently closed" onClick={() => open("recent")}><Icon name="history" /></button>
    {!!w.tabs.length && <button aria-label="Search open tabs" onClick={() => open("all")}>{w.tabs.length}<Icon name="chevronUp" /></button>}
    <button aria-label="Window menu" onClick={() => open(w.selected ?? "window")}><Icon name="more" /></button>
    {(menu || (popup === "window" && !w.tabs.length)) && <div role="menu" class="dt-popup">
      <button onClick={() => { show(""); void controls.newWindow(); }}>New window</button>
      {!menu && views[0] && <button onClick={() => { show(""); showBackground(views[0].pane.id); }}>Background</button>}
      {textSize && <div class="dt-size" role="group" aria-label="Text size">
        <span>Text size</span>
        {/* Keep focus inside the popup when a button reaches its limit. */}
        <button aria-label="Decrease text size" aria-disabled={textSize.value <= textSizes.min}
          onClick={() => { if (textSize.value > textSizes.min) textSize.change(textSize.value - 1); }}>−</button>
        <button aria-label="Reset text size" title={`Reset to ${textSizes.default} px`} onClick={() => textSize.change(textSizes.default)}>
          {textSize.value} px
        </button>
        <button aria-label="Increase text size" aria-disabled={textSize.value >= textSizes.max}
          onClick={() => { if (textSize.value < textSizes.max) textSize.change(textSize.value + 1); }}>+</button>
      </div>}
      {menu && <>
        <button onClick={() => {
          setBackground(menu.id);
          edit(win => { if (win.tabs.some(t => t.id === menu.id)) win.selected = menu.id; });
        }}>Background</button>
        {view?.toggleSidebar && selectedPane(menu).target.kind !== "inbox" && <button onClick={() => {
          view.toggleSidebar?.();
          edit(win => { if (win.tabs.some(t => t.id === menu.id)) win.selected = menu.id; });
        }}>{view.sidebar ? "Hide" : "Show"} Inbox sidebar</button>}
        {view?.closePane && <button onClick={() => { show(""); view.closePane?.(); }}>Close pane</button>}
        <button onClick={() => edit(win => {
          if (!win.tabs.some(t => t.id === menu.id)) return;
          win.pins = win.pins.includes(menu.id) ? win.pins.filter(id => id !== menu.id) : [...win.pins, menu.id];
        })}>{w.pins.includes(menu.id) ? "Unpin" : "Pin"} tab</button>
        <button onClick={() => { show(""); void controls.open(selectedPane(menu).target, "here", {original:menu,app}); }}>Duplicate tab</button>
        {menu.panes.length === 1 && view?.pane.target.kind === "session" &&
          <button onClick={() => edit(win => {
            const current = win.tabs.find(t => t.id === menu.id);
            if (!current || current.panes.length !== 1) return;
            const right = newPane(current.panes[0].target, current.panes[0]);
            current.panes.push(right);
            current.selectedPane = right.id;
            current.divider = .5;
          })}>Split conversation</button>}
        {view && labels({view, title: info.get(menu.id)!.title})}
        {windows.filter(win => win.id !== w.id).map((win, i) =>
          <button key={win.id} onClick={() => { show(""); void controls.move(menu.id, win.id); }}>Move to other window {i+1}</button>)}
        <button onClick={() => { show(""); void controls.move(menu.id); }}>Move to new window</button>
        <button disabled={!w.recent.length} onClick={() => edit(win => reopen(win, w.recent[0].id))}>Reopen closed tab</button>
        <button disabled={w.pins.includes(menu.id)} onClick={() => close(menu.id)}>Close tab</button>
      </>}
    </div>}
    {popup === "waiting" && <div role="dialog" aria-label="Waiting for you" class="dt-popup dt-waiting-list">
      <strong>{waiting.length ? "Waiting for you" : "Nothing waiting for you"}</strong>
      {waiting.map(row => <button key={row.key} onClick={() => {
        show("");
        void controls.open(rowTarget(row), "select",{app});
      }}>
        <span>{row.label || row.project || row.host}</span>
        <small>{[row.label && (row.project || row.host),
          row.question ? parseQuestion(row.question).title : row.summary].filter(Boolean).join(" · ")}</small>
      </button>)}
      <button onClick={() => show("")}>Dismiss</button>
    </div>}
    {(popup === "all" || popup === "recent") && <div role="dialog" class="dt-popup">
      <strong>{popup === "all" ? "Open tabs" : "Recently closed"}</strong>
      <input type="search" aria-label="Search tabs and projects" placeholder="Search tabs and projects" value={query} onInput={e => search(e.currentTarget.value)} />
      {choices.map(t => {
        const {label,directory} = describe(t,tabRows,fieldTitles?.get(t.selectedPane),app);
        const mark = drawing(t.accent);
        return matches(label+" "+directory) && <button key={t.id} onClick={() => edit(win => {
          if (popup === "recent") reopen(win,t.id);
          else if (win.tabs.some(tab => tab.id === t.id)) win.selected = t.id;
        })}>
          {mark && <span class="tab-key" style={{color:t.accent}}><Ribbon mark={mark} /></span>}
          {label} <small>{directory}</small>
        </button>;
      })}
      <button onClick={() => show("")}>Dismiss</button>
    </div>}
    {!popup && w.recent[0]?.id === undo && <button class="dt-undo" onClick={() => edit(win => reopen(win,undo))}>Undo close</button>}
  </div>;
}

export function renderTabStrip(props: StripProps) {
  return <DesktopTabs {...props} />;
}
