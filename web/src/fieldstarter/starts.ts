import { useLayoutEffect, useMemo, useRef, useState } from "preact/hooks";
import { newStartId, start, type Clients } from "../actions";
import { outcomeOf } from "../refusal";
import type { StarterSetup as Setup } from "../starter";

export type Square = { x: number; y: number };
export type Project = { project: string; name: string };
export type Checkout = Project & { host: string; dir: string };
export type DraftEdit = Partial<Setup & { native: boolean; square: Square; off: boolean; acceptedProject: string }>;

export type FieldStart = Project & Setup & { id: string; key: string; square?: Square };
export type Confirmed = (original: FieldStart, edited: boolean) => void;
export type FieldDraft = Project & Setup & {
  origin: Checkout;
  square?: Square;
  off: boolean;
  native: boolean;
  acceptedProject?: string;
  selection?: [number,number];
  pending?: FieldStart;
  edited?: boolean;
  error?: string;
};

// Keep the submitted snapshot until either Control.Start or the authorized session
// list confirms its exact id. Never reconstruct it from the visible tab or form.
export class FieldStarts {
  private drafts = new Map<string, FieldDraft>();
  private sending = new Set<string>();
  private readonly storageKey: string;
  private active = true;
  private writable = true;
  storageError = "";

  constructor(
    private clients: Clients, scope: string, private confirmed: Confirmed, private changed: () => void,
  ) {
    this.storageKey = "vada.field.starts.v1." + scope;
    try {
      const saved = window.localStorage.getItem(this.storageKey);
      if (saved) {
        const entries: [string, FieldDraft][] = JSON.parse(saved);
        for (const [key, draft] of entries) {
          if (typeof key !== "string" || !validDraft(key, draft)) throw new Error("Invalid draft");
        }
        this.drafts = new Map(entries);
      }
    } catch {
      this.writable = false;
      this.storageError = "Could not load saved starts. Check browser storage and reload before starting.";
    }
  }

  private save(): boolean {
    if (this.writable) {
      try {
        window.localStorage.setItem(this.storageKey, JSON.stringify([...this.drafts]));
        this.storageError = "";
      } catch {
        this.storageError = "Could not save this draft. Check browser storage before starting.";
      }
    }
    this.changed();
    return !this.storageError;
  }

  get(key: string) {
    return this.drafts.get(key);
  }

  entries() {
    return this.drafts.entries();
  }

  open(key: string, origin: Checkout, square?: Square) {
    const existing = this.get(key);
    if (existing) return existing;
    const draft: FieldDraft = {
      project: origin.project, name: origin.name, host: origin.host, dir: origin.dir, origin: { ...origin },
      prompt: "", harness: "", model: "", native: false, square, off: !square,
    };
    this.drafts.set(key, draft);
    this.save();
    return draft;
  }

  edit(key: string, patch: DraftEdit) {
    const draft = this.get(key);
    if (!draft) return;
    const next = { ...draft, ...patch, edited: !!draft.pending, error: undefined };
    if (next.host !== draft.host || next.dir !== draft.dir) next.acceptedProject = undefined;
    this.drafts.set(key, next);
    this.save();
  }

  select(key: string, box: HTMLTextAreaElement) {
    const draft = this.get(key);
    if (!draft || draft.prompt !== box.value ||
        (draft.selection?.[0] === box.selectionStart && draft.selection[1] === box.selectionEnd)) return;
    // Selecting text is not an edit to the submitted question.
    draft.selection = [box.selectionStart,box.selectionEnd];
    this.save();
  }

  place(key: string, square: Square) {
    this.edit(key, { square, off: false });
  }

  busy(id: string) {
    return this.sending.has(id);
  }

  submit(key: string, draft: FieldDraft, destination: Project) {
    if (draft.pending || draft !== this.get(key)) return;
    const { host, dir, prompt, harness, model, project, off, square } = draft;
    if (destination.project !== project && destination.project !== draft.acceptedProject) return;
    const pending: FieldStart = {
      key, id: newStartId(), project: destination.project, name: destination.name,
      host, dir, prompt, harness, model: model.trim(),
      square: project === destination.project && !off && square ? { ...square } : undefined,
    };
    this.drafts.set(key, { ...draft, pending, edited: false, error: undefined });
    // The only way to recover a lost reply after reload is this exact snapshot.
    if (!this.save()) {
      this.drafts.set(key, draft);
      return;
    }
    this.retry(key);
  }

  retry(key: string) {
    const original = this.get(key)?.pending;
    if (!original || this.busy(original.id)) return;
    const { id, host, dir, prompt, harness, model } = original;
    this.sending.add(id);
    this.changed();
    void start(this.clients, dir, prompt, id, host, { harness, model }).then(reply => {
      this.sending.delete(id);
      if (reply === id) this.finish(original);
      else this.failed(original, new Error("Unexpected start id"));
    }, error => {
      this.sending.delete(id);
      this.failed(original, error);
    });
  }

  private failed(original: FieldStart, error: unknown) {
    const draft = this.get(original.key);
    if (!this.active || draft?.pending !== original) return;
    const result = outcomeOf(error);
    if (result.outcome === "refused") {
      this.drafts.set(original.key, {
        ...draft, pending: undefined, edited: false,
        error: `Could not start on ${original.host}. ${result.message}`,
      });
      this.save();
    } else {
      // A network error or an unexpected id cannot release this id for edits.
      this.changed();
    }
  }

  reconcile(sessionIds: Iterable<string>) {
    const ids = new Set(sessionIds);
    for (const { pending } of this.drafts.values()) {
      if (pending && ids.has(pending.id)) this.finish(pending);
    }
  }

  private finish(original: FieldStart) {
    const draft = this.get(original.key);
    if (!this.active || draft?.pending !== original) return;
    if (draft.edited) this.drafts.set(original.key, { ...draft, pending: undefined, edited: false });
    else this.drafts.delete(original.key);
    this.save();
    this.confirmed(original, !!draft.edited);
  }

  attach() {
    this.active = true;
    return () => { this.active = false; };
  }
}

function validDraft(key: string, draft: FieldDraft) {
  const strings = (...values: unknown[]) => values.every(value => typeof value === "string");
  const setup = (v: Project & Setup) => strings(v.project, v.name, v.host, v.dir, v.prompt, v.harness, v.model);
  const square = (v?: Square) => !v || (Number.isSafeInteger(v.x) && Number.isSafeInteger(v.y));
  const { origin, pending } = draft;
  return setup(draft) && square(draft.square) && strings(origin.project, origin.name, origin.host, origin.dir)
    && typeof draft.native === "boolean" && typeof draft.off === "boolean"
    && (!pending || (pending.key === key && /^[a-f0-9]{32}$/.test(pending.id) && setup(pending) && square(pending.square)));
}

// Mount once above the tab switch. Scope must include the principal, server and
// workspace window. A remount loads pending attempts without sending anything.
export function useFieldStarts(clients: Clients, scope: string, onConfirmed: Confirmed): FieldStarts {
  const callback = useRef(onConfirmed);
  callback.current = onConfirmed;
  const [, redraw] = useState(0);
  const starts = useMemo(() => new FieldStarts(clients, scope,
    (original, edited) => callback.current(original, edited), () => redraw(n => n + 1)), [clients, scope]);
  useLayoutEffect(() => starts.attach(), [starts]);
  return starts;
}
