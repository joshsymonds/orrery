import type { JSX } from "preact";
import { useEffect, useId, useMemo, useRef, useState } from "preact/hooks";
import { start as startSession, newStartId, type Clients } from "./actions";
import type { HostEntry } from "./gen/vada/v1/vada_pb";
import { outcomeOf } from "./refusal";
import { harnesses } from "./harness";
import { Icon } from "./glyphs";

export type StarterSetup = { prompt: string; host: string; dir: string; harness: string; model: string };

// Field renders this form inside its own dialog and owns the draft and
// submission lifetime, including receipts that arrive after leaving that tab.
interface FieldForm {
  setup: StarterSetup & {selection?: [number, number]};
  select: (box: HTMLTextAreaElement) => void;
  edit: (patch: Partial<StarterSetup>) => void;
  picker: JSX.Element;
  status: JSX.Element;
  blocked: boolean;
  submit: () => void;
}

const solDaybreak = "gpt-6-sol+daybreak";

// Use the same ranking as Android. A stable sort keeps the host's order for ties.
function folderMatches(folders: string[], term: string): string[] {
  if (!term) return folders;
  const search = term.endsWith("/") && !term.startsWith("/") ? "/" + term : term;
  const matches = [];
  for (const path of folders) {
    const lower = path.toLowerCase();
    if (!lower.includes(search)) continue;
    const name = lower.slice(lower.lastIndexOf("/") + 1);
    const rank = name === term || lower === term ? 0 : name.startsWith(term) ? 1 : name.includes(term) ? 2 : 3;
    matches.push({ path, rank, depth: path.split("/").length - 1, length: name.length });
  }
  return matches.sort((a, b) => a.rank - b.rank || a.depth - b.depth || a.length - b.length)
    .map(match => match.path);
}

export function Starter({
  clients, hosts, defaultHost, folder, host, sheet, onStarted, onClose, field,
}: {
  clients: Clients;
  hosts: string[];
  defaultHost: string;
  folder?: string;
  host?: string;
  sheet: boolean;
} & ({ field: FieldForm; onStarted?: never; onClose?: never } |
  { field?: undefined; onStarted: (session: string) => void; onClose: () => void })): JSX.Element {
  const [local, setLocal] = useState<StarterSetup>({
    prompt: "", host: host ?? "", dir: folder ?? "", harness: "", model: "",
  });
  const { prompt, host: machine, dir: directory, harness, model } = field?.setup ?? local;
  const edit = field?.edit ?? ((patch: Partial<StarterSetup>) => setLocal(prev => ({ ...prev, ...patch })));
  const setDirectory = (dir: string) => edit({ dir });
  const [inventory, setInventory] = useState<HostEntry[]>([]);
  const [readFailed, setReadFailed] = useState(false);
  const [editing, setEditing] = useState(false);
  const [active, setActive] = useState(-1);
  const [startId] = useState(newStartId);
  const [starting, setStarting] = useState(false);
  const [startError, setStartError] = useState("");
  const input = useRef<HTMLInputElement>(null);
  const message = useRef<HTMLTextAreaElement>(null);
  const list = useId();

  useEffect(() => {
    (field || folder ? message : input).current?.focus();
    const range = field?.setup.selection;
    if (Array.isArray(range) && range.length === 2 && range.every(Number.isSafeInteger)) {
      message.current?.setSelectionRange(...range);
    }
    const cancel = new AbortController();
    setReadFailed(false);
    void clients.host.status({ includeFolders: true }, { signal: cancel.signal }).then(status => {
      if (!cancel.signal.aborted) setInventory(status.hosts);
    }, () => { if (!cancel.signal.aborted) setReadFailed(true); });
    return () => cancel.abort();
  }, [clients]);

  // An explicit project host stays selected even when offline. Never silently run its path elsewhere.
  // Empty means resolve on the server. The displayed default only scopes folder suggestions.
  const chosen = machine || defaultHost;
  const available = hosts.includes(chosen);
  const folders = (name: string) => inventory.find(entry => entry.name === name)?.folders ?? [];
  const query = directory.trim().toLowerCase();
  const options = useMemo(() => editing && available ? folderMatches(folders(chosen), query) : [],
    [editing, available, inventory, chosen, query]);
  const highlight = active < 0 && !directory.startsWith("/") ? 0 : active;
  const choose = (path: string) => {
    setDirectory(path);
    setEditing(false);
    message.current?.focus();
  };
  const canStart = available && prompt.trim() !== "" && directory.startsWith("/") && !starting && !field?.blocked;
  const submitting = useRef(false);
  const start = () => {
    if (!canStart || submitting.current) return;
    if (field) return field.submit();
    submitting.current = true;
    setStarting(true);
    setStartError("");
    void startSession(clients, directory, prompt, startId, machine, { harness, model: model.trim() }).then(
      onStarted,
      error => {
        submitting.current = false;
        setStarting(false);
        const result = outcomeOf(error);
        setStartError(result.outcome === "refused"
          ? `Could not start on ${chosen}. ${result.message} Check the directory or choose another machine and retry.`
          : "No start confirmation. Retry to check the same session.");
      },
    );
  };
  const onKey = (event: KeyboardEvent) => {
    if (event.key === "Escape" && !starting) onClose?.();
  };
  const body = (
    <>
      <div class="starter-place">
        <label class="form-row">
          <span class="t-label">Machine</span>
          <span class="field host-choice">
            <Icon name="host" />
            <select aria-label="Host" value={machine} disabled={starting}
              onChange={event => {
                const name = event.currentTarget.value;
                const next = name || defaultHost;
                const clear = next !== chosen && directory.startsWith("/") && !folders(next).includes(directory);
                edit({ host: name, dir: clear ? "" : directory });
                setActive(-1);
                input.current?.focus();
              }}>
              {!field && <option value="">Default · {defaultHost || "Unknown"}{defaultHost && !hosts.includes(defaultHost) && " (offline)"}</option>}
              {machine && !available && <option disabled value={machine}>{machine} (offline)</option>}
              {hosts.map(name => <option key={name} value={name}>{name}</option>)}
            </select>
            <Icon name="chevronDown" />
          </span>
          {!available && <span class="inote error" role="alert">
            {chosen ? `${chosen} is offline.` : "Machine list unavailable."} Wait for it to reconnect or choose another machine.
          </span>}
        </label>
        <div class="form-row">
          <span class="t-label">Directory</span>
          <div class="field">
            <Icon name="search" />
            <input ref={input} role="combobox" aria-label="Folder" aria-autocomplete="list"
              aria-expanded={options.length > 0} aria-controls={list}
              aria-activedescendant={options[highlight] ? list + "-" + highlight : undefined}
              value={directory} disabled={starting} autoComplete="off" spellcheck={false}
              placeholder="Search folders or enter an absolute path"
              onFocus={() => { setEditing(true); setActive(-1); }}
              onClick={() => setEditing(true)} onBlur={() => setEditing(false)}
              onInput={event => { setEditing(true); setDirectory(event.currentTarget.value); setActive(-1); }}
              onKeyDown={event => {
                if (event.isComposing || event.keyCode === 229 || event.defaultPrevented) return;
                if (options.length && (event.key === "ArrowDown" || event.key === "ArrowUp")) {
                  event.preventDefault();
                  const next = event.key === "ArrowDown" ? (highlight + 1) % options.length :
                    highlight <= 0 ? options.length - 1 : highlight - 1;
                  setActive(next);
                  document.getElementById(list + "-" + next)?.scrollIntoView?.({ block: "nearest" });
                } else if (event.key === "Escape" && options.length) {
                  event.stopPropagation();
                  setEditing(false);
                } else if (event.key === "Enter") {
                  event.preventDefault();
                  const path = options[active] ?? (directory.startsWith("/") ? directory : options[0]);
                  if (path) choose(path);
                }
              }} />
            {directory && <button class="starter-clear" type="button" disabled={starting} aria-label="Clear directory"
              onMouseDown={event => event.preventDefault()}
              onClick={() => { setDirectory(""); setEditing(true); setActive(-1); input.current?.focus(); }}>
              <Icon name="close" />
            </button>}
          </div>
          {options.length > 0 && (
            <div key={chosen + "/" + directory} id={list} class="starter-list" role="listbox" aria-label="Directories">
              {options.map((path, i) => (
                <button key={path} type="button" role="option" id={list + "-" + i} aria-selected={i === highlight} title={path} aria-label={path}
                  class={i === highlight ? "pick-row cur" : "pick-row"} tabIndex={-1}
                  onPointerMove={event => { if (event.pointerType === "mouse") setActive(i); }}
                  onMouseDown={event => event.preventDefault()} onClick={() => choose(path)}>
                  <Icon name="folder" />
                  <span class="folder-copy">
                    <strong>{path.slice(path.lastIndexOf("/") + 1) || "/"}</strong>
                    <span>{path.slice(0, path.lastIndexOf("/") + 1)}</span>
                  </span>
                  <svg class="return" viewBox="0 0 24 24" aria-hidden="true"><path d="M20 5v10H4m5-5-5 5 5 5" /></svg>
                </button>
              ))}
            </div>
          )}
          {editing && query && !options.length && !directory.startsWith("/") && !readFailed &&
            <span class="inote">Choose a directory or enter an absolute path.</span>}
          {readFailed && <span class="inote">Directory list unavailable. Enter a full path.</span>}
        </div>
        <label class="form-row">
          <span class="t-label">First prompt</span>
          <textarea class="field area" aria-label="Prompt" placeholder="What would you like to work on?" rows={3} ref={message} value={prompt}
            onSelect={event => field?.select(event.currentTarget)}
            onBlur={event => field?.select(event.currentTarget)}
            disabled={starting} onInput={event => edit({ prompt: event.currentTarget.value })}
            onKeyDown={event => {
              if (event.key === "Enter" && !event.isComposing && event.keyCode !== 229 &&
                  !event.defaultPrevented && !event.shiftKey) {
                event.preventDefault();
                start();
              }
            }} />
        </label>
        <div class="starter-engine">
          <label class="form-row">
            <span class="t-label">Harness</span>
            <span class="field">
              <select
                aria-label="Harness"
                disabled={starting}
                value={harness}
                onChange={(event) => {
                  const next = event.currentTarget.value;
                  if (field) edit({ harness: next });
                  else edit({ harness: next, model: next !== "codex" && model.trim() === solDaybreak ? "" : model });
                }}
              >
                <option value="">Default</option>
                {harnesses.map(({ id, name }) => <option key={id} value={id}>{name}</option>)}
              </select>
              <Icon name="chevronDown" />
            </span>
          </label>
          {field?.picker ?? <label class="form-row">
            <span class="t-label">Model (optional)</span>
            <span class="field">
              <input
                aria-label="Model"
                placeholder="Native model ID"
                autoCapitalize="none"
                spellcheck={false}
                disabled={starting}
                value={model}
                onInput={(event) => edit({ model: event.currentTarget.value })}
              />
            </span>
          </label>}
        </div>
        {!field && (!harness || harness === "codex") && (
          <button type="button" class="act" disabled={starting} aria-label="GPT-6 Sol + Daybreak"
            aria-pressed={harness === "codex" && model.trim() === solDaybreak}
            onClick={() => edit({ harness: "codex", model: solDaybreak })}>
            GPT-6 Sol + Daybreak
          </button>
        )}
      </div>
      {field?.status}
      <div class="foot">
        <span class="inote">Shift + Enter for a new line</span>
        <span class="end">
          {starting && <span class="inote">starting…</span>}
          <button type="button" class="act primary" disabled={!canStart} onClick={start}>Start the session</button>
        </span>
      </div>
      {startError && <p class="inote error" role="alert">{startError}</p>}
    </>
  );

  if (field) return body;
  return sheet ? (
    <div class="sheet-scrim">
      <section class="sheet" role="dialog" aria-label="Start a session" onKeyDown={onKey}>
        <div class="sheet-head">
          <b>Start a session</b>
          <button type="button" class="act" onClick={onClose} disabled={starting}>Close</button>
        </div>
        <div class="sheet-body">{body}</div>
      </section>
    </div>
  ) : (
    <div class="scrim starter-scrim">
      <section class="panel starter-panel" role="dialog" aria-label="Start a session" onKeyDown={onKey}>
        <div class="head">
          <h2 class="t-title">Start a session</h2>
          <button type="button" aria-label="Close" title="Close  esc" onClick={onClose} disabled={starting}>
            <svg class="icon" viewBox="0 0 16 16" aria-hidden="true">
              <path d="M4 4l8 8M12 4l-8 8" />
            </svg>
          </button>
        </div>
        <div class="panel-body">{body}</div>
      </section>
    </div>
  );
}
