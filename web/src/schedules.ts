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
  // take holds the schedule a write answered with. reload reads the list again.
  take: (schedule: Schedule | undefined) => void;
  reload: () => void;
}

const empty = { schedules: [] as readonly Schedule[], failed: false };

// useSchedules reads every project's schedules when beat changes. The page passes the rows it was given: they are listed
// again on each event and each tick, and not while the page is hidden. A read asked for while one is in flight runs once
// that one ends. A read that began before a write landed is read again, so it cannot bring back what the write changed.
export function useSchedules(client: ScheduleClient, beat: unknown, active: boolean): ScheduleBook {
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
      ({ schedules }) => {
        if (writes !== state.writes) state.again = true;
        else if (state.live) setHeld({ schedules, failed: false });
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
  }, [client]);
  useEffect(() => {
    reads.current.live = true;
    return () => {
      reads.current.live = false;
    };
  }, []);
  useEffect(() => {
    if (active) reload();
  }, [reload, beat, active]);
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
export function scheduleProject({ project, primaryDir }: Schedule, serving: string, routes?: ScheduleRoutes): Project {
  const dir = project?.dir ?? "";
  const host = project?.host || serving;
  // The selected checkout can be a sibling of the verified primary.
  // Keep its address for actions even when the last pane has closed.
  const scope = primaryDir || dir;
  let key = routes?.get(checkoutKey(dir, host, serving)) ?? routes?.get(checkoutKey(scope, host, serving));
  // The only pane at a subdirectory can disappear on reconnect. Use the
  // nearest Shipper on this host, stopping at ambiguous checkout boundaries.
  for (let end = scope.lastIndexOf("/"); !key && routes?.roots && end > 0; end = scope.lastIndexOf("/", end - 1)) {
    const parent = checkoutKey(scope.slice(0, end), host, serving);
    if (!routes.roots.has(parent)) continue;
    const group = routes.get(parent);
    if (group !== parent) key = group;
    break;
  }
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
