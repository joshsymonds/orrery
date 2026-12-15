import { useState } from "preact/hooks";
import { couldNotTell, nothingChanged, runWrite, type WriteOutcome } from "../accountswrite";
import type { Clients } from "../actions";
import { parseRoute } from "../magnum/route";
import { RenameField } from "../renamefield";
import type { Row } from "../rows";
import accents from "./accents.json";
import type { AppInputs, ViewContext } from "./context";
import { appId, version, type DesktopBridge, type Tab, type Target, type Workspace } from "./contracts";

// The desktop study's accent tokens are also the values stored on a tab.
const palette = { None: null, ...accents };

export function renameable(row: Row): boolean {
  return row.kind === "pane" ? row.archiveKind === "session" : row.archiveKind === "headless";
}

export function renameNote(outcome: WriteOutcome<unknown>) {
  return outcome.kind === "refused" ? `Not renamed: ${outcome.reason} ${nothingChanged}` : couldNotTell;
}

// A window has one row loader, shared by the strip and all retained Apps.
// Broadcast invalidations only. Another window must read its own server answer.
const sessions = new WeakMap<DesktopBridge, ReturnType<typeof connectLabels>>();

export function connectLabels(bridge: DesktopBridge, rows: () => Row[], publish: (rows: Row[]) => void, reload: () => void) {
  const channel = new BroadcastChannel(JSON.stringify([appId, bridge.scope.service, bridge.scope.profile, "titles"]));
  let generation = 0;
  let snapshot: Workspace | undefined;
  const unsubscribe = bridge.subscribe(event => {
    if (event.kind === "snapshot" && (!snapshot || event.state.revision > snapshot.revision)) snapshot = event.state;
  });
  const invalidate = () => {
    generation++;
    reload();
  };
  channel.onmessage = invalidate;
  // Selection and navigation set the initial native title in the strip.
  // Only update a following conversation here, and only on a title change.
  const refreshTitle = (next: Row[]) => {
    const win = snapshot?.windows.find(w => w.id === bridge.scope.window);
    const tab = win?.tabs.find(t => t.id === win.selected);
    if (!tab || tab.label || tab.panes.length !== 1) return;
    const target = tab.panes[0].target;
    if (target.kind === "magnum" && parseRoute(target.route)?.layout.kind !== "conv") return;
    const previous = conversation(target, rows());
    const current = conversation(target, next);
    if (!previous || !current || current.label === previous.label) return;
    const title = tabTitle(tab, { rows: next }, current.project || current.id);
    document.title = title;
    void bridge.invoke({ appId, version, ...bridge.scope, request: crypto.randomUUID(), kind: "title", title })
      .then(answer => {
        if (answer.kind !== "ok") console.error("Native title update refused", answer.kind);
      }, () => console.error("Native title update failed"));
  };
  const session = {
    refreshTitle,
    generation: () => generation,
    snapshot: () => snapshot,
    finish(start: number, row: Row, title: string, outcome: WriteOutcome<unknown>) {
      if (outcome.kind === "refused") return true;
      const current = start === generation && rows().some(item =>
        item.key === row.key && item.archiveId === row.archiveId && item.label === row.label);
      generation++;
      if (current && outcome.kind === "done") {
        const next = rows().map(item => item.key === row.key ? { ...item, label: title } : item);
        refreshTitle(next);
        publish(next);
      }
      channel.postMessage(null);
      reload();
      return current || outcome.kind === "unknown";
    },
    close() {
      unsubscribe();
      channel.close();
      sessions.delete(bridge);
    },
  };
  sessions.set(bridge, session);
  return session;
}

export async function renameConversation(clients: Clients, row: Row, title: string, view: ViewContext | null) {
  const session = view && sessions.get(view.bridge);
  const start = session?.generation() ?? 0;
  const outcome = await runWrite<unknown>(() =>
    row.kind === "pane"
      ? clients.panes.rename({ pane: row.id, host: row.host, title })
      : clients.control.rename({ id: row.id, title }),
  );
  if (view) {
    if (!session || (sessions.get(view.bridge) === session && session.finish(start, row, title, outcome))) {
      view.onRename(row, title, outcome);
    }
  }
  return outcome;
}

function conversation(target: Target, rows: Row[]) {
  if (target.kind === "pane") {
    return rows.find(row => row.kind === "pane" && row.host === target.host && row.id === target.pane &&
      (!target.session || row.archiveId === target.session));
  }
  const layout = target.kind === "magnum" && parseRoute(target.route)?.layout;
  const id = target.kind === "session" ? target.session : layout && "conv" in layout && layout.conv;
  return id ? rows.find(row => row.kind === "session" ? row.id === id : row.archiveId === id) : undefined;
}

export function sourceTitle(tab: Tab, app: Pick<AppInputs, "rows" | "designs">, fallback: string) {
  const target = tab.panes[0].target;
  const layout = target.kind === "magnum" && parseRoute(target.route)?.layout;
  const piece = layout && "opened" in layout && layout.opened.piece;
  const title = piece ? app.designs?.find(d => d.id === piece.id)?.title : conversation(target, app.rows)?.label;
  return title || fallback;
}

export function copySuffix(tab: Tab) {
  const number = tab.copy.split(":")[0];
  return /^[2-9]$|^[1-9]\d+$/.test(number) ? " · " + number : "";
}

export function tabTitle(tab: Tab, app: Pick<AppInputs, "rows" | "designs">, fallback: string) {
  return tab.label ?? sourceTitle(tab, app, fallback) + copySuffix(tab);
}

type Patch = Partial<Pick<Tab, "accent" | "label">>;

// Resolve by stable identity against the latest host snapshot. Never write a
// captured window back at a newer revision (it could erase drafts or a move).
export async function editTab(bridge: DesktopBridge, tab: Tab, patch: Patch) {
  const state = sessions.get(bridge)?.snapshot();
  const win = state?.windows.find(w => w.id === bridge.scope.window);
  const current = win?.tabs.find(t => t.id === tab.id && t.copy === tab.copy);
  if (!state || !win || !current) throw new Error("Tab unavailable. Reopen its menu.");
  const tabs = win.tabs.map(t => t === current ? { ...t, ...patch } : t);
  const response = await bridge.invoke({
    appId, version, ...bridge.scope, request: crypto.randomUUID(), kind: "update",
    revision: state.revision, next: { ...win, tabs },
  });
  if (response.kind !== "ok" && response.kind !== "snapshot") throw new Error("Tab changed. Try again.");
}

interface Props {
  title: string;
  tab: Pick<Tab, "label" | "accent">;
  edit(patch: Patch): Promise<void>;
  rename?: (title: string) => Promise<WriteOutcome<unknown>>;
}

export function DesktopLabels({ title, tab, edit, rename }: Props) {
  const [mode, setMode] = useState<"label" | "rename" | null>(null);
  const [text, setText] = useState("");
  const [saving, setSaving] = useState(false);
  const [note, setNote] = useState("");
  const close = () => {
    setNote("");
    setMode(null);
  };
  async function save(patch?: Patch, value?: string) {
    setSaving(true);
    setNote("");
    try {
      if (patch) await edit(patch);
      else if (rename && value) {
        const outcome = await rename(value);
        if (outcome.kind !== "done") {
          setNote(renameNote(outcome));
          return;
        }
      }
      close();
    } catch (error) {
      setNote(error instanceof Error ? error.message : "Could not save name or color.");
    } finally {
      setSaving(false);
    }
  }
  if (mode === "rename") return <RenameField title={title} saving={saving} note={note}
    onSave={value => void save(undefined, value)} onCancel={close} />;
  return <section class="desktop-labels" onKeyDown={event => {
    if (mode && event.key === "Escape") {
      event.stopPropagation();
      close();
    }
  }}>
    {mode === "label" ? <form onSubmit={event => {
      event.preventDefault();
      void save({ label: text.trim() || null });
    }}>
      <label>Label this tab only
        <input autoFocus aria-label="Tab name" placeholder={title} value={text}
          onInput={event => setText(event.currentTarget.value)} />
      </label>
      <small>Clear the label to follow the original title.</small>
      <button type="button" onClick={close}>Cancel</button>
      <button disabled={saving}>Save name</button>
    </form> : <>
      <small>Tab color</small>
      <div>{Object.entries(palette).map(([name, accent]) =>
        <button key={name} type="button" disabled={saving} title={name} aria-label={name}
          aria-pressed={accent === tab.accent} class="desktop-swatch"
          style={{ "--tab-swatch": accent }}
          onClick={() => void save({ accent })}>{accent === tab.accent ? "✓" : accent ? "" : "×"}</button>)}</div>
      {rename && <button type="button" disabled={saving} onClick={() => {
        setNote("");
        setMode("rename");
      }}>Rename conversation</button>}
      <button type="button" disabled={saving} onClick={() => {
        setText(tab.label ?? "");
        setNote("");
        setMode("label");
      }}>Label this tab only</button>
    </>}
    {note && <p role="alert">{note}</p>}
  </section>;
}

export function renderLabelControls({ view, title }: { view: ViewContext; title: string }) {
  const row = conversation(view.pane.target, view.app.rows);
  return <DesktopLabels key={view.tab.id} title={row?.label ?? title} tab={view.tab}
    edit={patch => editTab(view.bridge, view.tab, patch)}
    rename={row && renameable(row) ? value => renameConversation(view.app.clients, row, value, view) : undefined} />;
}
