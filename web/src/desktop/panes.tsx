import type { ComponentChildren } from "preact";
import { useRef, useState } from "preact/hooks";
import type { Pane, Tab } from "./contracts";
import { defaultBackground, paneTint, saveBackground, saveTint, validTint } from "./appearance";

function sources(alpha: boolean): Pane["source"][] {
  return alpha ? ["solid", "desktop"] : ["solid"];
}

export function closePane(tab: Tab, id: string): Tab {
  const survivor = tab.panes.find(p => p.id !== id);
  if (tab.panes.length !== 2 || !survivor || !tab.panes.some(p => p.id === id)) return tab;
  return { ...tab, panes: [survivor], selectedPane: survivor.id };
}

export interface PaneProps {
  alpha: boolean;
  tab: Tab;
  pane: Pane;
  retained: ComponentChildren;
  change: (edit: (current: Tab) => Tab) => void;
}

function TintControl({tint, change}: {tint: string; change: (color: string) => void}) {
  const [draft, setDraft] = useState<string>();
  const [base] = useState(() => window.getComputedStyle(document.documentElement).getPropertyValue("--vada-palette-base").trim());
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
    <button title="Reset tint to Vada" onClick={() => change("")}>Vada</button>
  </div>;
}

export function renderSurface(props: PaneProps) {
  return <Surface key={props.pane.id} {...props} />;
}

function Surface({alpha, tab, pane, retained, change}: PaneProps) {
  const [tint, setTint] = useState(() => paneTint(pane.id));
  const currentTint = useRef(tint);
  const [message, setMessage] = useState("");
  function changeTint(color: string) {
    currentTint.current = color;
    setTint(color);
    setMessage(saveTint(pane.id, color) ? "" : "Tint could not be saved");
  }
  function saveDefault() {
    // Read the pane in the same queue as its edits. The rendered snapshot
    // can still precede the last source or opacity gesture.
    const color = currentTint.current;
    change(tab => {
      const latest = tab.panes.find(p => p.id === pane.id);
      setMessage(latest && saveBackground(latest,color) ? "Saved for new tabs" : "Unable to save the default");
      return tab;
    });
  }
  const choices = sources(alpha);
  const source = choices.includes(pane.source) ? pane.source : "solid";
  const paired = tab.panes.length === 2;
  const side = tab.panes[0].id === pane.id ? "left" : "right";
  function update(patch: Partial<Pick<Pane, "source" | "opacity">>) {
    setMessage("");
    change(current => ({ ...current, panes: current.panes.map(p => p.id === pane.id ? { ...p, ...patch } : p) }));
  }
  return (
    <section class="desktop-surface" data-source={source} data-surface={pane.id}
      style={paired ? { flex: side === "left" ? tab.divider : 1 - tab.divider } : undefined}>
      <div class="desktop-panel">
        <div class="desktop-tint" style={{ backgroundColor:tint, opacity: source === "solid" ? 1 : pane.opacity }} />
        <div class="desktop-options" id={"background-" + pane.id} popover="auto" role="dialog" aria-label="Background settings">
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
          <button onClick={saveDefault}>
            Set as default for new tabs
          </button>
          {message && <small role="status">{message}</small>}
          {paired && side === "left" && <label>Split<input type="range" aria-label="Pane divider" min="1" max="99"
            value={Math.round(tab.divider * 100)} onInput={e => {
              const divider = Number(e.currentTarget.value) / 100;
              change(current => ({ ...current, divider }));
            }} /></label>}
          {paired && <button type="button" aria-label="Close pane" onClick={() => change(current => closePane(current, pane.id))}>Close pane</button>}
        </div>
        <div class="desktop-content">{retained}</div>
      </div>
    </section>
  );
}
