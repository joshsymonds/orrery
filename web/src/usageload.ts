// The reads that keep the usage a page holds current: each tick while the page is shown reads the accounts, the route
// registry and the limit readings, and the seat spend once a minute. A tick while the page is hidden makes no call, and a
// tick while a read is still in flight makes no new one.

import { useEffect, useMemo, useState } from "preact/hooks";

import type { createClients } from "./client";
import { spanSeconds, type UsageData, noUsage } from "./usagedata";
import { emptyQuota, transitionQuota } from "./usagequota";

// spendEverySeconds is how long after a Spend read is made before the next one is made.
const spendEverySeconds = 60;

// Clients is the part of createClients the reads use.
type Clients = Pick<ReturnType<typeof createClients>, "accounts" | "routes" | "usage">;

// Outcome is what one call of a tick gives: its answer, or that it failed.
type Outcome<T> = { readonly ok: true; readonly value: T } | { readonly ok: false };

// settle runs call and gives its answer, or that it failed. It never throws.
async function settle<T>(call: () => Promise<T>): Promise<Outcome<T>> {
  try {
    return { ok: true, value: await call() };
  } catch {
    return { ok: false };
  }
}

export interface UsageReadsOptions {
  // clients holds the accounts, routes and usage clients, as createClients makes them.
  clients: Clients;
  // hidden says whether the page is hidden. A tick while it is makes no call.
  hidden: () => boolean;
  // now is the time in unix seconds.
  now: () => number;
  // Native quota can land before the rest of the tick's reads.
  onChange: (data: UsageData) => void;
}

export interface UsageReads {
  // tick starts a read, unless the page is hidden or a read is still in flight.
  tick(): void;
  // current is the data held from the reads that have landed.
  current(): UsageData;
}

// createUsageReads returns the reads a page ticks to keep its usage current.
export function createUsageReads({ clients, hidden, now, onChange }: UsageReadsOptions): UsageReads {
  const reader = clientReader(clients, now);
  return {
    tick() {
      if (!hidden()) reader.tick(onChange);
    },
    current: reader.current,
  };
}

// The standalone collapsed rail has no spend clock. Both readers keep their
// inventory, error fence and legacy answered flags local to their client.
function clientReader(clients: Clients, now?: () => number) {
  let data: UsageData = noUsage;
  let inFlight = false;
  let lastSpendAt: number | null = null;
  const answered = { accounts: false, routes: false, readings: false };

  let onChange: UsageReadsOptions["onChange"];
  async function read(): Promise<void> {
    try {
      const at = now?.();
      const spendDue = at !== undefined && (lastSpendAt === null || at - lastSpendAt >= spendEverySeconds);
      if (spendDue) lastSpendAt = at;
      const to = spendDue ? BigInt(Math.floor(at)) : null;
      const previous = data.quota ?? emptyQuota;
      const attempt = previous.attempt + 1n;
      let pending = true;
      const siblings = Promise.all([
        settle(() => clients.accounts.list({})),
        settle(() => clients.routes.get({})),
        to === null ? null : settle(() => clients.usage.spend({ from: to - BigInt(spanSeconds), to })),
      ]).then((results) => {
        pending = false;
        return results;
      });
      const readings = await settle(() => clients.usage.readings({}));
      const quota = transitionQuota(previous, readings.ok
        ? { attempt, ok: true, response: readings.value }
        : { attempt, ok: false });
      if (readings.ok) answered.readings = true;
      const next: UsageData = { ...data, quota };
      if (quota.revision > 0n) next.readings = [];
      else if (readings.ok && !readings.value.accountSnapshot) next.readings = readings.value.readings;

      // Legacy consumers expect one aggregate answer. A native inventory or a
      // first-read error must not wait on e.g. a stalled spend endpoint.
      if (pending && quota.mode !== "Legacy") {
        data = { ...next, failed: !readings.ok || data.failed };
        onChange(data);
      }
      const [accounts, routes, spend] = await siblings;
      if (accounts.ok) {
        next.accounts = accounts.value.accounts;
        next.defaultAccount = accounts.value.defaultAccount;
        answered.accounts = true;
      }
      if (routes.ok) {
        next.registry = routes.value.registry;
        answered.routes = true;
      }
      if (spend?.ok) next.spend = spend.value.seats;
      next.answered = answered.accounts && answered.routes && answered.readings;
      next.failed = [accounts, routes, readings, spend].some((outcome) => outcome !== null && !outcome.ok);
      data = next;
      onChange(data);
    } finally {
      inFlight = false;
    }
  }

  return {
    tick(listener: UsageReadsOptions["onChange"]) {
      // Re-enabling the rail can rejoin a pending read without starting another.
      onChange = listener;
      if (inFlight) return;
      inFlight = true;
      void read();
    },
    current: () => data,
  };
}

// The standalone rail reads on enable only. A change of client starts with no
// inventory, including on the render before the new client's first read.
export function useUsage(clients: Clients, enabled: boolean): UsageData {
  const reader = useMemo(() => clientReader(clients), [clients]);
  const [held, setHeld] = useState({ reader, data: noUsage });
  useEffect(() => {
    if (!enabled) return;
    let live = true;
    reader.tick((data) => {
      if (live) setHeld({ reader, data });
    });
    return () => {
      live = false;
    };
  }, [reader, enabled]);
  return held.reader === reader ? held.data : noUsage;
}
