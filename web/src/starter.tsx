import type { JSX } from "preact";
import { useEffect, useId, useRef, useState } from "preact/hooks";
import { start as startSession, newStartId, type Clients } from "./actions";
import type { HostEntry } from "./gen/orrery/v1/orrery_pb";
import { harnesses } from "./harness";
import { Icon } from "./glyphs";

export function Starter({
  clients, hosts, folder, host, sheet, onStarted, onClose,
}: {
  clients: Clients;
  hosts: string[];
  folder?: string;
  host?: string;
  sheet: boolean;
  onStarted: (session: string, host: string, folder: string) => void;
  onClose: () => void;
}): JSX.Element {
  const [prompt, setPrompt] = useState("");
  const [machine, setMachine] = useState(host || hosts[0] || "");
  const [directory, setDirectory] = useState(folder ?? "");
  const [inventory, setInventory] = useState<HostEntry[]>([]);
  const [readFailed, setReadFailed] = useState(false);
  const [editing, setEditing] = useState(false);
  const [active, setActive] = useState(-1);
  const [harness, setHarness] = useState("");
  const [model, setModel] = useState("");
  const [startId] = useState(newStartId);
  const [starting, setStarting] = useState(false);
  const [startError, setStartError] = useState("");
  const input = useRef<HTMLInputElement>(null);
  const message = useRef<HTMLTextAreaElement>(null);
  const list = useId();

  useEffect(() => {
    (folder ? message : input).current?.focus();
    const cancel = new AbortController();
    setReadFailed(false);
    void clients.host.status({ includeFolders: true }, { signal: cancel.signal }).then(status => {
      if (!cancel.signal.aborted) setInventory(status.hosts);
    }, () => { if (!cancel.signal.aborted) setReadFailed(true); });
    return () => cancel.abort();
  }, [clients]);

  // An explicit project host stays selected even when offline. Never silently run its path elsewhere.
  const machines = hosts;
  const chosen = machine || machines[0] || "";
  const available = machines.includes(chosen);
  const folders = (name: string) => inventory.find(entry => entry.name === name)?.folders ?? [];
  const query = directory.trim().toLowerCase();
  const prefix = (path: string) => path.slice(path.lastIndexOf("/") + 1).toLowerCase().startsWith(query);
  const options = editing && available ? folders(chosen).filter(path => path.toLowerCase().includes(query))
    .sort((a, b) => Number(prefix(b)) - Number(prefix(a))) : [];
  const highlight = active < 0 && !directory.startsWith("/") ? 0 : active;
  const choose = (path: string) => {
    setDirectory(path);
    setEditing(false);
    message.current?.focus();
  };
  const canStart = available && prompt.trim() !== "" && directory.startsWith("/") && !starting;
  const submitting = useRef(false);
  const start = () => {
    if (!canStart || submitting.current) return;
    submitting.current = true;
    setStarting(true);
    setStartError("");
    void startSession(clients, directory, prompt, startId, chosen, { harness, model: model.trim() }).then(
      session => onStarted(session, chosen, directory),
      () => {
        submitting.current = false;
        setStarting(false);
        setStartError("The session did not start.");
      },
    );
  };
  const onKey = (event: KeyboardEvent) => {
    if (event.key === "Escape" && !starting) onClose();
  };
  const body = (
    <>
      <div class="starter-place">
        <label class="form-row">
          <span class="t-label">Machine</span>
          <span class="field host-choice">
            <Icon name="host" />
            <select aria-label="Host" value={chosen} disabled={starting}
              onChange={event => {
                const name = event.currentTarget.value;
                if (directory.startsWith("/") && !folders(name).includes(directory)) setDirectory("");
                setMachine(name);
                setActive(-1);
                input.current?.focus();
              }}>
              {!available && <option disabled value={chosen}>{chosen ? chosen + " (offline)" : "No live machines"}</option>}
              {machines.map(name => <option key={name} value={name}>{name}</option>)}
            </select>
            <Icon name="chevronDown" />
          </span>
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
                if (event.isComposing) return;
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
            <div id={list} class="starter-list" role="listbox" aria-label="Directories">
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
            disabled={starting} onInput={event => setPrompt(event.currentTarget.value)}
            onKeyDown={event => {
              if (event.key === "Enter" && !event.isComposing && !event.shiftKey) {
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
                onChange={(event) => setHarness(event.currentTarget.value)}
              >
                <option value="">Director default</option>
                {harnesses.map(({ id, name }) => <option key={id} value={id}>{name}</option>)}
              </select>
              <Icon name="chevronDown" />
            </span>
          </label>
          <label class="form-row">
            <span class="t-label">Model (optional)</span>
            <span class="field">
              <input
                aria-label="Model"
                placeholder="Native model ID"
                autoCapitalize="none"
                spellcheck={false}
                disabled={starting}
                value={model}
                onInput={(event) => setModel(event.currentTarget.value)}
              />
            </span>
          </label>
        </div>
      </div>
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
