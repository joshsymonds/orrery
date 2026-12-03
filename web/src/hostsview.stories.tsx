// The stories of HostsView: every host reachable, one with a cpu under load, and one that does not answer. Each host's
// meters are the stats its entry carries, as its status command reports them.

import { create } from "@bufbuild/protobuf";

import { HostEntrySchema, HostStatusResponseSchema, type HostStatusResponse } from "./gen/orrery/v1/orrery_pb";
import type { Stories } from "./catalog/story";
import * as hostsview from "./hostsview";

// now is the page's clock in unix seconds, which every story reads its hosts' hearing against.
const now = 1_790_000_000;

// Stat is one invented stat of a host: its label, its percent, and the level its status command chose for it.
interface Stat {
  label: string;
  percent: number;
  level: string;
}

// status is a status of invented hosts, in the order the server lists them: each host's name, whether it answers, and the
// stats its entry carries.
function status(...hosts: { name: string; reachable: boolean; stats: Stat[] }[]): HostStatusResponse {
  return create(HostStatusResponseSchema, {
    host: "halyard",
    hosts: hosts.map((host) =>
      create(HostEntrySchema, {
        name: host.name,
        reachable: host.reachable,
        stats: host.stats.map((stat) => ({ label: stat.label, value: `${stat.percent}%`, percent: stat.percent, level: stat.level })),
      }),
    ),
  });
}

export const HostsView: Stories = {
  "all-reachable": () => (
    <hostsview.HostsView
      status={status(
        {
          name: "halyard",
          reachable: true,
          stats: [
            { label: "cpu", percent: 12, level: "ok" },
            { label: "ram", percent: 44, level: "ok" },
          ],
        },
        {
          name: "sextant",
          reachable: true,
          stats: [
            { label: "cpu", percent: 40, level: "ok" },
            { label: "ram", percent: 62, level: "ok" },
          ],
        },
        {
          name: "lantern",
          reachable: true,
          stats: [
            { label: "cpu", percent: 3, level: "ok" },
            { label: "ram", percent: 19, level: "ok" },
          ],
        },
      )}
      now={now}
    />
  ),
  "under-load": () => (
    <hostsview.HostsView
      status={status(
        {
          name: "halyard",
          reachable: true,
          stats: [
            { label: "cpu", percent: 12, level: "ok" },
            { label: "ram", percent: 44, level: "ok" },
          ],
        },
        {
          name: "sextant",
          reachable: true,
          stats: [
            { label: "cpu", percent: 96, level: "crit" },
            { label: "ram", percent: 62, level: "ok" },
          ],
        },
        {
          name: "lantern",
          reachable: true,
          stats: [
            { label: "cpu", percent: 3, level: "ok" },
            { label: "ram", percent: 19, level: "ok" },
          ],
        },
      )}
      now={now}
    />
  ),
  "one-unreachable": () => (
    <hostsview.HostsView
      status={status(
        {
          name: "halyard",
          reachable: true,
          stats: [
            { label: "cpu", percent: 12, level: "ok" },
            { label: "ram", percent: 44, level: "ok" },
          ],
        },
        { name: "brine", reachable: false, stats: [] },
        {
          name: "lantern",
          reachable: true,
          stats: [
            { label: "cpu", percent: 3, level: "ok" },
            { label: "ram", percent: 19, level: "ok" },
          ],
        },
      )}
      now={now}
    />
  ),
};
