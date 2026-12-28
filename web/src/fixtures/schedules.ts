// The schedules a fixture serves, held in memory and changed as orreryd changes them: enough of the Schedules service to
// draw and drive the page. It starts no conversation and resolves no real timing.

import { clone, create } from "@bufbuild/protobuf";
import { Code, ConnectError, type ConnectRouter } from "@connectrpc/connect";

import {
  type Schedule,
  type ScheduleOverrides,
  ScheduleOverridesSchema,
  ScheduleRunSchema,
  type ScheduleRun,
  Schedules,
  ScheduleSelectionSchema,
  ScheduleSchema,
} from "../gen/orrery/v1/schedules_pb";

// The fields a fixture may set, as create takes them.
type ScheduleInit = Exclude<Parameters<typeof create<typeof ScheduleSchema>>[1], Schedule | undefined>;
type RunInit = Exclude<Parameters<typeof create<typeof ScheduleRunSchema>>[1], ScheduleRun | undefined>;

// makeSchedule is a schedule set for ten days after the fixtures' instant, unless the init says otherwise.
export function makeSchedule(init: ScheduleInit & { id: string }): Schedule {
  const schedule = create(ScheduleSchema, {
    title: init.id,
    prompt: "Read the notes and report.",
    status: "scheduled",
    project: { host: "halyard", dir: "/home/owner/code/lighthouse" },
    timing: { at: "2026-11-24T14:41:00Z", timeZone: "UTC" },
    nextRun: BigInt(Date.parse("2026-11-24T14:41:00Z") / 1000),
    nextRunText: "Tue 2026-11-24 14:41 UTC",
    creator: "conversation",
    inherited: { host: "halyard", dir: "/home/owner/code/lighthouse", harness: "claude", model: "opus" },
    version: 1n,
    ...init,
  });
  return effect(schedule);
}

export function makeRun(init: RunInit & { number: bigint; session: string }): ScheduleRun {
  return create(ScheduleRunSchema, {
    trigger: "scheduled", state: "done", started: BigInt(Date.parse("2026-11-09T09:00:00Z") / 1000), selection: { host: "halyard" }, ...init,
  });
}

// effect sets what the next run uses: the inherited selection with the overrides in force applied.
function effect(schedule: Schedule): Schedule {
  const { inherited, overrides } = schedule;
  const effective = create(ScheduleSelectionSchema, {
    host: inherited?.host, dir: inherited?.dir, harness: inherited?.harness, model: inherited?.model,
  });
  for (const key of ["host", "dir", "harness", "model"] as const) {
    if (overrides?.[key]) effective[key] = overrides[key];
  }
  schedule.effective = effective;
  return schedule;
}

function merge(schedule: Schedule, changes: ScheduleOverrides | undefined): void {
  const next = create(ScheduleOverridesSchema);
  for (const key of ["host", "dir", "harness", "model"] as const) {
    const value = changes?.[key] ?? schedule.overrides?.[key];
    if (value) next[key] = value;
  }
  schedule.overrides = next;
}

export interface SchedulesFake {
  register(router: ConnectRouter): void;
  // calls are the requests made, in order, by method name.
  calls: { method: string; request: unknown }[];
  schedules(): Schedule[];
  // failNext fails the next call of a method. landed carries the call out first, as when only its answer is lost.
  failNext(method: string, code: Code, message: string, landed?: boolean): void;
  // holdNext keeps back the answer to the next call of a method, as it stood when the call came, until release is called.
  holdNext(method: string): () => void;
  // onRun is called with each run RunNow starts.
  onRun?: (run: ScheduleRun, schedule: Schedule) => void;
}

export function schedulesServe(initial: readonly Schedule[] = [], runs: Readonly<Record<string, ScheduleRun[]>> = {},
  primaries: Readonly<Record<string, string>> = {}): SchedulesFake {
  let held = initial.map((schedule) => clone(ScheduleSchema, schedule));
  const history = new Map(Object.entries(runs).map(([id, list]) => [id, [...list]]));
  const failures = new Map<string, { error: ConnectError; landed: boolean }>();
  const holds = new Map<string, Promise<void>>();
  const find = (id: string) => {
    const found = held.find((schedule) => schedule.id === id);
    if (found === undefined) throw new ConnectError("no such schedule", Code.NotFound);
    return found;
  };
  const answer = (schedule: Schedule) => ({ schedule: clone(ScheduleSchema, schedule) });
  const change = (id: string, version: bigint, apply: (schedule: Schedule) => void) => {
    const schedule = find(id);
    if (version !== 0n && version !== schedule.version) {
      throw new ConnectError("the schedule has changed since it was read", Code.FailedPrecondition);
    }
    apply(schedule);
    schedule.version += 1n;
    return answer(schedule);
  };
  const fake: SchedulesFake = {
    calls: [],
    schedules: () => held.map((schedule) => clone(ScheduleSchema, schedule)),
    failNext: (method, code, message, landed = false) => failures.set(method, { error: new ConnectError(message, code), landed }),
    holdNext: (method) => {
      let release = () => {};
      holds.set(method, new Promise((resolve) => { release = resolve; }));
      return () => release();
    },
    register(router) {
      const serve = <Request, Answer>(method: string, run: (request: Request) => Answer) => async (request: Request): Promise<Answer> => {
        fake.calls.push({ method, request });
        const failure = failures.get(method);
        failures.delete(method);
        if (failure !== undefined) {
          if (failure.landed) run(request);
          throw failure.error;
        }
        const answered = run(request);
        const hold = holds.get(method);
        holds.delete(method);
        await hold;
        return answered;
      };
      router.service(Schedules, {
        list: serve("list", ({ project }) => ({
          project,
          schedules: held.filter((schedule) => project === undefined ||
            (project.dir === (primaries[schedule.id] ?? schedule.project?.dir) && project.host === schedule.project?.host))
            .map((schedule) => clone(ScheduleSchema, schedule)),
        })),
        get: serve("get", ({ id, runsBefore }) => ({
          ...answer(find(id)),
          runs: (history.get(id) ?? []).filter((run) => runsBefore === 0n || run.number < runsBefore).slice(0, 20),
        })),
        create: serve("create", (request) => {
          const old = held.find((schedule) => schedule.id === request.id);
          if (old !== undefined) return answer(old);
          const made = makeSchedule({
            id: request.id, title: request.title, prompt: request.prompt, project: request.project, creator: request.creator,
            overrides: request.overrides,
            ...(request.timing?.cron && { timing: request.timing }),
          });
          held = [made, ...held];
          return answer(made);
        }),
        update: serve("update", (request) => change(request.id, request.version, (schedule) => {
          if (request.title !== undefined) schedule.title = request.title;
          if (request.prompt !== undefined) schedule.prompt = request.prompt;
          if (request.timing !== undefined) schedule.timing = request.timing;
          merge(schedule, request.overrides);
          schedule.problem = "";
          effect(schedule);
        })),
        pause: serve("pause", ({ id, version }) => change(id, version, (schedule) => { schedule.status = "paused"; })),
        resume: serve("resume", ({ id, version }) => change(id, version, (schedule) => { schedule.status = "scheduled"; })),
        cancel: serve("cancel", ({ id, version }) => change(id, version, (schedule) => {
          schedule.status = "cancelled";
          schedule.nextRun = 0n;
          schedule.nextRunText = "";
        })),
        runNow: serve("runNow", ({ id, session }) => {
          const schedule = find(id);
          const list = history.get(id) ?? [];
          let run = list.find((item) => item.session === session);
          if (run === undefined) {
            schedule.runCount += 1n;
            run = makeRun({ number: schedule.runCount, session, trigger: "manual", state: "working", title: schedule.title, selection: schedule.effective });
            history.set(id, [run, ...list]);
            schedule.latestRun = run;
            fake.onRun?.(run, schedule);
          }
          return { ...answer(schedule), run };
        }),
      });
    },
  };
  return fake;
}
