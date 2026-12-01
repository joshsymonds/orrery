// Each listed host's entry, and the page's judgement of it on the page's clock: whether the host is offline, and when it was
// last heard. A host the status does not list is not known to be offline, and reads as live.

import type { HostEntry, HostStatusResponse } from "./gen/orrery/v1/orrery_pb";

// HostSight is each listed host's entry, mapped by name: the page reads a host's last hearing and inbox from it.
export type HostSight = ReadonlyMap<string, HostEntry>;

// sightOf maps each host of status to its entry. A null status lists no host.
export function sightOf(status: HostStatusResponse | null): HostSight {
  return new Map((status?.hosts ?? []).map((host) => [host.name, host]));
}

// The unit steps span reads a duration by, in seconds.
const secondsPerMinute = 60;
const minutesPerHour = 60;
const hoursPerDay = 24;
const secondsPerHour = secondsPerMinute * minutesPerHour;
const secondsPerDay = secondsPerHour * hoursPerDay;

// heartbeatSeconds is how long a host may go unheard before the page judges it offline: the server's one minute.
const heartbeatSeconds = 60;

// heartbeatGraceSeconds is how long a host may go unheard before the page says when it was last heard: one heartbeat.
const heartbeatGraceSeconds = 10;

// span reads a duration of seconds as a whole number of its largest unit: s under a minute, min under an hour, h under a
// day, and d after.
function span(seconds: number): string {
  if (seconds < secondsPerMinute) {
    return `${seconds} s`;
  }
  if (seconds < secondsPerHour) {
    return `${Math.floor(seconds / secondsPerMinute)} min`;
  }
  if (seconds < secondsPerDay) {
    return `${Math.floor(seconds / secondsPerHour)} h`;
  }
  return `${Math.floor(seconds / secondsPerDay)} d`;
}

// hostOffline reports whether the page judges entry offline at now, in unix seconds. A host the server lists as not
// reachable is offline, and so is one heard more than a minute before now. A host never heard (heard 0) is judged by its
// reachable flag alone, so the controller's own entry, which is never heard, is live. An undefined entry is not offline.
export function hostOffline(entry: HostEntry | undefined, now: number): boolean {
  if (entry === undefined) {
    return false;
  }
  if (!entry.reachable) {
    return true;
  }
  const heard = Number(entry.heard);
  return heard > 0 && now - heard > heartbeatSeconds;
}

// heardAgo reads how long before now heard was, in unix seconds: 'N s ago', 'N min ago', 'N h ago' or 'N d ago' by the
// largest whole unit. A heard later than now reads as 0 s ago.
export function heardAgo(heard: number, now: number): string {
  return `${span(Math.max(0, now - heard))} ago`;
}

// heardWords is the line that says when the page last heard entry, or '' when there is nothing to say. An offline host
// says so with the time it was last heard, or that it never was. A live host says when it was last heard once more than
// one heartbeat has passed. An undefined entry says nothing.
export function heardWords(entry: HostEntry | undefined, now: number): string {
  if (entry === undefined) {
    return "";
  }
  const heard = Number(entry.heard);
  if (hostOffline(entry, now)) {
    return heard > 0 ? `offline · last heard ${heardAgo(heard, now)}` : "offline · never heard";
  }
  return heard > 0 && now - heard > heartbeatGraceSeconds ? `last heard ${heardAgo(heard, now)}` : "";
}

// inboxWords is the line that says how much of its inbox a live host is waiting on, and how old the oldest item is, or ''
// when the host is not waiting or is offline at now.
export function inboxWords(entry: HostEntry | undefined, now: number): string {
  if (entry === undefined || !entry.waiting || hostOffline(entry, now)) {
    return "";
  }
  return `inbox ${entry.inboxQueued} · oldest ${span(Number(entry.inboxOldestAge))}`;
}

// liveHosts is the names of the listed hosts that the page judges live at now, in the order the status lists them. The
// Starter is given these, so it offers no host and proposes no folder on a host offline on the page's clock.
export function liveHosts(status: HostStatusResponse | null, now: number): string[] {
  return (status?.hosts ?? []).filter((host) => !hostOffline(host, now)).map((host) => host.name);
}
