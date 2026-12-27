// Scheduled draws a project's scheduled work on its page: a line per schedule with its next run, which unfolds to the
// saved prompt, the timing, where and with what it runs, the conversations it started and what the owner can do with it.
// Completed and cancelled schedules stand behind a line of their own, as a project's ended conversations do.

import type { JSX } from "preact";
import { useEffect, useRef, useState } from "preact/hooks";

import { couldNotTell, nothingChanged, runWrite } from "./accountswrite";
import { newStartId } from "./actions";
import type { Schedule, ScheduleRun } from "./gen/orrery/v1/schedules_pb";
import { Icon, type IconName, StateGlyph, stateWord } from "./glyphs";
import { engineLabel } from "./harness";
import { pending, type ScheduleBook, type ScheduleClient, timeIn, timingWords, untilWords } from "./schedules";

export interface ScheduledProps {
  client: ScheduleClient;
  schedules: { pending: Schedule[]; finished: Schedule[] };
  book: Pick<ScheduleBook, "failed" | "take" | "reload">;
  now: number;
  // The id of the schedule drawn unfolded, or empty.
  open: string;
  onToggle: (id: string) => void;
  onEdit: (schedule: Schedule) => void;
  // onOpenRun is what opens the conversation a run started, or undefined while no list of the page holds it.
  onOpenRun: (run: ScheduleRun) => (() => void) | undefined;
}

export function Scheduled(props: ScheduledProps): JSX.Element | null {
  const { schedules, book, open } = props;
  const [unfolded, setUnfolded] = useState(false);
  const shown = unfolded || schedules.finished.some(({ id }) => id === open);
  const lines = (list: Schedule[]) => (
    <div class="pconvs">
      {list.map((schedule) => <Line key={schedule.id} schedule={schedule} {...props} />)}
    </div>
  );
  if (schedules.pending.length + schedules.finished.length === 0 && !book.failed) return null;
  return (
    <section aria-label="Scheduled">
      <div class="sec">
        <span class="name">Scheduled</span>
        <span class="n">{schedules.pending.length}</span>
      </div>
      {book.failed && <p class="inote error" role="alert">Scheduled work could not be read. Trying again.</p>}
      {lines(schedules.pending)}
      {schedules.finished.length > 0 && (
        <button type="button" class="fold-line" aria-expanded={shown} onClick={() => setUnfolded(!shown)}>
          <Icon name={shown ? "chevronDown" : "chevronRight"} />
          <span>{schedules.finished.length} finished</span>
        </button>
      )}
      {shown && lines(schedules.finished)}
    </section>
  );
}

function Line({ schedule, now, open, onToggle, ...rest }: ScheduledProps & { schedule: Schedule }): JSX.Element {
  const { id, title, status, problem } = schedule;
  const expanded = open === id;
  return (
    <div class="pconv job" data-schedule={id}>
      <button type="button" class="pc-row" aria-expanded={expanded} onClick={() => onToggle(id)}>
        <Icon name={problem !== "" ? "warn" : status === "paused" ? "pause" : "clock"} mark={problem === "" ? undefined : "bad"} />
        <span class="t">{title}</span>
        {expanded ? <span class="said" /> : <span class={problem === "" ? "said" : "said bad"}>{problem || timingWords(schedule)}</span>}
        <span class="end">
          <span class="id">{status === "scheduled" ? untilWords(Number(schedule.nextRun), now) : status}</span>
          <Icon name={expanded ? "chevronDown" : "chevronRight"} />
        </span>
      </button>
      {expanded && <Detail schedule={schedule} {...rest} />}
    </div>
  );
}

// pendingStarts holds, by schedule, the id of a Run now press that no answer has settled, so the next press of it starts no
// second conversation. It lives beyond the line, which is drawn only while unfolded.
const pendingStarts = new Map<string, string>();

// merged holds the runs already read and takes what a read answers in their place, newest first. A read never drops a run
// that an earlier read brought, so a run a later page or list read does not name is kept.
function merged(held: readonly ScheduleRun[], read: readonly ScheduleRun[]): ScheduleRun[] {
  const numbers = new Set(read.map(({ number }) => number));
  return [...read, ...held.filter(({ number }) => !numbers.has(number))].sort((a, b) => (a.number < b.number ? 1 : a.number > b.number ? -1 : 0));
}

function Detail({ schedule, client, book, onEdit, onOpenRun }: Omit<ScheduledProps, "now" | "open" | "onToggle"> & { schedule: Schedule }): JSX.Element {
  const { id, status, effective, overrides } = schedule;
  const [busy, setBusy] = useState(false);
  const [sure, setSure] = useState(false);
  const [note, setNote] = useState("");
  const [older, setOlder] = useState<ScheduleRun[]>([]);
  const [reading, setReading] = useState(false);
  // The read of an earlier page in flight, if any. A second press while it is in flight starts no second read.
  const paging = useRef<AbortController | null>(null);

  // Refresh every visible page, including older runs that are still working.
  const visible = useRef(older);
  visible.current = older;
  useEffect(() => {
    if (schedule.runCount === 0n) return;
    const cancel = new AbortController();
    const through = visible.current.at(-1)?.number;
    const refresh = async () => {
      let before = 0n;
      while (!cancel.signal.aborted) {
        const { runs } = await client.get({ id, runsBefore: before }, { signal: cancel.signal });
        if (cancel.signal.aborted || runs.length === 0) return;
        setOlder((previous) => merged(previous, runs));
        const last = runs.at(-1)!.number;
        if (through === undefined || last <= through || (before !== 0n && last >= before)) return;
        before = last;
      }
    };
    void refresh().catch(() => { if (!cancel.signal.aborted) setNote("The earlier runs could not be read."); });
    return () => cancel.abort();
  }, [client, id, schedule]);
  useEffect(() => () => {
    paging.current?.abort();
    paging.current = null;
  }, []);
  const latest = schedule.latestRun;
  const runs = latest === undefined ? older : [latest, ...older.filter((run) => run.number !== latest.number)];
  const oldest = runs.at(-1)?.number ?? 0n;

  const write = async (call: () => Promise<{ schedule?: Schedule }>): Promise<boolean> => {
    setBusy(true);
    setNote("");
    const outcome = await runWrite(call);
    setBusy(false);
    setSure(false);
    if (outcome.kind === "done") {
      book.take(outcome.answer.schedule);
    } else {
      setNote(outcome.kind === "refused" ? `${outcome.reason}. ${nothingChanged}` : couldNotTell);
      book.reload();
    }
    return outcome.kind !== "unknown";
  };
  const runNow = async () => {
    const session = pendingStarts.get(id) ?? newStartId();
    pendingStarts.set(id, session);
    if (await write(() => client.runNow({ id, session }))) pendingStarts.delete(id);
  };
  const readOlder = () => {
    if (paging.current !== null) return;
    const cancel = new AbortController();
    paging.current = cancel;
    setReading(true);
    void client.get({ id, runsBefore: oldest }, { signal: cancel.signal }).then(
      (answer) => { if (!cancel.signal.aborted) setOlder((previous) => merged(previous, answer.runs)); },
      () => { if (!cancel.signal.aborted) setNote("The earlier runs could not be read."); },
    ).finally(() => {
      if (paging.current === cancel) {
        paging.current = null;
        setReading(false);
      }
    });
  };
  const button = (label: string, icon: IconName, run: () => void) => (
    <button type="button" class="btn" disabled={busy} onClick={run}>
      <Icon name={icon} />
      {label}
    </button>
  );
  const origin = (overridden: string | undefined) => (overridden ? "chosen for this schedule" : schedule.creator ? "inherited" : "default");
  const live = pending(schedule);
  return (
    <div class="job-body">
      {schedule.problem !== "" && (
        <p class="inote error" role="alert">
          <Icon name="warn" />
          <span>
            {schedule.problem.replace(/\.?$/, ".")}{" "}
            {schedule.problemSince > 0n && `Held up since ${timeIn(schedule.problemSince, schedule.timing?.timeZone ?? "")}. `}
            It stays due and is tried again. It never runs elsewhere: edit it, or fix the cause.
          </span>
        </p>
      )}
      <dl class="job-facts">
        <dt>When</dt>
        <dd>{timingWords(schedule)}</dd>
        <dt>Next run</dt>
        <dd>{status === "paused" ? "Paused" : schedule.nextRunText || "None"}</dd>
        <dt>Host</dt>
        <dd>{effective?.host || "unknown"} · {origin(overrides?.host)}</dd>
        {effective !== undefined && effective.dir !== schedule.project?.dir && (
          <>
            <dt>Directory</dt>
            <dd>{effective.dir}</dd>
          </>
        )}
        <dt>Model</dt>
        <dd>{engineLabel(effective ?? {})}{effective?.model ? "" : " · its default model"} · {origin(overrides?.model || overrides?.harness)}</dd>
      </dl>
      <div class="job-prompt">
        <span class="t-label">Prompt</span>
        <p>{schedule.prompt}</p>
      </div>
      {runs.length > 0 && (
        <div class="job-runs">
          <span class="t-label">Conversations started</span>
          <ul>
            {runs.map((run) => <Run key={run.session} run={run} zone={schedule.timing?.timeZone ?? ""} open={onOpenRun(run)} />)}
          </ul>
          {older.length > 0 && oldest > 1n && <button type="button" class="link" disabled={reading} onClick={readOlder}>Show earlier</button>}
        </div>
      )}
      {status !== "cancelled" && (
        <div class="job-acts">
          {button("Run now", "play", () => void runNow())}
          {button("Edit", "edit", () => onEdit(schedule))}
          {status === "scheduled" && button("Pause", "pause", () => void write(() => client.pause({ id })))}
          {status === "paused" && button("Resume", "play", () => void write(() => client.resume({ id })))}
          {live && !sure && button("Cancel schedule", "close", () => setSure(true))}
          {live && sure && (
            <span class="job-sure">
              <span>Stop every later run? Its conversations stay.</span>
              {button("Yes, cancel it", "close", () => void write(() => client.cancel({ id })))}
              <button type="button" class="btn quiet" onClick={() => setSure(false)}>Keep it</button>
            </span>
          )}
        </div>
      )}
      {note !== "" && <p class="inote error" role="alert">{note}</p>}
    </div>
  );
}

function Run({ run, zone, open }: { run: ScheduleRun; zone: string; open: (() => void) | undefined }): JSX.Element {
  const facts = [
    timeIn(run.started, zone),
    run.trigger === "manual" ? "run now" : "",
    run.selection?.host ?? "",
    run.missed > 0n ? `stands in for ${run.missed} missed` : "",
    run.state === "" ? "no longer stored" : open === undefined ? "not listed yet" : stateWord(run.state),
  ].filter((fact) => fact !== "").join(" · ");
  const title = run.title || "Conversation";
  return (
    <li data-session={run.session}>
      {run.state !== "" && <StateGlyph state={run.state} />}
      {open === undefined ? <span>{title}</span> : <button type="button" class="link" onClick={open}>{title}</button>}
      <span class="ink-3">{facts}</span>
      {run.failure !== "" && <span class="bad">{run.failure}</span>}
    </li>
  );
}
