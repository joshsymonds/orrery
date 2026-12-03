import assert from "node:assert/strict";
import { type TestContext, test } from "node:test";

import { create } from "@bufbuild/protobuf";
import { render } from "preact";
import { act } from "preact/test-utils";

import { App, stripHost } from "./app";
import { createClients, createTransport } from "./client";
import {
  type HeadlessSession,
  HeadlessSessionSchema,
  HostEntrySchema,
  type HostStatusResponse,
  HostStatusResponseSchema,
  type Pane,
  PaneSchema,
} from "./gen/orrery/v1/orrery_pb";
import { HostsView } from "./hostsview";
import { type Row, rowsFrom } from "./rows";
import type { SeenClock } from "./seen";
import { PaneStrip } from "./strip";
import { mockTimers } from "./testclock";
import { assertNone, installTestDom, removeTestDom, teardownOnce } from "./testdom";

// Each test's name carries the token HostMetersRestored. A conversation's machine band and the hosts view draw each host's
// meters from its own HostEntry's stats, the newest its status command reported: a meter's label, value, bar at its percent,
// and level class, in series order. Nothing else is drawn as a meter: no load or memory the entry does not carry, and no
// meters for a host that is offline or has no stats.

// now is the clock App and the views read their times against, in unix seconds, and wideWidth is a window the layout draws wide.
const now = 1000;
const wideWidth = 1024;

// serving is the host this server runs on, and the controller's entry, which the status lists first. brine is another host,
// with stats of its own, which differ from the serving host's. dock is a host that does not answer, and lantern is a host
// that answers and has no stats.
const serving = "halyard";

// status is the invented status: halyard, brine, dock and lantern, in that order.
const status: HostStatusResponse = create(HostStatusResponseSchema, {
  host: serving,
  hosts: [
    create(HostEntrySchema, {
      name: serving,
      reachable: true,
      stats: [
        { label: "cpu", value: "12%", percent: 12, level: "ok" },
        { label: "ram", value: "44%", percent: 44, level: "warn" },
      ],
    }),
    create(HostEntrySchema, {
      name: "brine",
      reachable: true,
      stats: [
        { label: "cpu", value: "71%", percent: 71, level: "warn" },
        { label: "ram", value: "19%", percent: 19, level: "ok" },
      ],
    }),
    create(HostEntrySchema, {
      name: "dock",
      reachable: false,
      stats: [{ label: "cpu", value: "9%", percent: 9, level: "ok" }],
    }),
    create(HostEntrySchema, { name: "lantern", reachable: true, stats: [] }),
  ],
});

// Drawn is one meter as a drawing holds it: its label, its value, the width its bar is filled to, its level, and its series.
interface Drawn {
  label: string;
  value: string;
  fill: string;
  level: string;
  series: string;
}

// metersOf reads each meter under root, in order, as it is drawn.
function metersOf(root: ParentNode): Drawn[] {
  return [...root.querySelectorAll<HTMLElement>(".meter")].map((meter) => ({
    label: meter.querySelector(".name")?.textContent ?? "",
    value: meter.querySelector(".value")?.textContent ?? "",
    fill: meter.querySelector<HTMLElement>(".bar i")?.style.width ?? "",
    level: meter.className.match(/level-(\S+)/)?.[1] ?? "",
    series: meter.className.match(/series-(\S+)/)?.[1] ?? "",
  }));
}

// stillClock is a seen clock whose timers never fire, so no row is marked seen on a timer.
const stillClock: SeenClock = {
  now: () => now * 1000,
  setTimeout: () => 0,
  clearTimeout: () => {},
};

// fakeFetch answers each unary call with an empty message, and each WatchConversation call with a stream that never speaks,
// so the App's reads land and no call holds the test open.
async function fakeFetch(input: RequestInfo | URL, init?: RequestInit): Promise<Response> {
  const path = new URL(new Request(input, init).url).pathname;
  if (path.endsWith("/WatchConversation")) {
    return new Response(new ReadableStream<Uint8Array>(), {
      status: 200,
      headers: { "content-type": "application/connect+json" },
    });
  }
  return new Response("{}", { status: 200, headers: { "content-type": "application/json" } });
}

// paneOn is an invented pane on host, in a directory, whose conversation has been seen.
function paneOn(id: string, host: string): Pane {
  return create(PaneSchema, {
    id,
    host,
    session: "work",
    cwd: "/srv/app",
    claudeSession: `claude-${id}`,
    state: "done",
    summary: `pane ${id}`,
    changed: BigInt(now - 800),
    seen: BigInt(now - 800),
    orreryId: `conv-${id}`,
  });
}

// headlessOn is an invented headless session on host, in a directory, which has been seen.
function headlessOn(id: string, host: string): HeadlessSession {
  return create(HeadlessSessionSchema, {
    id,
    host,
    dir: "/srv/app",
    headline: `session ${id}`,
    state: "done",
    changed: BigInt(now - 800),
    seen: BigInt(now - 800),
  });
}

// mounted draws App over the fake transport at a wide width with rows, in a fresh DOM, and runs check on its container.
// App is unmounted and the DOM removed when check returns or throws, or as soon as the test ends if it times out first.
async function mounted(
  t: TestContext,
  rows: Row[],
  check: (container: HTMLElement) => void | Promise<void>,
): Promise<void> {
  mockTimers(t, ["setTimeout", "setInterval"]);
  const window = installTestDom();
  window.innerWidth = wideWidth;
  const clients = createClients(createTransport({ baseUrl: "https://orrery.test", fetch: fakeFetch }));
  const container = document.createElement("div");
  document.body.append(container);
  const teardown = teardownOnce(t.signal, async () => {
    await act(() => {
      render(null, container);
    });
    container.remove();
    await removeTestDom(window);
  });
  try {
    await act(() => {
      render(<App rows={rows} now={now} clients={clients} seenClock={stillClock} host={status} />, container);
    });
    await check(container);
  } finally {
    await teardown();
  }
}

// bandOf is the machine band of the conversation App draws in its reader, which must be drawn.
function bandOf(container: HTMLElement): HTMLElement {
  const band = container.querySelector<HTMLElement>('section[aria-label="reader"] .convo-head .machine-band');
  assert.ok(band !== null, "the conversation's machine band is drawn");
  return band;
}

test("HostMetersRestored: the machine band of a conversation on the controller draws the controller's entry stats, each with its label, value, bar and level", (t) =>
  mounted(t, rowsFrom([paneOn("%1", serving)], [], []), (container) => {
    assert.deepEqual(metersOf(bandOf(container)), [
      { label: "cpu", value: "12%", fill: "12%", level: "ok", series: "1" },
      { label: "ram", value: "44%", fill: "44%", level: "warn", series: "2" },
    ]);
  }));

test("HostMetersRestored: the machine band of a conversation on another host draws that host's own entry stats, not the controller's", (t) =>
  mounted(t, rowsFrom([paneOn("%2", "brine")], [], []), (container) => {
    assert.deepEqual(metersOf(bandOf(container)), [
      { label: "cpu", value: "71%", fill: "71%", level: "warn", series: "1" },
      { label: "ram", value: "19%", fill: "19%", level: "ok", series: "2" },
    ]);
  }));

test("HostMetersRestored: a headless session on another host draws that host's own entry stats in its band", (t) =>
  mounted(t, rowsFrom([], [], [headlessOn("sess-1", "brine")]), (container) => {
    assert.deepEqual(metersOf(bandOf(container)), [
      { label: "cpu", value: "71%", fill: "71%", level: "warn", series: "1" },
      { label: "ram", value: "19%", fill: "19%", level: "ok", series: "2" },
    ]);
  }));

test("HostMetersRestored: a page with no row, a row with no host, and a row on the serving host that no entry names draw the controller's first entry's stats", async () => {
  const den = create(HostStatusResponseSchema, {
    host: "den",
    hosts: [
      create(HostEntrySchema, {
        name: "box",
        reachable: true,
        stats: [{ label: "net", value: "1M", level: "ok" }],
      }),
    ],
  });
  const window = installTestDom();
  const container = document.createElement("div");
  try {
    for (const row of [null, rowsFrom([], [], [headlessOn("sess-2", "")])[0] ?? null]) {
      render(<PaneStrip host={stripHost(row, status)} band />, container);
      assert.deepEqual(
        metersOf(container).map((meter) => [meter.label, meter.value]),
        [
          ["cpu", "12%"],
          ["ram", "44%"],
        ],
        "the page or row with no host draws the controller's first entry's stats",
      );
    }
    render(<PaneStrip host={stripHost(rowsFrom([], [], [headlessOn("sess-3", "den")])[0] ?? null, den)} band />, container);
    assert.deepEqual(
      metersOf(container).map((meter) => [meter.label, meter.value]),
      [["net", "1M"]],
      "a row on the serving host that no entry names draws the first entry's stats",
    );
  } finally {
    render(null, container);
    await removeTestDom(window);
  }
});

test("HostMetersRestored: the hosts view draws each live host's entry stats as meters in series order, with label, value, bar and level", async () => {
  const window = installTestDom();
  const container = document.createElement("div");
  try {
    render(<HostsView status={status} now={now} />, container);
    const [halyard, brine] = container.querySelectorAll<HTMLElement>(".host-row");
    assert.ok(halyard !== undefined && brine !== undefined, "the hosts view draws halyard's and brine's rows");
    assert.deepEqual(metersOf(halyard), [
      { label: "cpu", value: "12%", fill: "12%", level: "ok", series: "1" },
      { label: "ram", value: "44%", fill: "44%", level: "warn", series: "2" },
    ]);
    assert.deepEqual(metersOf(brine), [
      { label: "cpu", value: "71%", fill: "71%", level: "warn", series: "1" },
      { label: "ram", value: "19%", fill: "19%", level: "ok", series: "2" },
    ]);
  } finally {
    render(null, container);
    await removeTestDom(window);
  }
});

test("HostMetersRestored: an offline host draws its offline words and no meters, in the hosts view and in a conversation's band", async (t) => {
  const window = installTestDom();
  const container = document.createElement("div");
  try {
    render(<HostsView status={status} now={now} />, container);
    const dock = container.querySelectorAll<HTMLElement>(".host-row")[2];
    assert.ok(dock !== undefined, "the hosts view draws dock's row");
    assert.equal(dock.getAttribute("data-state"), "unreachable", "dock draws as unreachable");
    assert.equal(dock.querySelector(".heard")?.textContent, "offline · never heard", "dock says it is offline");
    assertNone(dock.querySelector(".meter"), "dock draws no meters although its entry has stats");
  } finally {
    render(null, container);
    await removeTestDom(window);
  }
  await mounted(t, rowsFrom([paneOn("%3", "dock")], [], []), (drawn) => {
    const band = bandOf(drawn);
    assert.equal(band.querySelector(".heard")?.textContent, "offline · never heard", "the band says its host is offline");
    assertNone(band.querySelector(".meter"), "the band of an offline host draws no meters");
  });
});

test("HostMetersRestored: a host with no stats draws no meters, in the hosts view and in a conversation's band", async (t) => {
  const window = installTestDom();
  const container = document.createElement("div");
  try {
    render(<HostsView status={status} now={now} />, container);
    const lantern = container.querySelectorAll<HTMLElement>(".host-row")[3];
    assert.ok(lantern !== undefined, "the hosts view draws lantern's row");
    assert.equal(lantern.querySelector(".reach")?.textContent, "reachable", "lantern says it is reachable");
    assertNone(lantern.querySelector(".meter"), "lantern draws no meters, since its entry holds none");
  } finally {
    render(null, container);
    await removeTestDom(window);
  }
  await mounted(t, rowsFrom([paneOn("%4", "lantern")], [], []), (drawn) => {
    const band = bandOf(drawn);
    assert.deepEqual(
      [...band.querySelectorAll(".pane-strip-host .name")].map((name) => name.textContent),
      ["lantern"],
      "the band names lantern",
    );
    assertNone(band.querySelector(".meter"), "the band of a host with no stats draws no meters");
  });
});

test("HostMetersRestored: no meter labelled load or memory is drawn unless an entry's stats hold it", async () => {
  const withPercents = create(HostStatusResponseSchema, {
    host: serving,
    hosts: [
      create(HostEntrySchema, {
        name: serving,
        reachable: true,
        loadPercent: 50,
        memoryPercent: 60,
        stats: [{ label: "cpu", value: "12%", percent: 12, level: "ok" }],
      }),
      create(HostEntrySchema, { name: "brine", reachable: true, loadPercent: 41, memoryPercent: 72 }),
    ],
  });
  const window = installTestDom();
  const container = document.createElement("div");
  try {
    render(<HostsView status={withPercents} now={now} />, container);
    const rows = [...container.querySelectorAll<HTMLElement>(".host-row")];
    assert.deepEqual(
      rows.map((row) => metersOf(row).map((meter) => meter.label)),
      [["cpu"], []],
      "a host's meters are its stats alone, and a host whose entry holds none draws none",
    );
    const strip = stripHost(null, withPercents);
    render(<PaneStrip host={strip} band />, container);
    assert.deepEqual(
      metersOf(container).map((meter) => meter.label),
      ["cpu"],
      "a conversation's band draws the controller's stats alone",
    );
  } finally {
    render(null, container);
    await removeTestDom(window);
  }
});
