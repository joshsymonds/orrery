// The stories of Scheduled: a project's schedules with one unfolded, one that could not start, and the finished.

import type { VNode } from "preact";

import type { Stories } from "./catalog/story";
import { liveEpoch } from "./fixtures/clock";
import { makeRun, makeSchedule } from "./fixtures/schedules";
import { emptySlices } from "./fixtures/slices";
import { createFixtureTransport } from "./fixtures/transport";
import type { Schedule } from "./gen/orrery/v1/schedules_pb";
import { Scheduled as ScheduledView } from "./scheduled";
import { schedulesOf } from "./schedules";

const now = Date.parse(liveEpoch) / 1000;
const noop = () => {};
const latestRun = makeRun({ number: 2n, session: "b", title: "Weekly tide report" });

const caching = makeSchedule({
  id: "caching", title: "Evaluate caching experiment",
  prompt: "Compare the cached group with the control group on p95 latency and hit rate, from the Lighthouse dashboard.\nRecommend keeping, tuning or removing the cache.",
});
const weekly = makeSchedule({
  id: "weekly", title: "Weekly tide report", timing: { cron: "0 9 * * 1", timeZone: "Europe/London" }, nextRun: 1794819600n,
  nextRunText: "Mon 2026-11-16 09:00 GMT", overrides: { model: "sonnet" }, runCount: 2n, latestRun,
});
const stuck = makeSchedule({
  id: "stuck", title: "Check the backups", overrides: { host: "brine" }, nextRun: 1794600000n, problem: "Host brine is not known.", problemSince: 1794600000n,
});
const paused = makeSchedule({ id: "paused", title: "Prune old branches", status: "paused" });
const over = makeSchedule({ id: "over", title: "Look at the flaky test", status: "completed", nextRun: 0n, nextRunText: "" });

function draw(open: string, all: Schedule[], failed = false): VNode {
  const runs = { weekly: [latestRun, makeRun({ number: 1n, session: "a", title: "Weekly tide report", state: "failed", failure: "The model was overloaded." })] };
  const { clients } = createFixtureTransport({ ...emptySlices, schedules: all, scheduleRuns: runs });
  return (
    <div class="spage"><div class="inner">
      <ScheduledView client={clients.schedules} schedules={schedulesOf(all, "|/home/owner/code/lighthouse", "halyard")}
        book={{ failed, take: noop, reload: noop }} now={now} open={open} onToggle={noop} onEdit={noop} onOpenRun={() => noop} />
    </div></div>
  );
}

const all = [caching, weekly, stuck, paused, over];

export const Scheduled: Stories = {
  folded: () => draw("", all),
  open: () => draw("weekly", all),
  "could-not-start": () => draw("stuck", all),
  "read-failed": () => draw("", [caching], true),
};
