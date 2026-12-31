import { useLayoutEffect, useMemo, useRef, useState } from "preact/hooks";
import { newStartId, start, type Clients } from "../actions";
import { outcomeOf } from "../refusal";
import type { StarterSetup as Setup } from "../starter";

export type Square = { x: number; y: number };
export type Project = { project: string; name: string };
export type Destination = Project & { dir: string; repositoryId: string };
export type Checkout = Project & { host: string; dir: string };
export type DraftEdit = Partial<Setup & { native: boolean; square: Square; off: boolean; acceptedProject: string }>;

export type FieldStart = Project & Setup & {
  id: string; key: string; square?: Square;
  // Older saved starts can still be confirmed by id, but lack admission details.
  expectedRepositoryId?: string; exactModel?: boolean;
};
export function canRetry(start: FieldStart) {
  // Older starts could route a typed ID through registry aliases on Default.
  return !!start.expectedRepositoryId && start.dir.startsWith("/") &&
    (start.model ? !!start.harness && start.exactModel === true : start.exactModel === false);
}
interface NativeStarts {
  reachable(host: string): boolean;
  record(starts: FieldStart[]): Set<string>;
}
export type Confirmed = (original: FieldStart, edited: boolean) => void;
export type FieldDraft = Project & Setup & {
  origin: Checkout;
  square?: Square;
  off: boolean;
  native: boolean;
  acceptedProject?: string;
  selection?: [number,number];
  pending?: FieldStart;
  handoff?: boolean;
  edited?: boolean;
  error?: string;
};

// Keep the submitted snapshot until either Control.Start or the authorized session
// list confirms its exact id. Never reconstruct it from the visible tab or form.
export class FieldStarts {
  private drafts = new Map<string, FieldDraft>();
  private sending = new Set<string>();
  private readonly prefix: string;
  private active = true;
  private unsaved = new Set<string>();
  private storage?: Storage;

  constructor(
    private clients: Clients, scope: string, private confirmed: Confirmed, private changed: () => void,
    storage?: Storage | null, private native?: () => NativeStarts,
  ) {
    this.prefix = "vada.field.starts.v2." + JSON.stringify(scope) + ".";
    try {
      if (storage === null) return;
      const store = storage ?? window.localStorage;
      const drafts = new Map<string, FieldDraft>();
      const legacy = "vada.field.starts.v1." + scope;
      const saved = store.getItem(legacy);
      if (saved !== null) {
        for (const [key, draft] of JSON.parse(saved)) {
          if (typeof key !== "string" || !validDraft(key, draft)) throw new Error("Invalid draft");
          drafts.set(key, draft);
        }
      }
      for (let i = 0; i < store.length; i++) {
        const item = store.key(i);
        if (!item?.startsWith(this.prefix)) continue;
        const key = item.slice(this.prefix.length);
        const draft = JSON.parse(store.getItem(item)!);
        if (!validDraft(key, draft)) throw new Error("Invalid draft");
        drafts.set(key, draft);
      }
      // Never remove an older pending receipt until its replacement is durable.
      if (saved !== null) {
        for (const [key, draft] of drafts) store.setItem(this.prefix + key, JSON.stringify(draft));
        store.removeItem(legacy);
      }
      this.drafts = drafts;
      this.storage = store;
    } catch {
      // Leave unreadable data intact, including any pending start identities.
    }
  }

  adopt(scope: string, confirmed: Set<string>) {
    if (!this.storage) return false;
    // Reuse validation and v1 migration. A failed copy must leave the original
    // intact, including proof that a submitted Start needs only local handoff.
    const source = new FieldStarts(this.clients,scope,() => {},() => {},this.storage);
    if (!source.storage) return false;
    let complete = true;
    for (const [key,draft] of source.entries()) {
      if (draft.pending && confirmed.has(draft.pending.id)) draft.handoff = true;
      const existing = this.get(key);
      if (existing && JSON.stringify(existing) !== JSON.stringify(draft)) {
        complete = false;
        continue;
      }
      try {
        this.storage.setItem(this.prefix + key,JSON.stringify(draft));
        this.storage.removeItem(source.prefix + key);
      } catch {
        complete = false;
        continue;
      }
      if (!existing) {
        this.drafts.set(key,draft);
        this.changed();
      }
    }
    return complete;
  }

  storageError(key: string) {
    if (!this.storage) return "Could not load saved starts. Check browser storage and reload before starting.";
    return this.unsaved.has(key) ? "Could not save this draft. Check browser storage before starting." : "";
  }

  private save(key: string): boolean {
    if (this.storage) {
      try {
        const draft = this.get(key);
        if (draft) this.storage.setItem(this.prefix + key, JSON.stringify(draft));
        else this.storage.removeItem(this.prefix + key);
        this.unsaved.delete(key);
      } catch {
        this.unsaved.add(key);
      }
    }
    this.changed();
    return !this.storageError(key);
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
    this.save(key);
    return draft;
  }

  bindSquare(key: string, target: Checkout) {
    const draft = this.get(key);
    if (!draft?.square || draft.project || draft.pending || draft.acceptedProject) return;
    // Pin a square from an empty Field to its first resolved repository.
    // Later repository changes still require an explicit off-Field decision.
    this.drafts.set(key, { ...draft, project: target.project, name: target.name, origin: target });
    this.save(key);
  }

  dismiss(key: string) {
    const draft = this.get(key);
    if (!draft || draft.pending || draft.prompt || draft.model || draft.harness || draft.native ||
        draft.dir !== draft.origin.dir || draft.host !== draft.origin.host || draft.acceptedProject) return;
    this.drafts.delete(key);
    this.save(key);
  }

  edit(key: string, patch: DraftEdit) {
    const draft = this.get(key);
    if (!draft) return;
    const next = { ...draft, ...patch, edited: !!draft.pending, error: undefined };
    if (next.host !== draft.host || next.dir !== draft.dir) next.acceptedProject = undefined;
    this.drafts.set(key, next);
    this.save(key);
  }

  select(key: string, box: HTMLTextAreaElement) {
    const draft = this.get(key);
    if (!draft || draft.prompt !== box.value ||
        (draft.selection?.[0] === box.selectionStart && draft.selection[1] === box.selectionEnd)) return;
    // Selecting text is not an edit to the submitted question.
    draft.selection = [box.selectionStart,box.selectionEnd];
    this.save(key);
  }

  place(key: string, square: Square) {
    this.edit(key, { square, off: false });
  }

  busy(id: string) {
    return this.sending.has(id);
  }

  submit(key: string, draft: FieldDraft, destination: Destination) {
    if (!this.active || draft.pending || draft !== this.get(key)) return;
    const { host, prompt, harness, project, off, square } = draft;
    const model = draft.model.trim();
    if (draft.native && !model) return;
    if (!this.reachable(host)) return;
    if (destination.project !== project && destination.project !== draft.acceptedProject) return;
    const pending: FieldStart = {
      key, id: newStartId(), project: destination.project, name: destination.name,
      host, dir: destination.dir, expectedRepositoryId: destination.repositoryId,
      prompt, harness, model, exactModel: !!model,
      square: project === destination.project && !off && square ? { ...square } : undefined,
    };
    if (!canRetry(pending)) return;
    this.drafts.set(key, { ...draft, pending, edited: false, error: undefined });
    // The only way to recover a lost reply after reload is this exact snapshot.
    if (!this.save(key)) {
      this.drafts.set(key, draft);
      return;
    }
    this.retry(key);
  }

  reachable(host: string) {
    return this.native?.().reachable(host) ?? true;
  }

  retry(key: string) {
    const draft = this.get(key);
    const original = draft?.pending;
    if (original && draft.handoff) return this.finish([original]);
    if (!this.active || !original || !canRetry(original) || this.busy(original.id)) return;
    const { id, host, dir, prompt, harness, model, expectedRepositoryId, exactModel } = original;
    if (!this.reachable(host)) return;
    const overrides = { harness, model, expectedRepositoryId, exactModel };
    this.sending.add(id);
    this.changed();
    void start(this.clients, dir, prompt, id, host, overrides).then(reply => {
      this.sending.delete(id);
      if (reply === id) this.finish([original]);
      else this.failed(original, new Error("Unexpected start id"));
    }, error => {
      this.sending.delete(id);
      this.failed(original, error);
    });
  }

  private failed(original: FieldStart, error: unknown) {
    const draft = this.get(original.key);
    if (!this.active || draft?.pending !== original || draft.handoff) return;
    const result = outcomeOf(error);
    if (result.outcome === "refused") {
      this.drafts.set(original.key, {
        ...draft, pending: undefined, edited: false,
        error: `Could not start on ${original.host}. ${result.message}`,
      });
      this.save(original.key);
    } else {
      // A network error or an unexpected id cannot release this id for edits.
      this.changed();
    }
  }

  reconcile(sessionIds: Iterable<string>) {
    const ids = new Set(sessionIds);
    const matched: FieldStart[] = [];
    for (const { pending, handoff } of this.drafts.values()) {
      if (pending && (handoff || ids.has(pending.id))) matched.push(pending);
    }
    if (matched.length) this.finish(matched);
  }

  private finish(originals: FieldStart[]) {
    if (!this.active) return;
    const current = originals.filter(start => this.get(start.key)?.pending === start);
    if (!current.length) return;
    const saved = this.native?.().record(current);
    for (const original of current) {
      const draft = this.get(original.key)!;
      if (saved && !saved.has(original.id)) {
        // Retain the submitted snapshot even if writing this flag also fails.
        // A retry in this window only repeats the local handoff.
        if (!draft.handoff) {
          draft.handoff = true;
          draft.error = "Session started. Could not save it on this device. Retry to save without resending.";
          this.save(original.key);
        }
        continue;
      }
      if (draft.edited) this.drafts.set(original.key, {
        ...draft, pending: undefined, handoff: undefined, error: undefined, edited: false,
      });
      else this.drafts.delete(original.key);
      this.save(original.key);
      this.confirmed(original, !!draft.edited);
    }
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
export function useFieldStarts(clients: Clients, scope: string, onConfirmed: Confirmed,
  storage?: Storage | null, native?: NativeStarts): FieldStarts {
  const policy = useRef(native);
  policy.current = native;
  const callback = useRef(onConfirmed);
  callback.current = onConfirmed;
  const [, redraw] = useState(0);
  const starts = useMemo(() => new FieldStarts(clients, scope,
    (original, edited) => callback.current(original, edited), () => redraw(n => n + 1), storage,
    native && (() => policy.current!)), [clients, scope, storage, !!native]);
  useLayoutEffect(() => starts.attach(), [starts]);
  return starts;
}
