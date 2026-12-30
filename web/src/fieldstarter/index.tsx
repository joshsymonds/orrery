import { useLayoutEffect, useState } from "preact/hooks";
import type { Clients } from "../actions";
import { Icon } from "../glyphs";
import { Starter } from "../starter";
import { modelChoices, type UseCatalog } from "./models";
import type { DraftEdit, FieldDraft, FieldStarts, Project } from "./starts";

export { useFieldStarts, type FieldStarts, type FieldStart } from "./starts";
export type { ModelGroup, UseCatalog } from "./models";

export interface FieldStarterProps {
  starts: FieldStarts;
  draftKey: string;
  clients: Clients;
  hosts: string[];
  sheet: boolean;
  useCatalog: UseCatalog;
  resolve: (host: string, dir: string, signal: AbortSignal) => Promise<Project>;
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
  const [target, setTarget] = useState<Project>();
  const [error, setError] = useState("");
  const [attempt, setAttempt] = useState(0);
  const original = host === origin.host && dir === origin.dir;
  // A response may arrive after changing the path, host, tab or availability.
  // Never send from a resolution callback. Only a fresh Start gesture submits.
  useLayoutEffect(() => {
    setError("");
    setTarget(undefined);
    if (original || !online || !dir.startsWith("/")) return;
    const check = new AbortController();
    void resolve(host, dir, check.signal).then(result => {
      if (!check.signal.aborted) setTarget(result);
    }, error => {
      if (!check.signal.aborted) setError((error instanceof Error && error.message) || "Could not check the project.");
    });
    return () => check.abort();
  }, [starts, host, dir, online, attempt]);
  const crossing = target && target.project !== draft.project;
  const switched = crossing && draft.acceptedProject === target.project;
  const placed = !switched && square && !off;
  const busy = pending && starts.busy(pending.id);
  const status = <>
    {starts.storageError && <div role="alert">{starts.storageError}</div>}
    {draft.error && <div role="alert">{draft.error}</div>}
    {pending && <div role="status">
      {busy ? "Starting" : "No confirmation for"} {pending.name} · {pending.host} {pending.dir}
      {pending.harness && ` · ${pending.harness}`}{pending.model && ` · ${pending.model}`}
      {pending.square ? ` · Square (${pending.square.x}, ${pending.square.y})` : " · Off the Field"}
      <div>“{pending.prompt}”</div>
      {draft.edited && " Edits are saved separately."}
      {!busy && <button type="button" onClick={() => starts.retry(draftKey)}>Retry original start</button>}
    </div>}
    {!original && online && dir.startsWith("/") && !target && !error && <div role="status">Checking project…</div>}
    {error && <div role="alert">
      {error} <button type="button" onClick={() => setAttempt(n => n + 1)}>Check again</button>
    </div>}
    {crossing && <div role="status">
      This checkout belongs to {target.name} ({host} · {dir}), outside {draft.name}.
      {!switched && <button type="button" onClick={() => edit({ acceptedProject: target.project })}>
        Use {target.name} off Field
      </button>}
      <button type="button" onClick={() => edit({ host: origin.host, dir: origin.dir })}>Restore original checkout</button>
    </div>}
  </>;
  return <div class={sheet ? "field-starter phone" : "field-starter"}>
    <section role="dialog" aria-label="Start a session" onKeyDown={event => {
      if (event.key === "Escape" && !event.isComposing && !event.defaultPrevented) {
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
        {!switched && <button type="button" onClick={() => square ? edit({ off: !off }) : onPick()}>
          {square ? off ? "Use this square" : "Keep off Field" : "Pick a square"}
        </button>}
      </div>
      <div class="start-body">
        <Starter clients={clients} hosts={hosts} defaultHost={host} sheet={sheet} field={{
          setup: draft, select: box => starts.select(draftKey, box),
          edit: patch => edit("harness" in patch ? { ...patch, native: false } : patch),
          picker: models.picker, status,
          blocked: !!pending || models.blocked || (!original && !target) || (!!crossing && !switched),
          submit: () => starts.submit(draftKey, draft, target ?? origin),
        }} />
      </div>
    </section>
  </div>;
}
