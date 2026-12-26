// ScheduleForm makes a schedule, or edits one. The timing goes to the server as typed, and what it refuses is said with
// everything typed still there. While an answer to a new schedule is missing, the form holds what was sent and offers only
// to send the same again, under the same id, so it is saved once whichever of the two landed.

import { Code } from "@connectrpc/connect";
import type { JSX } from "preact";
import { useLayoutEffect, useRef, useState } from "preact/hooks";

import { nothingChanged, runWrite } from "./accountswrite";
import { newStartId } from "./actions";
import type { Schedule } from "./gen/orrery/v1/schedules_pb";
import { Icon } from "./glyphs";
import { engineLabel, harnesses } from "./harness";
import type { HostChoice } from "./hostreach";
import { type ScheduleClient, timingWords } from "./schedules";

// ScheduleTarget is what the form is for: a new schedule in a project, inheriting from the conversation creator names when
// it names one, or the schedule it edits. unseen says that it is made from a conversation whose harness and model Orrery
// cannot see.
export type ScheduleTarget =
  | { project: { host: string; dir: string }; name: string; creator: string; host: string; engine: string; unseen?: boolean }
  | { schedule: Schedule };

export interface ScheduleFormProps {
  client: ScheduleClient;
  target: ScheduleTarget;
  // Every configured host. One that is offline now can still be chosen, since the run is for later.
  hosts: HostChoice[];
  sheet: boolean;
  onSaved: (schedule: Schedule) => void;
  onClose: () => void;
}

type Kind = "keep" | "after" | "at" | "cron";

const pageZone = () => new Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC";

export function ScheduleForm({ client, target, hosts, sheet, onSaved, onClose }: ScheduleFormProps): JSX.Element {
  const edited = "schedule" in target ? target.schedule : null;
  const chosen = edited?.overrides;
  const [title, setTitle] = useState(edited?.title ?? "");
  const [prompt, setPrompt] = useState(edited?.prompt ?? "");
  const [kind, setKind] = useState<Kind>(edited === null ? "after" : "keep");
  const [after, setAfter] = useState("");
  const [at, setAt] = useState("");
  const [cron, setCron] = useState(edited?.timing?.cron ?? "");
  const [timeZone, setTimeZone] = useState(edited?.timing?.timeZone || pageZone());
  const [host, setHost] = useState(chosen?.host ?? "");
  const [dir, setDir] = useState(chosen?.dir ?? "");
  const [harness, setHarness] = useState(chosen?.harness ?? "");
  const [model, setModel] = useState(chosen?.model ?? "");
  const [saving, setSaving] = useState(false);
  const [unanswered, setUnanswered] = useState(false);
  const [error, setError] = useState("");
  const [id] = useState(newStartId);
  // The version an edit is made against. A refusal reads it again, so a second Save knows what it changes.
  const version = useRef(edited?.version ?? 0n);
  const first = useRef<HTMLInputElement>(null);
  // Focus moves as the form is drawn. Later, it would take what is already being typed in another field.
  useLayoutEffect(() => first.current?.focus(), []);

  const typed = { after: after.trim(), at: at.trim(), cron: cron.trim() };
  const timed = kind === "keep" || typed[kind] !== "";
  const ready = title.trim() !== "" && prompt.trim() !== "" && timed && !saving;
  const held = saving || (unanswered && edited === null);

  const send = async (): Promise<{ schedule?: Schedule }> => {
    const timing = kind === "keep" ? undefined : { [kind]: typed[kind], timeZone: timeZone.trim() };
    const overrides = { host, dir: dir.trim(), harness, model: model.trim() };
    if (edited === null) {
      const { project, creator } = target as Extract<ScheduleTarget, { creator: string }>;
      const set = Object.fromEntries(Object.entries(overrides).filter(([, value]) => value !== ""));
      return client.create({ id, project, creator, title: title.trim(), prompt, timing, overrides: set });
    }
    // An edit sends only what it changes, so what an agent changed meanwhile stands.
    const changed = Object.fromEntries(
      Object.entries(overrides).filter(([key, value]) => value !== (chosen?.[key as keyof typeof overrides] ?? "")),
    );
    return client.update({
      id: edited.id,
      version: version.current,
      ...(title.trim() !== edited.title && { title: title.trim() }),
      ...(prompt !== edited.prompt && { prompt }),
      timing,
      ...(Object.keys(changed).length > 0 && { overrides: changed }),
    });
  };
  const save = async () => {
    if (!ready) return;
    setSaving(true);
    setError("");
    const outcome = await runWrite(send);
    if (outcome.kind === "done" && outcome.answer.schedule !== undefined) {
      onSaved(outcome.answer.schedule);
      return;
    }
    // Only a conflict answer, a refusal with FailedPrecondition, takes the version the schedule has now: the form then says it
    // changed and the next Save sends that version. Any other outcome keeps the version it was opened at, so a retry that
    // would overwrite a change made meanwhile is refused with the conflict instead.
    if (edited !== null && outcome.kind === "refused" && outcome.code === Code.FailedPrecondition) {
      await client.get({ id: edited.id }).then(({ schedule }) => { version.current = schedule?.version ?? version.current; }, () => undefined);
    }
    setSaving(false);
    setUnanswered(outcome.kind !== "refused");
    setError(outcome.kind === "refused"
      ? `${outcome.reason}. ${nothingChanged}`
      : `No answer came, so this may or may not be saved. ${edited === null ? "Try again: it is saved once." : "Saving again is safe."}`);
  };

  const inherited = edited?.inherited;
  const from = "schedule" in target
    ? { host: inherited?.host ?? "", engine: engineLabel(inherited ?? {}) }
    : target;
  // A schedule made on the project's page has no conversation to inherit from: it takes the project's host and the defaults.
  const usually = ("schedule" in target ? target.schedule.creator : target.creator) === "" ? "Default" : "Inherited";
  const usual = (value: string) => (value === "" ? usually : `${usually}: ${value}`);
  // What a creator that a schedule ran elsewhere passes on is its own folder, not the project's.
  const passed = inherited?.dir ?? "";
  const ownDir = passed === "" || passed === edited?.project?.dir ? "The project's own path" : `${usually}: ${passed}`;
  const heading = "schedule" in target ? "Edit schedule" : `Schedule work in ${target.name}`;
  const onKey = (event: KeyboardEvent) => {
    if (event.key === "Escape" && !saving) {
      event.stopPropagation();
      onClose();
    }
  };
  const select = (label: string, value: string, set: (value: string) => void, options: JSX.Element) => (
    <label class="form-row">
      <span class="t-label">{label}</span>
      <span class="field">
        <select aria-label={label} value={value} disabled={held} onChange={(event) => set(event.currentTarget.value)}>{options}</select>
        <Icon name="chevronDown" />
      </span>
    </label>
  );
  const input = (label: string, value: string, set: (value: string) => void, props: JSX.InputHTMLAttributes<HTMLInputElement> = {}) => (
    <label class="form-row">
      <span class="t-label">{label}</span>
      <span class="field">
        <input aria-label={label} value={value} disabled={held} autoComplete="off" {...props} onInput={(event) => set(event.currentTarget.value)} />
      </span>
    </label>
  );
  const plain = { spellcheck: false, autoCapitalize: "none" as const };
  const body = (
    <form class="job-form" onSubmit={(event) => { event.preventDefault(); void save(); }}>
      <div class="starter-place">
        {input("Title", title, setTitle, { ref: first, maxLength: 120 })}
        <label class="form-row">
          <span class="t-label">Prompt</span>
          <textarea class="field area" aria-label="Prompt" rows={5} value={prompt} disabled={held}
            placeholder="Everything the new conversation needs to know" onInput={(event) => setPrompt(event.currentTarget.value)} />
          <span class="inote">Each run is a new conversation that sees only this prompt.</span>
        </label>
        <div class="starter-engine">
          {select("When", kind, (value) => setKind(value as Kind), (
            <>
              {edited !== null && <option value="keep">Keep: {timingWords(edited)}</option>}
              <option value="after">Once, after a while</option>
              <option value="at">Once, at a date and time</option>
              <option value="cron">Repeatedly (cron)</option>
            </>
          ))}
          {kind === "after" && input("From now", after, setAfter, { ...plain, placeholder: "10d, 2w, 90m or 1d12h" })}
          {kind === "at" && input("Date and time", at, (value) => setAt(value.replace("T", " ")), { type: "datetime-local", value: at.replace(" ", "T") })}
          {kind === "cron" && input("Cron expression", cron, setCron, { ...plain, placeholder: "0 9 * * 1" })}
          {kind !== "keep" && input("Time zone", timeZone, setTimeZone, plain)}
        </div>
        <div class="starter-engine">
          {select("Host", host, setHost, (
            <>
              <option value="">{usual(from.host)}</option>
              {host !== "" && !hosts.some(({ name }) => name === host) && <option value={host}>{host} (not listed)</option>}
              {hosts.map(({ name, offline }) => <option key={name} value={name}>{offline ? `${name} (offline)` : name}</option>)}
            </>
          ))}
          {input("Directory", dir, setDir, { ...plain, placeholder: ownDir })}
          {select("Harness", harness, setHarness, (
            <>
              <option value="">{usually}</option>
              {harnesses.map((item) => <option key={item.id} value={item.id}>{item.name}</option>)}
            </>
          ))}
          {input("Model", model, setModel, { ...plain, placeholder: usual(from.engine) })}
        </div>
        {"unseen" in target && target.unseen && (
          <span class="inote">Orrery cannot see which harness and model a tmux conversation runs. Choose them here, or its runs use the defaults.</span>
        )}
      </div>
      {error !== "" && <p class="inote error" role="alert">{error}</p>}
      <div class="foot">
        <span class="end">
          {saving && <span class="inote">saving…</span>}
          <button type="button" class="act" disabled={saving} onClick={onClose}>Close</button>
          <button type="submit" class="act primary" disabled={!ready}>
            {unanswered ? "Try again" : edited === null ? "Schedule it" : "Save"}
          </button>
        </span>
      </div>
    </form>
  );
  return sheet ? (
    <div class="sheet-scrim">
      <section class="sheet" role="dialog" aria-label={heading} onKeyDown={onKey}>
        <div class="sheet-head"><b>{heading}</b></div>
        <div class="sheet-body">{body}</div>
      </section>
    </div>
  ) : (
    <div class="scrim starter-scrim">
      <section class="panel starter-panel" role="dialog" aria-label={heading} onKeyDown={onKey}>
        <div class="head"><h2 class="t-title">{heading}</h2></div>
        <div class="panel-body">{body}</div>
      </section>
    </div>
  );
}
