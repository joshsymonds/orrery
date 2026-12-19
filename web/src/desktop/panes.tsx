import type { ComponentChildren } from "preact";
import { useLayoutEffect, useRef, useState } from "preact/hooks";
import { orreryProject, parseRoute, type MagnumRoute } from "../magnum/route";
import type { DesktopSession, ViewContext } from "./context";
import { appId, validEvent, version, type Pane, type Tab, type Workspace } from "./contracts";
import { defaultBackground, paneTint, saveBackground, saveTint, showBackground, validTint } from "./appearance";
import { closePane, destination, sidePane } from "./providers";

export function sources(session?: DesktopSession, alpha = false): Pane["source"][] {
  const available: Pane["source"][] = ["solid"];
  if (session && alpha) available.push("desktop");
  if (session?.magnum?.field) available.push("field");
  return available;
}

export interface PaneProps {
  session: DesktopSession;
  alpha: boolean;
  tab: Tab;
  pane: Pane;
  retained: ComponentChildren;
  change: (edit: (current: Tab) => Tab) => void;
}

function TintControl({tint, change}: {tint: string; change: (color: string) => void}) {
  const [draft, setDraft] = useState<string>();
  const [base] = useState(() => window.getComputedStyle(document.documentElement).getPropertyValue("--o-palette-base").trim());
  return <div class="dt-tint-control">
    <label>Tint<input type="color" aria-label="Tint color" value={tint || base}
      onInput={e => change(e.currentTarget.value)} /></label>
    <input type="text" aria-label="Tint hex" spellcheck={false} maxLength={7} value={draft ?? (tint || base)}
      onInput={e => {
        const value = e.currentTarget.value;
        setDraft(value);
        const color = value.startsWith("#") ? value : "#" + value;
        if (validTint(color)) change(color.toLowerCase());
      }} onBlur={() => setDraft(undefined)} />
    <button title="Reset tint to Catppuccin Mocha" onClick={() => change("")}>Mocha</button>
  </div>;
}

export function renderSurface(props: PaneProps) {
  return <Surface key={props.pane.id} {...props} />;
}

function Surface({session, alpha, tab, pane, retained, change}: PaneProps) {
  const [tint, setTint] = useState(() => paneTint(pane.id));
  const [message, setMessage] = useState("");
  function changeTint(color: string) {
    setTint(color);
    setMessage(saveTint(pane.id, color) ? "" : "Tint could not be saved");
  }
  const providers = session.magnum ?? {};
  const route = pane.target.kind === "magnum" ? parseRoute(pane.target.route) : null;
  const fieldRoute: MagnumRoute = { project: route?.project ?? orreryProject, layout: { kind: "field" } };
  const choices = sources(session, alpha);
  const source = choices.includes(pane.source) ? pane.source : "solid";
  const paired = tab.panes.length === 2;
  const side = tab.panes[0].id === pane.id ? "left" : "right";
  const exposed = !paired && providers.field && (route?.layout.kind === "conv" ||
    (route?.layout.kind === "pane" && !route.layout.opened.whole));
  const provider = route && destination(route, providers);
  const fieldOnly = route?.layout.kind === "field";
  function update(patch: Partial<Pick<Pane, "anchor" | "source" | "opacity">>) {
    setMessage("");
    change(current => ({ ...current, panes: current.panes.map(p => p.id === pane.id ? { ...p, ...patch } : p) }));
  }
  return (
    <section class="desktop-surface" data-source={source} data-surface={pane.id}
      data-exposed={exposed ? route?.layout.kind : undefined}
      style={paired ? { flex: side === "left" ? tab.divider : 1 - tab.divider } : undefined}>
      {exposed && <div class="desktop-field">{providers.field?.(fieldRoute, pane)}</div>}
      <div class="desktop-panel">
        {!fieldOnly && source === "field" &&
          <div class="desktop-field" inert aria-hidden="true" style={{ pointerEvents: "none" }}>
            {providers.field?.(fieldRoute, pane)}
          </div>}
        <div class="desktop-tint" style={{ backgroundColor:tint, opacity: source === "solid" ? 1 : pane.opacity }} />
        {!fieldOnly && route && <button class="dt-pane-options" aria-label="Pane settings" onClick={() => showBackground(pane.id)}>⋯</button>}
        {!fieldOnly && <div class="desktop-options" id={"background-" + pane.id} popover="auto" role="dialog" aria-label="Background settings">
          <div class="dt-options-title">Background<button aria-label="Dismiss background" onClick={e => e.currentTarget.closest<HTMLElement>("[popover]")?.hidePopover()}>×</button></div>
          {choices.length > 1 && <select aria-label="Pane background" value={source}
            onChange={e => {
              const selected = choices.find(choice => choice === e.currentTarget.value);
              if (selected) update({ source: selected });
            }}>
            {choices.map(choice => <option key={choice} value={choice}>{choice[0].toUpperCase() + choice.slice(1)}</option>)}
          </select>}
          <TintControl tint={tint} change={changeTint}/>
          {source !== "solid" && <label>Opacity<input type="range" aria-label="Background opacity" min="0" max="100"
            value={Math.round(pane.opacity * 100)} onInput={e => update({ opacity: Number(e.currentTarget.value) / 100 })} />
            <output>{Math.round(pane.opacity * 100)}%</output></label>}
          <button onClick={() => {
            const {tint, ...background} = defaultBackground();
            update(background);
            changeTint(tint);
          }}>Use default</button>
          <button onClick={() => setMessage(saveBackground(pane, tint) ? "Saved for new tabs" : "Unable to save the default")}>
            Set as default for new tabs
          </button>
          {message && <small role="status">{message}</small>}
          {paired && side === "left" && <label>Split<input type="range" aria-label="Pane divider" min="1" max="99"
            value={Math.round(tab.divider * 100)} onInput={e => {
              const divider = Number(e.currentTarget.value) / 100;
              change(current => ({ ...current, divider }));
            }} /></label>}
          {paired && <button type="button" aria-label="Close pane" onClick={() => change(current => closePane(current, pane.id))}>Close pane</button>}
        </div>}
        <div class="desktop-content" onScroll={e => {
          if (route && e.target === e.currentTarget) update({ anchor: { entry: "magnum", offset: e.currentTarget.scrollTop } });
        }} ref={node => {
          if (node && route && node.dataset.restored !== pane.id) {
            node.dataset.restored = pane.id;
            if (pane.anchor?.entry === "magnum") node.scrollTop = pane.anchor.offset;
          }
        }}>
          {route ? provider?.(route, sidePane(route, pane, side === "left")) ?? <p>View unavailable</p> : retained}
        </div>
      </div>
    </section>
  );
}

// A workspace may be writing a draft or moving this tab concurrently.
// Reapply just the gesture to the newest acknowledged snapshot on conflict.
interface ContentProps {
  view: ViewContext;
  retained: ComponentChildren;
}

function ConnectedPane({ view, retained }: ContentProps) {
  const { bridge, tab, pane } = view;
  const [alpha, setAlpha] = useState(false);
  const [error, report] = useState("");
  const latest = useRef<Workspace>();
  const pending = useRef(Promise.resolve());
  const envelope = () => ({ ...bridge.scope, version, appId, request: crypto.randomUUID() } as const);
  useLayoutEffect(() => {
    let mounted = true;
    const unsubscribe = bridge.subscribe(event => {
      if (validEvent(event, bridge.scope) && event.kind === "snapshot" &&
          (!latest.current || event.state.revision >= latest.current.revision)) latest.current = event.state;
    });
    pending.current = bridge.invoke({ ...envelope(), kind: "hello", requested: ["alpha", "state"] })
      .then(reply => {
        if (!mounted) return;
        if (!validEvent(reply, bridge.scope) || reply.kind !== "welcome") throw Error("No capabilities");
        setAlpha(reply.capabilities.includes("alpha"));
      }).catch(() => { if (mounted) report("Pane settings unavailable"); });
    return () => {
      mounted = false;
      unsubscribe();
    };
  }, [bridge]);

  const change: PaneProps["change"] = view.editHome ?? (edit => {
    pending.current = pending.current.then(async () => {
      for (;;) {
        const state = latest.current;
        const own = state?.windows.find(w => w.id === bridge.scope.window);
        if (!state || !own) throw Error("Missing workspace");
        const current = own.tabs.find(t => t.id === tab.id);
        if (!current?.panes.some(p => p.id === pane.id)) return;
        const next = { ...own, tabs: own.tabs.map(t => t === current ? edit(t) : t) };
        const reply = await bridge.invoke({ ...envelope(), kind: "update", revision: state.revision, next });
        if (!validEvent(reply, bridge.scope)) throw Error("Invalid response");
        if (reply.kind === "ok") {
          report("");
          return;
        }
        if (reply.kind !== "conflict" || latest.current?.revision === state.revision) throw Error("Update refused");
      }
    }).catch(() => report("Could not save pane settings. Try again."));
  });
  return <>
    {error && <div role="alert">{error}</div>}
    {renderSurface({ session: view, pane, tab, retained, alpha, change })}
  </>;
}

export function renderPaneContent(props: ContentProps) {
  return <ConnectedPane {...props} />;
}
