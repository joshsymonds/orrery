import { strip, syncTabs } from "./sync";
import type { ComponentChildren } from "preact";
import { useCallback, useLayoutEffect, useMemo, useRef, useState } from "preact/hooks";
import { useRecovery } from "./recovery";
import { useFields } from "./home";
import type { FieldLayouts } from "../field";
import { App } from "../app";
import { useStartedSessions } from "../started";
import { type Row, waitsOnYou } from "../rows";
import type { Address } from "../router";
import { windowTitle } from "../titleparts";
import { DesktopContext, type AppInputs, type DesktopSession, type ViewContext } from "./context";
import { durableSession, rowTarget, setPaneDraft, type Pane, type Tab, type Target, type Workspace } from "./contracts";
import { tabTitle } from "./labels";
import { assignmentOrder } from "./ribbons";
import { closePane, renderSurface } from "./panes";
import { restoreConversation, type RestoreConversation } from "./restore";
import { closeTab, connectTabs, describe, newTab, textSizes, renderTabStrip, resolveRow, tabActions as TabActions, type StripProps } from "./tabs";

interface PaneHistory { entries: HistoryEntry[]; index: number; layouts: FieldLayouts }
interface HistoryEntry {
  // Keep the source row across the conversation → Inbox remount and Back/Forward.
  projectSource?: string;
  address: Address;
  target: Target;
}
const unavailable = "Conversation unavailable. Try again after the list updates.";

interface Session extends DesktopSession {
  restore?: RestoreConversation;
  labels?: StripProps["labels"];
  content?: (props: {view: ViewContext; retained: ComponentChildren}) => ComponentChildren;
  onRename?: ViewContext["onRename"];
  onDelivery?: ViewContext["onDelivery"];
}
const resolve: RestoreConversation = (pane, app) => {
  const row = resolveRow(pane.target, app.rows);
  if (row) return {availability: "ready", row};
  return {availability: app.answered && !app.listFailed ? "missing" : "pending"};
};

function addressOf(row?: AppInputs["rows"][number]): Address {
  return {view: row?.archived ? "archived" : "inbox", entry: !row ? null : row.kind === "session"
    ? {kind:"session", id:row.id} : {kind:"pane", host:row.host, pane:row.id}};
}

// Electron partitions local storage by profile and service. Share this
// preference across its windows without writing any tab or draft state.
const sizeKey = "vada.desktop.textSize";
function readSize(): number {
  try {
    const value = Number(window.localStorage.getItem(sizeKey));
    if (Number.isInteger(value) && value >= textSizes.min && value <= textSizes.max) return value;
  } catch { /* Storage may be disabled. */ }
  return textSizes.default;
}

function useTextSize() {
  const [value, setValue] = useState(readSize);
  useLayoutEffect(() => {
    const sync = (event: StorageEvent) => {
      if (event.key === sizeKey || event.key === null) setValue(readSize());
    };
    window.addEventListener("storage", sync);
    return () => window.removeEventListener("storage", sync);
  }, []);
  return {value, change(size: number) {
    setValue(size);
    try { window.localStorage.setItem(sizeKey, String(size)); }
    catch { /* The control still works for this window. */ }
  }};
}

function Divider({ratio, resize}: {ratio:number; resize: (value:number) => void}) {
  const start = useRef<DOMRect>();
  function finish(el: HTMLDivElement) {
    start.current = undefined;
    el.parentElement?.style.removeProperty("--preview");
  }
  return <div class="dt-divider" role="separator" aria-label="Resize panes" aria-orientation="vertical"
    aria-valuenow={Math.round(ratio*100)} title="Drag to resize · Double-click to center"
    onPointerDown={e => {
      if (e.button !== 0) return;
      start.current = e.currentTarget.parentElement!.getBoundingClientRect();
      e.currentTarget.setPointerCapture(e.pointerId);
      e.preventDefault();
    }}
    onPointerMove={e => {
      const rect = start.current;
      if (!rect) return;
      const min = Math.min(0.5, 280 / rect.width);
      const value = Math.max(min,Math.min(1-min,(e.clientX-rect.left)/rect.width));
      e.currentTarget.parentElement!.style.setProperty("--preview",value*100+"%");
    }}
    onPointerUp={e => {
      const el = e.currentTarget;
      const value = parseFloat(el.parentElement!.style.getPropertyValue("--preview"));
      if (Number.isFinite(value)) resize(value/100);
      finish(el);
    }}
    onPointerCancel={e => finish(e.currentTarget)}
    onDblClick={() => resize(0.5)} />;
}

export function DesktopWorkspace({app,session}: {app: AppInputs; session: Session}) {
  const lastOwner = useRef<string>();
  if (!session.bridge.orderedStartup) return <div class="dt-upgrade" role="alert">
    Update Vada Desktop to match this service, then relaunch to open your saved workspace.
  </div>;
  if (app.host) lastOwner.current = app.host.ownerScope;
  const owner = lastOwner.current;
  const scope = owner ? JSON.stringify([owner,session.bridge.scope.profile]) : "";
  if (!scope && session.tabs) return <div role="status">Checking workspace account…</div>;
  return <WorkspaceWindow key={scope} source={app} session={session} scope={scope} />;
}

// Bare panes have no guarded server write. Keep one verified read per
// address in this Electron profile, including the occupant and activity.
const liveSeenPrefix = "vada.desktop.liveSeen.";
function liveRead(scope: string, service: string, row: Row) {
  if (!scope || row.kind !== "pane" || row.archiveId || !row.liveIdentity) return;
  return {
    key: liveSeenPrefix + JSON.stringify([service,scope,row.host,row.id]),
    value: JSON.stringify([row.liveIdentity,row.changed]),
  };
}

function WorkspaceWindow({source,session,scope}: {source:AppInputs; session:Session; scope:string}) {
  const started = useStartedSessions(source.rows);
  const service = session.bridge.scope.service;
  const [seen,setSeen] = useState(() => new Map<string,Row>());
  useLayoutEffect(() => {
    const sync = (event: StorageEvent) => {
      if (event.key === null || event.key.startsWith(liveSeenPrefix)) setSeen(previous => new Map(previous));
    };
    window.addEventListener("storage",sync);
    return () => window.removeEventListener("storage",sync);
  },[]);
  const rows = useMemo(() => started.rows.map(row => {
    if (!row.unseen) return row;
    const read = liveRead(scope,service,row);
    if (read) {
      try {
        if (window.localStorage.getItem(read.key) === read.value) return {...row,unseen:false};
      } catch { /* Keep this window's dwell result when storage is disabled. */ }
    }
    // A newly listed service reply can have the same timestamp as its predecessor.
    const previous = seen.get(read?.key ?? row.key);
    return previous && previous.changed === row.changed && previous.archiveId === row.archiveId &&
      previous.liveIdentity === row.liveIdentity && (!row.serviceRole || previous === row)
      ? {...row,unseen:false} : row;
  }),[started.rows,seen,scope,service]);
  const app = {...source, rows, onSessionStarted: started.add, onSeen(row:Row) {
    source.onSeen?.(row);
    const read = liveRead(scope,service,row);
    if (read) {
      try {
        window.localStorage.setItem(read.key,read.value);
        session.bridge.flushStorage?.();
      } catch { /* The in-memory result still applies in this window. */ }
    }
    setSeen(previous => new Map(previous).set(read?.key ?? row.key,row));
  }};
  // The mounted composer and reader already show their own edits. Keep every
  // saved draft and scroll position for restore, without rendering all retained
  // tabs again when the host echoes a keystroke or a scroll event.
  const latest = useRef<Workspace>();
  const [, setLayout] = useState("");
  const draw = (next: Workspace) => {
    latest.current = next;
    setLayout(JSON.stringify(next.windows, (key, value) =>
      key === "draft" || key === "draftPromptId" || key === "draftPendingId" || key === "anchor" ? undefined : value));
  };
  const snapshot = latest.current;
  const textSize = useTextSize();
  useLayoutEffect(() => {
    const timers = new Map<HTMLElement,number>();
    const reveal = (event: Event) => {
      const target = event.target;
      if (!(target instanceof HTMLElement) || !target.matches(".reader,.inbox-rows,.dt-popup,.dt-flow")) return;
      if (target.dataset.scrolling === undefined) target.dataset.scrolling = "";
      window.clearTimeout(timers.get(target));
      timers.set(target,window.setTimeout(() => {
        delete target.dataset.scrolling;
        timers.delete(target);
      },700));
    };
    document.addEventListener("scroll",reveal,true);
    return () => {
      document.removeEventListener("scroll",reveal,true);
      timers.forEach(timer => window.clearTimeout(timer));
    };
  }, []);
  const [usageSlot, setUsageSlot] = useState<HTMLDivElement | null>(null);
  const [sidebars, setSidebars] = useState<Set<string>>(() => new Set());
  const [error, report] = useState("");
  const [active, focus] = useState(true);
  const bridge = session.bridge;
  const currentApp = useRef(app);
  currentApp.current = app;
  const controls = useMemo(() => connectTabs(bridge, draw, report, focus,scope,()=>currentApp.current), [bridge,scope]);
  useLayoutEffect(() => {
    const stop = controls.start();
    window.addEventListener("pagehide", controls.flush);
    window.addEventListener("blur", controls.flush);
    return () => {
      window.removeEventListener("pagehide", controls.flush);
      window.removeEventListener("blur", controls.flush);
      stop();
    };
  }, [controls]);
  const recovered = useRecovery(scope,snapshot,controls);
  const saved = snapshot?.windows.find(win => win.id === bridge.scope.window);
  const sync = useRef<ReturnType<typeof syncTabs>>();
  useLayoutEffect(() => {
    if (!session.tabs) return;
    const subscription = syncTabs(session.tabs, bridge.scope.window, controls, () => latest.current);
    sync.current = subscription;
    return () => { subscription.stop(); sync.current = undefined; };
  }, [controls, session.tabs]);
  const layout = useMemo(() => saved && JSON.stringify(strip(saved)), [saved]);
  useLayoutEffect(() => { if (layout) sync.current?.changed(); }, [layout, controls]);
  const w = saved;
  const empty = w?.tabs.length === 0;
  useLayoutEffect(() => {
    if (!empty) return;
    void controls.edit(win => {
      if (win.tabs.length) return;
      const home = newTab({kind:"inbox"},[]);
      home.copy = "home:"+home.id;
      // Leave the original first accent available for the first reader.
      home.accent = assignmentOrder[assignmentOrder.length-1];
      win.tabs.push(home);
      win.selected = home.id;
    });
  },[empty,controls]);
  const fields = useFields(app,scope,controls,snapshot,w);
  const openTab = useCallback((row: Row, where: "background" | "window") => {
    void controls.open(rowTarget(row),where,{app:currentApp.current});
  },[controls]);
  const selected = w?.tabs.find(t => t.id === w.selected);
  // Tab order is independent of which tab the owner was just reading.
  const visits = useRef<string[]>([]);
  useLayoutEffect(() => {
    if (!saved) return;
    const open = new Set(saved.tabs.map(t => t.id));
    visits.current = visits.current.filter(id => open.has(id) && id !== saved.selected);
    if (saved.selected) visits.current.unshift(saved.selected);
  }, [saved]);
  const root = useRef<HTMLDivElement>(null);
  // Only tab descriptions see verified aliases. The Inbox and restore lookup
  // must still use the service inventory, even when several panes share an ID.
  const [aliases, setAliases] = useState(() => new Map<string, Row>());
  const registerUnlisted = useCallback((pane: string, row: Row) => {
    setAliases(previous => new Map(previous).set(pane, row));
    return () => setAliases(previous => {
      const next = new Map(previous);
      next.delete(pane);
      return next;
    });
  }, []);
  const tabRows = aliases.size ? [...app.rows, ...aliases.values()] : app.rows;
  const title = windowTitle(selected ? tabTitle(selected, { rows: tabRows }, describe(selected, tabRows, fields.titles.get(selected.selectedPane),app).title) : "");
  useLayoutEffect(() => {
    if (!w) return;
    document.title = title;
    void controls.title(title);
  }, [title, !!w, controls]);
  const history = useRef(new Map<string, PaneHistory>());
  // Undo can still restore a recent tab. Once a pane leaves both lists its navigation stack
  // and sidebar state have no remaining consumer in this window.
  useLayoutEffect(() => {
    if (!w) return;
    const panes = new Set([...w.tabs, ...w.recent].flatMap(tab => tab.panes.map(p => p.id)));
    for (const id of history.current.keys()) if (!panes.has(id)) history.current.delete(id);
    setSidebars(previous => {
      const kept = new Set([...previous].filter(id => panes.has(id)));
      return kept.size === previous.size ? previous : kept;
    });
  }, [w]);
  const selection = useRef({key:"", number:0});
  const key = active && selected ? selected.id + "/" + selected.selectedPane : "";
  if (selection.current.key !== key) selection.current = {key, number:selection.current.number+1};
  const warning = error && <button role="alert" onClick={() => report("")}>{error}</button>;
  if ((scope && !recovered) || !w || !snapshot) return <div>{warning || "Opening workspace…"}</div>;
  // Pane callbacks can keep this render's views alive across tab switches.
  // A mounted VNode points back into the whole workspace tree. Pass it only
  // to the renderer so an idle pane cannot pin every sibling's old DOM.
  const views: ViewContext[] = [];
  let navigation: StripProps["navigation"];
  const content = w.tabs.map(tab => recovered instanceof Set && recovered.has(tab.id) ? null : <div class="dt-view" data-split={tab.panes.length === 2 || undefined} key={tab.id} hidden={tab !== selected} inert={tab !== selected}
    style={{"--split":tab.divider*100+"%", "--tab-color":tab.accent}}>
    {tab.panes.map(pane => {
      const owns = active && selected === tab && pane.id === tab.selectedPane;
      const owner = owns ? {window:w.id, tab:tab.id, pane:pane.id, selection:selection.current.number} : null;
      const update = (change: (p: Pane) => void, field?: "draft" | "anchor") => {
        const edit: Parameters<typeof controls.edit>[0] = win => {
          const current = win.tabs.find(t => t.id === tab.id)?.panes.find(p => p.id === pane.id);
          if (current && JSON.stringify(current.target) === JSON.stringify(pane.target)) change(current);
        };
        if (field) controls.save(field + ":" + pane.id, edit);
        else void controls.edit(edit);
      };
      const result = (session.restore ?? resolve)(pane, app);
      const row = result.availability === "ready" ? result.row : undefined;
      const stack: PaneHistory = history.current.get(pane.id) ?? {entries:[{address:addressOf(row),target:pane.target}],index:0,layouts:new Map()};
      if (row || pane.target.kind === "inbox") history.current.set(pane.id,stack);
      const select = (target: Target) => void controls.open(target,"select",{app});
      const navigate = (target: Target) => {
        report(message => message === unavailable ? "" : message);
        if (pane.target.kind === "inbox" && target.kind !== "inbox") {
          select(target);
          return;
        }
        update(p => {
          if (JSON.stringify(p.target) !== JSON.stringify(target)) {
            p.target = target;
            p.anchor = null;
            setPaneDraft(p, "");
          }
          p.availability = "ready";
        });
      };
      const step = (delta: number) => {
        const saved = stack.entries[stack.index + delta];
        if (!saved) return;
        let target = saved.target;
        if (target.kind === "pane" || target.kind === "session") {
          const resolved = restoreConversation({...pane,target},app);
          if (resolved.availability !== "ready") {
            report(unavailable);
            return;
          }
          target = rowTarget(resolved.row);
        }
        stack.index += delta;
        navigate(target);
      };
      const local: ViewContext["history"] = {
        address: row ? addressOf(row) : stack.entries[stack.index].address,
        projectSource: stack.entries[stack.index].projectSource,
        back: () => step(-1), forward: () => step(1),
        onAddress(address,mode) {
          if (!owns) return;
          const entry = address.entry;
          const next = app.rows.find(r => entry?.kind === "session" ? r.kind === "session" && r.id === entry.id :
            entry?.kind === "pane" && r.kind === "pane" && r.host === entry.host && r.id === entry.pane);
          if (!next && (entry?.kind === "session" || entry?.kind === "pane")) return;
          const target: Target = next ? rowTarget(next) : {kind:"inbox"};
          if (mode === "push") stack.entries.splice(++stack.index);
          stack.entries[stack.index] = {address,target,projectSource:entry?.kind === "project" ? row?.key : undefined};
          navigate(target);
        },
      };
      if (selected === tab && pane.id === tab.selectedPane) {
        navigation = {
          back: stack.index > 0 ? local.back : undefined,
          forward: stack.index + 1 < stack.entries.length ? local.forward : undefined,
        };
      }
      const inputs = {...app, address:local.address, onAddress:local.onAddress, onWindow:undefined,
        onViewing:owns ? app.onViewing : undefined, onAlertsSeen:owns ? app.onAlertsSeen : undefined};
      const retained = <App {...inputs} />;
      const resolved = row && (pane.target.kind === "session" || pane.target.kind === "pane") ? { ...pane, availability: result.availability, target: rowTarget(row) } : pane;
      const view: ViewContext = { ...session, app:inputs, window:w, tab, pane:resolved, owner, history:local,
        registerUnlisted, usageSlot,
        renderField: pane.target.kind === "inbox" ? browse => fields.render(view,browse,stack.layouts) : undefined,
        sidebar: sidebars.has(pane.id),
        toggleSidebar: () => setSidebars(prev => {
          const next = new Set(prev);
          if (!next.delete(pane.id)) next.add(pane.id);
          return next;
        }),
        openConversation: row => select(rowTarget(row)),
        onArchived: row => {
          app.onRetry?.();
          const matches = (t: Tab) => t.id === tab.id && t.panes.some(p =>
            p.id === pane.id && durableSession(p.target) === row.archiveId);
          const survives = (t: Tab) => t.panes.some(p => durableSession(p.target) !== row.archiveId);
          // The native host protects pinned tabs. Unpin only if this archive
          // closes the whole tab, then recheck the target on the fresh snapshot.
          void controls.edit(win => {
            const current = win.tabs.find(matches);
            if (current && !survives(current)) win.pins = win.pins.filter(id => id !== current.id);
          });
          void controls.edit(win => {
            const index = win.tabs.findIndex(matches);
            const current = win.tabs[index];
            if (!current) return;
            if (survives(current)) {
              win.tabs[index] = closePane(current, pane.id);
              return;
            }
            const wasSelected = win.selected === current.id;
            if (win.pins.includes(current.id)) return;
            closeTab(win, current.id);
            if (wasSelected) {
              win.selected = visits.current.find(id => win.tabs.some(t => t.id === id)) ?? win.selected;
            }
          });
        },
        closePane: tab.panes.length === 2 ? () => void controls.edit(win => {
          win.tabs = win.tabs.map(t => t.id === tab.id && t.panes.length === 2 && t.panes.some(p => p.id === pane.id)
            ? closePane(t,pane.id) : t);
        }) : undefined,
        onRename: (...args) => session.onRename?.(...args),
        onDelivery: (event, sent, observed) => {
          session.onDelivery?.(event);
          if (event.phase === "failed") update(p => {
            if (p.draftPendingId === event.promptId) delete p.draftPendingId;
          });
          if (event.phase === "accepted") update(p => {
            if (p.draft === sent && p.draftPromptId === observed) setPaneDraft(p, "");
          });
        },
        onReading: anchor => update(p => { p.anchor = anchor; }, "anchor"),
        flushDraft: controls.flush,
        onDraft: (text, observed) => update(p => setPaneDraft(p, text, observed), "draft"),
      };
      views.push(view);
      const flex = tab.panes.length === 1 ? 1 : pane === tab.panes[0] ? tab.divider : 1 - tab.divider;
      return <DesktopContext.Provider key={pane.id} value={view}>
        <div class="dt-pane" data-pane={pane.id} data-waiting={row && waitsOnYou(row) || undefined} style={{flex}}
          onPointerDownCapture={() => {
            if (tab.selectedPane !== pane.id) void controls.edit(win => {
              const current = win.tabs.find(t => t.id === tab.id);
              if (current?.panes.some(p => p.id === pane.id)) current.selectedPane = pane.id;
            });
          }}>
          {session.content ? session.content({view,retained}) ?? retained :
            renderSurface({pane,tab,retained,alpha:controls.alpha,change:edit => void controls.edit(win => {
              win.tabs = win.tabs.map(current => current.id === tab.id && current.panes.some(p => p.id === pane.id)
                ? edit(current) : current);
            })})}
        </div>
      </DesktopContext.Provider>;
    })}
    {tab.panes.length === 2 && <Divider ratio={tab.divider} resize={value => void controls.edit(win => {
      const current = win.tabs.find(t => t.id === tab.id);
      if (current?.panes.length === 2) current.divider = value;
    })} />}
  </div>);
  return <TabActions.Provider value={openTab}>
    <div ref={root} class="dt-workspace" data-active={active} style={{"--dt-size": textSize.value + "px"}}>
      <div class="dt-usage" ref={setUsageSlot} />
      {warning}
      <div class="dt-stage">{content}</div>
      {renderTabStrip({...session,app,tabRows,fieldTitles:fields.titles,window:w,windows:snapshot.windows,revision:snapshot.revision,controls,views,navigation,textSize})}
    </div>
  </TabActions.Provider>;
}

export function renderWorkspace(app: AppInputs, session?: Session) {
  return session ? <DesktopWorkspace app={app} session={session} /> : <App {...app} />;
}
