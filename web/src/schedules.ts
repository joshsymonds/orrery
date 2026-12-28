// The projects' scheduled work, as the page holds it. A schedule belongs to a project, a directory on a host, and says
// apart from that where its conversations run. The Schedules service is all the page knows of it, so agent tools and the
// page see the same schedules.

import type { Client } from "@connectrpc/connect";
import { useCallback, useEffect, useMemo, useRef, useState } from "preact/hooks";

import type { Schedule, Schedules } from "./gen/orrery/v1/schedules_pb";
import { checkoutKey, type Project, projectOf, type ScheduleRoutes } from "./tree";

export type ScheduleClient = Client<typeof Schedules>;

// ScheduleBook is the last list that answered, and whether the latest read failed.
export interface ScheduleBook {
  schedules: readonly Schedule[];
  failed: boolean;
  // Schedule id to the verified directory on the same host.
  primaries: ReadonlyMap<string, string>;
  // take holds the schedule a write answered with. reload reads the list again.
  take: (schedule: Schedule | undefined) => void;
  reload: () => void;
}

const empty = { schedules: [] as readonly Schedule[], failed: false, primaries: new Map<string, string>() };

// Stop at the nearest Shipper, even if its checkout is ambiguous.
function shipperAt(dir: string, host: string, serving: string, routes?: ScheduleRoutes): string | undefined {
  for (let end = dir.length; routes?.roots && end > 0; end = dir.lastIndexOf("/", end - 1)) {
    const path = checkoutKey(dir.slice(0, end), host, serving);
    if (!routes.roots.has(path)) continue;
    const group = routes.get(path);
    return group === path ? undefined : group;
  }
  return undefined;
}

// A worktree spelling suggests a scope to ask about, never a link. A scoped
// List includes the schedule by id even after its pane and creator are gone.
// Check each candidate scope once per page for the same immutable schedule.
async function schedulePrimaries(client: ScheduleClient, schedules: readonly Schedule[], serving: string,
  routes: ScheduleRoutes | undefined, known: Map<string, boolean>): Promise<Map<string, string>> {
  const primaries = new Map<string, string>();
  if (!routes?.roots?.size) return primaries;
  const requests = new Map<string, Promise<Set<string>>>();
  for (const { id, project } of schedules) {
    if (!project) continue;
    const { host, dir } = project;
    if (routes.has(checkoutKey(dir, host, serving))) continue;
    for (const match of dir.matchAll(/[.-]worktrees\/[^/]+/g)) {
      const primary = dir.slice(0, match.index) + dir.slice(match.index + match[0].length);
      const scope = checkoutKey(primary, host, serving);
      if (!shipperAt(primary, host, serving, routes)) continue;
      const key = JSON.stringify([id, host, dir, primary]);
      if (!known.has(key)) {
        let request = requests.get(scope);
        if (!request) {
          request = client.list({ project: { host, dir: primary } }).then(reply => new Set(reply.schedules.map(job => job.id)));
          requests.set(scope, request);
        }
        try {
          known.set(key, (await request).has(id));
        } catch {
          // Keep the exact checkout and retry on the next inventory read.
          continue;
        }
      }
      if (known.get(key)) {
        primaries.set(id, primary);
        break;
      }
    }
  }
  return primaries;
}

// useSchedules reads every project's schedules when beat changes. The page passes the rows it was given: they are listed
// again on each event and each tick, and not while the page is hidden. A read asked for while one is in flight runs once
// that one ends. A read that began before a write landed is read again, so it cannot bring back what the write changed.
export function useSchedules(client: ScheduleClient, beat: unknown, active: boolean, serving = "", routes?: ScheduleRoutes): ScheduleBook {
  const known = useMemo(() => new Map<string, boolean>(), [client]);
  // An inventory change can queue another read while the first one is in flight.
  const inventory = useRef({ serving, routes });
  inventory.current = { serving, routes };
  const [held, setHeld] = useState(empty);
  const reads = useRef({ flying: false, again: false, writes: 0, live: true });
  const reload = useCallback(() => {
    const state = reads.current;
    if (state.flying) {
      state.again = true;
      return;
    }
    state.flying = true;
    const writes = state.writes;
    void client.list({ trimEnded: true }).then(
      async ({ schedules }) => {
        const current = inventory.current;
        const primaries = await schedulePrimaries(client, schedules, current.serving, current.routes, known);
        if (writes !== state.writes) state.again = true;
        else if (state.live) setHeld({ schedules, primaries, failed: false });
      },
      () => {
        if (state.live) setHeld((previous) => ({ ...previous, failed: true }));
      },
    ).finally(() => {
      state.flying = false;
      if (state.again && state.live) {
        state.again = false;
        reload();
      }
    });
  }, [client, known]);
  useEffect(() => {
    reads.current.live = true;
    return () => {
      reads.current.live = false;
    };
  }, []);
  useEffect(() => {
    if (active) reload();
  }, [reload, beat, active, serving, routes]);
  const take = useCallback((schedule: Schedule | undefined) => {
    if (schedule === undefined) return;
    reads.current.writes += 1;
    setHeld((previous) => ({
      ...previous,
      schedules: previous.schedules.some(({ id }) => id === schedule.id)
        ? previous.schedules.map((item) => (item.id === schedule.id ? schedule : item))
        : [schedule, ...previous.schedules],
    }));
  }, []);
  return useMemo(() => ({ ...held, take, reload }), [held, take, reload]);
}

// scheduleProject is the project a schedule belongs to, keyed as the tree keys it and holding no conversation.
export function scheduleProject({ id, project }: Schedule, serving: string, routes?: ScheduleRoutes): Project {
  const dir = project?.dir ?? "";
  const host = project?.host || serving;
  const key = routes?.get(checkoutKey(dir, host, serving)) ??
    shipperAt(routes?.primaries?.get(id) ?? dir, host, serving, routes);
  const place = projectOf(dir, host, serving, "checkout");
  return { ...place, key: key ?? place.key, convos: [], ended: [] };
}

// pending is whether a schedule can still start a conversation by itself, now or once it is resumed.
export function pending(schedule: Schedule): boolean {
  return schedule.status === "scheduled" || schedule.status === "paused";
}

// schedulesOf is the schedules of the project under key: the pending ones, soonest first and those with no next run last,
// then the finished, latest changed first.
export function schedulesOf(all: readonly Schedule[], key: string, serving: string, routes?: ScheduleRoutes): { pending: Schedule[]; finished: Schedule[] } {
  const own = all.filter((schedule) => scheduleProject(schedule, serving, routes).key === key);
  const next = ({ nextRun }: Schedule) => Number(nextRun) || Number.MAX_SAFE_INTEGER;
  return {
    pending: own.filter(pending).sort((a, b) => next(a) - next(b)),
    finished: own.filter((schedule) => !pending(schedule)).sort((a, b) => Number(b.updated - a.updated)),
  };
}

// ScheduleCount is a project's schedules: how many are pending, how many of those could not start, and how many are over.
export interface ScheduleCount {
  pending: number;
  problems: number;
  finished: number;
}

export function countSchedules(all: readonly Schedule[], serving: string, routes?: ScheduleRoutes): ReadonlyMap<string, ScheduleCount> {
  const counts = new Map<string, ScheduleCount>();
  for (const schedule of all) {
    const { key } = scheduleProject(schedule, serving, routes);
    const count = counts.get(key) ?? { pending: 0, problems: 0, finished: 0 };
    const live = pending(schedule);
    counts.set(key, {
      pending: count.pending + Number(live),
      problems: count.problems + Number(live && schedule.problem !== ""),
      finished: count.finished + Number(!live),
    });
  }
  return counts;
}

// timeIn is an instant in a schedule's zone. A zone this browser does not know reads in UTC and says so.
export function timeIn(at: bigint | number, zone: string): string {
  const format = (timeZone: string) => {
    const date = new Intl.DateTimeFormat("en-GB", {
      weekday: "short", day: "numeric", month: "short", year: "numeric", hour: "2-digit", minute: "2-digit", hourCycle: "h23", timeZone,
    });
    return `${date.format(Number(at) * 1000)} ${timeZone}`;
  };
  try {
    return format(zone || "UTC");
  } catch {
    return format("UTC");
  }
}

// timingWords is a schedule's timing on one line, with its zone.
export function timingWords({ timing }: Schedule): string {
  if (timing === undefined) return "";
  if (timing.cron !== "") return `Repeats ${timing.cron} (${timing.timeZone})`;
  const at = Date.parse(timing.at) / 1000;
  return `Once, ${Number.isNaN(at) ? `${timing.at} ${timing.timeZone}` : timeIn(at, timing.timeZone)}`;
}

const units = [["d", 86400], ["h", 3600], ["m", 60]] as const;

// untilWords is how long until an instant, in its largest whole unit, or "due" once it has come.
export function untilWords(at: number, now: number): string {
  const left = at - now;
  if (left <= 0) return "due";
  const [unit, size] = units.find(([, seconds]) => left >= seconds) ?? ["s", 1];
  return `in ${Math.floor(left / size)}${unit}`;
}
