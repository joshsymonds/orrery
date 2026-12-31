import { useLayoutEffect, useRef, useState } from "preact/hooks";
import type { Clients } from "../actions";
import { overlayOpen, plainEscape } from "../desktop/focus";
import { Icon } from "../glyphs";
import { Starter } from "../starter";
import { modelChoices, type UseCatalog } from "./models";
import { canRetry, type Destination, type DraftEdit, type FieldDraft, type FieldStarts, type Project } from "./starts";

export { useFieldStarts, type FieldStarts, type FieldStart } from "./starts";
export type { ModelGroup, UseCatalog } from "./models";

export interface FieldStarterProps {
  starts: FieldStarts;
  draftKey: string;
  clients: Clients;
  hosts: string[];
  sheet: boolean;
  useCatalog: UseCatalog;
  // A result without both admission fields leaves Start disabled.
  resolve: (host: string, dir: string, signal: AbortSignal) => Promise<Project & { dir?: string; repositoryId?: string }>;
  onPick: () => void;
  onClose: () => void;
}

export function FieldStarter(props: FieldStarterProps) {
  const draft = props.starts.get(props.draftKey);
  return draft ? <Form key={props.draftKey} {...props} draft={draft} /> : null;
}

function Form({
  starts, draftKey, clients, hosts, sheet, useCatalog, resolve, onPick, onClose, draft,
}: FieldStarterProps & { draft: FieldDraft }) {
  const { host, dir, origin, pending, square, off } = draft;
  const online = hosts.includes(host);
  const catalog = useCatalog(clients, online ? host : "");
  const edit = (patch: DraftEdit) => starts.edit(draftKey, patch);
  const models = modelChoices(catalog, draft, edit);
  const dialog = useRef<HTMLElement>(null);
  useLayoutEffect(() => {
    const section = dialog.current!;
    const resize = new ResizeObserver(() => {
      // A visual keyboard can open after autofocus, without a new focus event.
      const focused = document.activeElement;
      if (focused && section.contains(focused)) focused.scrollIntoView({ block: "nearest" });
    });
    resize.observe(section);
    return () => resize.disconnect();
  }, []);
  const [target, setTarget] = useState<Destination>();
  const [error, setError] = useState("");
  const [attempt, setAttempt] = useState(0);
  const original = host === origin.host && dir === origin.dir;
  async function check(signal: AbortSignal) {
    try {
      const { project, name, dir: canonical, repositoryId } = await resolve(host, dir, signal);
      if (!project || !repositoryId || !canonical?.startsWith("/")) throw new Error("Project identity unavailable.");
      if (signal.aborted) return;
      const result = { project, name, dir: canonical, repositoryId };
      setTarget(result);
      return result;
    } catch (error) {
      if (signal.aborted) return;
      setTarget(undefined);
      setError((error instanceof Error && error.message) || "Could not check the project.");
    }
  }
  // A saved path, including the original checkout, can now belong to another repository.
  useLayoutEffect(() => {
    setError("");
    setTarget(undefined);
    if (!online || !dir.startsWith("/")) return;
    const lookup = new AbortController();
    void check(lookup.signal);
    return () => lookup.abort();
  }, [starts, host, dir, online, attempt]);

  const validation = useRef<AbortController>();
  const [checking, setChecking] = useState(false);
  useLayoutEffect(() => {
    setChecking(false);
    return () => {
      validation.current?.abort();
      validation.current = undefined;
    };
  }, [draft, online, models.blocked]);
  async function submit() {
    if (!target || validation.current) return;
    const request = new AbortController();
    validation.current = request;
    setChecking(true);
    const fresh = await check(request.signal);
    if (request.signal.aborted) return;
    validation.current = undefined;
    setChecking(false);
    // Only a deliberate Start can send, and only to the displayed destination.
    if (fresh && fresh.project === target.project && fresh.dir === target.dir &&
        fresh.repositoryId === target.repositoryId) starts.submit(draftKey, draft, fresh);
  }
  // New without a current checkout has no project to leave. Pin its first
  // resolved repository so a remap still requires an explicit decision.
  useLayoutEffect(() => {
    if (target && !draft.project && !draft.acceptedProject && !pending) edit({acceptedProject:target.project});
  }, [target, draft, pending]);
  const crossing = target && target.project !== draft.project;
  const switched = crossing && draft.acceptedProject === target.project;
  const placed = !switched && square && !off;
  const busy = pending && starts.busy(pending.id);
  const storageError = starts.storageError(draftKey);
  const status = <>
    {storageError && <div role="alert">{storageError}</div>}
    {draft.error && <div role="alert">{draft.error}</div>}
    {pending && <div role="status">
      {busy ? "Starting" : "No confirmation for"} {pending.name} · {pending.host} {pending.dir}
      {pending.harness && ` · ${pending.harness}`}{pending.model && ` · ${pending.model}`}
      {pending.square ? ` · Square (${pending.square.x}, ${pending.square.y})` : " · Off the Field"}
      <div>“{pending.prompt}”</div>
      {draft.edited && !storageError && " Edits are saved separately."}
      {!busy && (canRetry(pending)
        ? <button type="button" disabled={!starts.reachable(pending.host)}
            onClick={() => starts.retry(draftKey)}>Retry original start</button>
        : " Waiting for session list confirmation. This older start cannot be retried safely.")}
    </div>}
    {online && dir.startsWith("/") && (!target || checking) && !error && <div role="status">Checking project…</div>}
    {target && target.dir !== dir && <div role="status">Resolved directory on {host} · {target.dir}</div>}
    {error && <div role="alert">
      {error} <button type="button" onClick={() => setAttempt(n => n + 1)}>Check again</button>
    </div>}
    {crossing && (draft.project || !switched) && <div role="status">
      This checkout belongs to {target.name} ({host} · {dir}), outside {draft.name}.
      {!switched && <button type="button" onClick={() => edit({ acceptedProject: target.project })}>
        Use {target.name} off Field
      </button>}
      {!original && <button type="button" onClick={() => edit({ host: origin.host, dir: origin.dir })}>
        Restore original checkout
      </button>}
    </div>}
  </>;
  return <div class={sheet ? "field-starter phone" : "field-starter"}>
    <section ref={dialog} role="dialog" aria-label="Start a session" onKeyDown={event => {
      if (plainEscape(event) && !overlayOpen(".field-starter > section")) {
        event.preventDefault();
        event.stopPropagation();
        onClose();
      }
    }}>
      <div class="start-head">
        <h2>Start a session</h2>
        <button type="button" aria-label="Close" onClick={onClose}>{sheet ? "Close" : <Icon name="close" />}</button>
      </div>
      <div class="start-location">
        {placed ? <span class="start-square" /> : <svg class="icon" viewBox="0 0 24 24" aria-hidden="true">
          <path stroke-width="2" d="M5 4h14a2 2 0 0 1 2 2v10a2 2 0 0 1-2 2H9l-5 4v-4a2 2 0 0 1-1-2V6a2 2 0 0 1 2-2ZM7 9h10m-10 4h6" />
        </svg>}
        <span><b>{switched ? target.name : draft.name}</b>{placed ? "On this square" : "Off the Field"}</span>
        {!!draft.project && !switched && <button type="button" onClick={() => square ? edit({ off: !off }) : onPick()}>
          {square ? off ? "Use this square" : "Keep off Field" : "Pick a square"}
        </button>}
      </div>
      <div class="start-body">
        <Starter clients={clients} hosts={hosts} defaultHost={host} sheet={sheet} field={{
          setup: draft, select: box => starts.select(draftKey, box),
          edit,
          picker: models.picker, status,
          blocked: !!pending || models.blocked || checking || !target || (!!crossing && !switched),
          submit,
        }} />
      </div>
    </section>
  </div>;
}
