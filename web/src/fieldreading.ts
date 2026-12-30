import type { ComponentChildren } from "preact";
import type { ViewContext } from "./desktop/context";
import type { Pane } from "./desktop/contracts";

type Range = [number, number, HTMLTextAreaElement["selectionDirection"]];
interface Saved {
  draft: string;
  observed?: string;
  pending?: string;
  selection?: Range;
}

export interface FieldReading extends Pick<ViewContext, "onReading" | "onDelivery"> {
  active: boolean;
  header?: (goal: ComponentChildren) => ComponentChildren;
  director?: boolean;
  tabLocal: boolean;
  inputTime?: () => number | undefined;
  pane: Pick<Pane, "id" | "anchor" | "draft" | "draftPromptId">;
  readonly saved: boolean;
  readonly pending?: string;
  onDraft(text: string, observed?: string, box?: HTMLTextAreaElement): void;
  select(box: HTMLTextAreaElement): void;
  restore(box: HTMLTextAreaElement): void;
}

function range(box: HTMLTextAreaElement): Range {
  return [box.selectionStart, box.selectionEnd, box.selectionDirection];
}

// A retained Dock, a replacement Dock and a late receipt share the same
// current draft, even when quota prevents it from reaching storage.
interface Journal {
  value: Saved;
  saved: boolean;
  anchor: Pane["anchor"];
  frame?: number;
}
const journals = new WeakMap<Window, Map<string, Journal>>();

function load(storage: Storage | undefined, key: string) {
  try {
    return JSON.parse(storage?.getItem(key) ?? "null");
  } catch {
    return null;
  }
}

export function fieldReading(scope: string, session: string, copy: string, active: boolean, desktop = false): FieldReading {
  const id = (desktop ? "vada.field.read." : "vada.field.tab.") + JSON.stringify([scope, session, copy]);
  const anchorKey = id + ".anchor";
  let storage: Storage | undefined;
  try {
    storage = desktop ? window.localStorage : window.sessionStorage;
  } catch { /* Storage can be disabled. */ }
  let copies = journals.get(window);
  if (!copies) {
    copies = new Map();
    journals.set(window, copies);
  }
  let current = copies.get(id);
  // Native tabs move between windows. On return, reread any changes made
  // there, except for local writes that could not be persisted.
  if (!current || (desktop && current.saved && current.frame === undefined)) {
    const data = load(storage, id);
    const anchor = load(storage, anchorKey);
    current ??= {value:{draft:""}, saved:!!storage, anchor:null};
    current.value = typeof data?.draft === "string" ? data : { draft: "" };
    current.anchor = typeof anchor?.entry === "string" && Number.isFinite(anchor.offset) ? anchor : null;
    copies.set(id, current);
  }
  const journal = current;
  const save = (value: Saved) => {
    journal.value = value;
    try {
      storage?.setItem(id, JSON.stringify(value));
      journal.saved = !!storage;
    } catch {
      journal.saved = false;
      // A reload must not resurrect an older draft or retry identity.
      try { storage?.removeItem(id); } catch { /* Storage is inaccessible. */ }
    }
  };
  // Scroll events can arrive several times per frame. Keep the latest
  // offset immediately available and flush it separately from draft text.
  const flush = () => {
    window.removeEventListener("pagehide", flush);
    if (journal.frame !== undefined) window.cancelAnimationFrame(journal.frame);
    journal.frame = undefined;
    try {
      storage?.setItem(anchorKey, JSON.stringify(journal.anchor));
    } catch { /* Keep the current offset for this window. */ }
  };
  const { draft, observed } = journal.value;
  return {
    active, tabLocal: !desktop,
    pane: { id, draft, draftPromptId: observed, anchor: journal.anchor },
    get saved() { return journal.saved; },
    get pending() { return journal.value.pending; },
    onDraft(text, reference, box) {
      // Acceptance can already have cleared the journal before Dock clears the box.
      if (!text && !journal.value.draft && !journal.value.pending) return;
      save({ draft: text, observed: reference, selection: box && range(box) });
    },
    onReading(next) {
      journal.anchor = next;
      if (journal.frame !== undefined) return;
      journal.frame = window.requestAnimationFrame(flush);
      window.addEventListener("pagehide", flush);
    },
    onDelivery(event, sent) {
      if (desktop && journal.saved && event.phase !== "sending") {
        const latest = load(storage,id);
        if (typeof latest?.draft !== "string") return;
        journal.value = latest;
      }
      const value = journal.value;
      if (event.phase === "sending") save({ ...value, pending: event.promptId });
      else if (value.pending === event.promptId && event.phase !== "unknown") {
        save(event.phase === "accepted" && value.draft === sent ? { draft: "" } : { ...value, pending: undefined });
      }
    },
    select(box) {
      const value = journal.value;
      if (value.draft !== box.value) return;
      const selection = range(box);
      if (selection.some((part, i) => part !== value.selection?.[i])) save({ ...value, selection });
    },
    restore(box) {
      const { selection } = journal.value;
      if (Array.isArray(selection) && Number.isSafeInteger(selection[0]) && Number.isSafeInteger(selection[1])) {
        box.setSelectionRange(selection[0], selection[1], selection[2]);
      }
    },
  };
}
