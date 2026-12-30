import type { ViewContext } from "./desktop/context";
import type { Pane } from "./desktop/contracts";

interface Saved {
  draft: string;
  pending?: string;
  anchor: Pane["anchor"];
  selection?: [number,number];
}

export interface FieldReading extends Pick<ViewContext,"onDraft"|"onReading"|"onDelivery"> {
  active: boolean;
  inputTime?: () => number | undefined;
  director?: boolean;
  pane: Pick<Pane,"id"|"anchor"|"draft"|"draftPromptId">;
  select(box: HTMLTextAreaElement): void;
  restore(box: HTMLTextAreaElement): void;
}

// One journal per principal, copy and durable session. Read before updating so
// a late receipt can settle its own send even after its Dock has unmounted.
export function fieldReading(scope: string, session: string, copy: string, active: boolean): FieldReading {
  const id = "vada.field.read." + JSON.stringify([scope,session,copy]);
  let memory: Saved = {draft:"",anchor:null};
  const read = () => {
    try {
      const data = JSON.parse(window.localStorage.getItem(id) ?? "null");
      if (typeof data?.draft === "string" && (!data.anchor || (typeof data.anchor.entry === "string" &&
          Number.isFinite(data.anchor.offset)))) memory = data;
    } catch { /* Keep in memory if storage becomes inaccessible. */ }
    return memory;
  };
  const update = (edit: (value: Saved) => void) => {
    const value = read();
    edit(value);
    try { window.localStorage.setItem(id,JSON.stringify(value)); } catch { /* The current reader still works. */ }
  };
  const {draft,anchor} = read();
  return {
    active, pane:{id,draft,anchor},
    onDraft(text) {
      update(value => { value.draft = text; delete value.pending; delete value.selection; });
    },
    onReading(next) { update(value => { value.anchor = next; }); },
    onDelivery(event, sent) {
      update(value => {
        if (event.phase === "sending") value.pending = event.promptId;
        if (value.pending !== event.promptId) return;
        if (event.phase === "accepted" && value.draft === sent) {
          value.draft = "";
          delete value.selection;
        }
        if (event.phase === "accepted" || event.phase === "failed") delete value.pending;
      });
    },
    select(box) {
      update(value => {
        if (value.draft === box.value) value.selection = [box.selectionStart, box.selectionEnd];
      });
    },
    restore(box) {
      const selection = read().selection;
      if (Array.isArray(selection) && selection.length === 2 && selection.every(Number.isSafeInteger)) box.setSelectionRange(...selection);
    },
  };
}
