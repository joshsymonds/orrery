import { useLayoutEffect, useRef, useState } from "preact/hooks";
import { plainEscape } from "../desktop/focus";
import type { FieldItem, FieldStripProps } from "./types";

function symbol(path: string, size: number) {
  return <svg aria-hidden="true" width={size} height={size} viewBox="0 0 24 24" fill="none"
    stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d={path}/></svg>;
}

function seal() {
  return <svg aria-hidden="true" width="27" height="27" viewBox="0 0 44 44">
    <rect x="1" y="2" width="42" height="40" rx="9" fill="var(--v-raised)" stroke="currentColor" stroke-width="2"/>
    <g transform="translate(6 6) scale(1.333)" fill="none" stroke="currentColor" stroke-width="2"
      stroke-linecap="round" stroke-linejoin="round">
      <path d="M5 4h14a2 2 0 0 1 2 2v10a2 2 0 0 1-2 2h-8l-5 3v-3H5a2 2 0 0 1-2-2V6a2 2 0 0 1 2-2ZM7 11h.1m3.2-2v4m3.3-6v8m3.3-5v2"/>
    </g>
  </svg>;
}

function status(item: FieldItem) {
  return [item.pinned && "Pinned", item.waiting && "Waiting for you", item.completed && "Completed",
    item.unread && "Unread activity"].filter(Boolean).join(" · ");
}

export function FieldStrip({tabs, project, onNew, display}: FieldStripProps) {
  const bar = useRef<HTMLElement>(null);
  const [menu, show] = useState<{id?: string; left: number}>();
  const item = tabs.items.find(item => item.id === menu?.id);
  const order = JSON.stringify(tabs.items.map(item => item.id));
  useLayoutEffect(() => {
    const flow = bar.current?.querySelector<HTMLElement>(".ft-flow");
    const active = flow?.querySelector<HTMLElement>('[data-selected="true"]');
    if (!flow || !active) return;
    const dx = active.offsetLeft - flow.scrollLeft;
    if (dx < 0) flow.scrollLeft += dx;
    else if (dx + active.offsetWidth > flow.clientWidth) flow.scrollLeft += dx + active.offsetWidth - flow.clientWidth;
  }, [tabs.selected,order]);
  useLayoutEffect(() => {
    if (!menu) return;
    const popup = bar.current?.querySelector<HTMLElement>('[role="menu"]');
    if (popup && bar.current) {
      const barRect = bar.current.getBoundingClientRect();
      popup.style.left = Math.max(0,Math.min(menu.left - barRect.left, barRect.width - popup.offsetWidth)) + "px";
      popup.querySelector<HTMLButtonElement>("button:enabled")?.focus();
    }
    const outside = (event: Event) => { if (!popup?.contains(event.target as Node)) show(undefined); };
    const escape = (event: KeyboardEvent) => {
      if (!plainEscape(event)) return;
      event.preventDefault();
      event.stopPropagation();
      show(undefined);
    };
    document.addEventListener("pointerdown",outside);
    window.addEventListener("keydown",escape,true);
    return () => {
      document.removeEventListener("pointerdown",outside);
      window.removeEventListener("keydown",escape,true);
    };
  }, [menu]);
  return <nav class="ft-bar" ref={bar} aria-label="Conversation tabs"
    onContextMenu={event => {
      event.preventDefault();
      const tab = (event.target as Element).closest<HTMLElement>("[data-field-tab]");
      show({id:tab?.dataset.fieldTab, left:event.clientX});
    }}>
    <button type="button" class="ft-field" aria-pressed={tabs.selected === null}
      title={project+" Field"} onClick={() => tabs.select(null)}>
      {symbol("M4 3h6v6H4zM14 3h6v6h-6zM4 15h6v6H4zM14 15h6v6h-6zM7 9v6m10-6v6M10 6h4",20)}Field
    </button>
    <div class="ft-flow">
      {tabs.items.map(tab => {
        const style = display?.(tab);
        const label = style?.label ?? tab.label;
        const project = style?.project ?? tab.project;
        const description = status(tab);
        return <div key={tab.id} class="ft-tab" data-field-tab={tab.id} data-selected={String(tab.id === tabs.selected)}
          style={{"--ft-tint":style?.tint ?? "var(--v-four)"}} title={[label,project,description].filter(Boolean).join(" · ")}
          onAuxClick={e => { if (e.button === 1) { e.preventDefault(); tabs.close(tab.id); } }}>
          <button type="button" class="ft-open" aria-pressed={tab.id === tabs.selected}
            aria-description={description || undefined} onClick={() => tabs.select(tab.id)}>
            <span class="ft-seal" aria-hidden="true">{style?.seal ?? seal()}
              {(tab.waiting || tab.completed || tab.unread) && <i data-waiting={tab.waiting || undefined}
                data-completed={tab.completed || undefined} data-unread={tab.unread || undefined}/>}
            </span>
            <span><b>{label}</b><small>{project}</small></span>
          </button>
          {tab.pinned ? <button type="button" class="ft-remove" aria-label={"Unpin "+label+" tab"}
            onClick={() => tabs.pin(tab.id)}>{symbol("M8 3h8l-1 7 4 5H5l4-5zM12 15v6",16)}</button> :
            <button type="button" class="ft-remove" aria-label={"Close "+label+" tab"} title="Close tab"
              onClick={() => tabs.close(tab.id)}>{symbol("M6 6l12 12M6 18 18 6",16)}</button>}
        </div>;
      })}
    </div>
    <button type="button" class="ft-new" title="New conversation" aria-label="New conversation"
      onClick={() => onNew()}>{symbol("M12 4v16M4 12h16",21)}<span>New conversation</span></button>
    {menu && <div role="menu" aria-label="Tab actions" onClick={() => show(undefined)}>
      {item?.kind === "reader" && <>
        <button type="button" role="menuitem" onClick={() => tabs.pin(item.id)}>{item.pinned ? "Unpin" : "Pin"} tab</button>
        {item.row && <button type="button" role="menuitem" onClick={() => tabs.open(item.row!,true,item.id)}>Duplicate tab</button>}
        {tabs.destinations.map((id,i) => <button type="button" role="menuitem" key={id}
          onClick={() => tabs.move?.(item.id,id)}>Move to other window {i+1}</button>)}
        {tabs.move && <button type="button" role="menuitem" onClick={() => tabs.move?.(item.id)}>Move to new window</button>}
      </>}
      <button type="button" role="menuitem" disabled={!tabs.canReopen} onClick={tabs.reopen}>Reopen closed tab</button>
      <button type="button" role="menuitem" onClick={tabs.newInbox}>New Inbox tab</button>
    </div>}
  </nav>;
}
