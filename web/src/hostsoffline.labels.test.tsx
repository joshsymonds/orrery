import assert from "node:assert/strict";
import { test } from "node:test";

import { create } from "@bufbuild/protobuf";
import { type JSX, render } from "preact";

import { Dir } from "./dir";
import { type HostEntry, HostEntrySchema, type HostStatusResponse, HostStatusResponseSchema } from "./gen/orrery/v1/orrery_pb";
import { HostsView } from "./hostsview";
import { PaneStrip } from "./strip";
import { assertNone, installTestDom, removeTestDom } from "./testdom";
import type { Project } from "./tree";

// Each test's name carries the token HostsOffline labels: the labels draw on a fake clock, so no test reads the wall clock or
// runs a timer of its own. now is that clock, in unix seconds, and each test moves it by redrawing.
const now = 1_790_000_000;

// meters are the stats of a host's entry, as the status gives them: a load and a memory. Each host's entry carries them, and a
// strip's band draws them as its meters.
const meters = [
  { label: "load", value: "12%", level: "ok" },
  { label: "memory", value: "40%", level: "ok" },
];

// HostInit is the parts of a host's entry a test sets: its name, whether the server lists it reachable, how many seconds
// before now it was heard, and how much of its inbox it holds.
interface HostInit {
  name: string;
  reachable: boolean;
  heardAgo?: number;
  inboxQueued?: number;
  inboxOldestAge?: number;
}

// hostEntry is the HostEntry the server would list for init, with heard as unix seconds, the inbox's age in seconds, and the
// same stats for every host. A host with no heardAgo has never been heard.
function hostEntry(init: HostInit): HostEntry {
  return create(HostEntrySchema, {
    name: init.name,
    reachable: init.reachable,
    stats: meters,
    heard: BigInt(init.heardAgo === undefined ? 0 : now - init.heardAgo),
    inboxQueued: init.inboxQueued ?? 0,
    inboxOldestAge: BigInt(init.inboxOldestAge ?? 0),
    waiting: (init.inboxQueued ?? 0) > 0,
  });
}

// hosts is an invented status: halyard was heard 5 s before now, brine 25 s before and sextant 3 min before, so the server
// lists sextant as not reachable.
const hosts: HostStatusResponse = create(HostStatusResponseSchema, {
  host: "halyard",
  hosts: [
    hostEntry({ name: "halyard", reachable: true, heardAgo: 5 }),
    hostEntry({ name: "brine", reachable: true, heardAgo: 25 }),
    hostEntry({ name: "sextant", reachable: false, heardAgo: 180 }),
  ],
});

// stale is a host the server still lists as reachable, heard 3 min before now: the page judges it offline on its clock
// alone.
const stale = hostEntry({ name: "sextant", reachable: true, heardAgo: 180 });

// noop is a press that does nothing.
const noop = () => {};

// drawn renders element into a fresh DOM and runs check on its container. check may redraw the container at a later clock
// with the element it is given, which is how a test moves now on.
async function drawn(
  element: JSX.Element,
  check: (container: HTMLElement, redraw: (next: JSX.Element) => void) => void,
): Promise<void> {
  const window = installTestDom();
  const container = document.createElement("div");
  try {
    render(element, container);
    check(container, (next) => render(next, container));
  } finally {
    render(null, container);
    await removeTestDom(window);
  }
}

// one returns the first element under root that matches selector, which root must hold.
function one(root: ParentNode, selector: string): HTMLElement {
  const found = root.querySelector<HTMLElement>(selector);
  assert.ok(found !== null, `no element matches ${selector}`);
  return found;
}

// rowsOf is the host rows a drawing holds, in order.
function rowsOf(container: ParentNode): HTMLElement[] {
  return [...container.querySelectorAll<HTMLElement>(".host-row")];
}

// textOf is the text of the first element under row that matches selector, which row must hold.
function textOf(row: HTMLElement, selector: string): string {
  return one(row, selector).textContent ?? "";
}

test("HostsOffline labels: the hosts view says when an offline host was last heard and nothing of a live one's hearing, and the host heard 25 s ago turns offline once the clock is 40 s on", () =>
  drawn(<HostsView status={hosts} now={now} />, (container, redraw) => {
    const [halyard, brine, sextant] = rowsOf(container);
    assertNone(halyard.querySelector(".heard"), "a host heard 5 s ago says nothing of its hearing");
    assert.equal(halyard.getAttribute("data-state"), "reachable");
    assertNone(brine.querySelector(".heard"), "a live host heard 25 s ago says nothing of its hearing");
    assert.equal(brine.getAttribute("data-state"), "reachable", "a host heard 25 s ago is live");
    assert.equal(brine.querySelectorAll(".meter").length, 2, "a live host draws its meters");
    assert.equal(textOf(sextant, ".heard"), "offline · last heard 3 min ago", "a host heard 3 min ago is offline and says so");
    assert.equal(sextant.getAttribute("data-state"), "unreachable", "an offline host draws the dashed glyph");
    assertNone(sextant.querySelector(".meter"), "an offline host draws no meters");

    redraw(<HostsView status={hosts} now={now + 40} />);
    const later = rowsOf(container);
    assertNone(later[0].querySelector(".heard"), "the host heard 5 s ago is 45 s unheard, live, and says nothing of it");
    assert.equal(later[1].getAttribute("data-state"), "unreachable", "the host heard 25 s ago is 65 s unheard, so it turns offline");
    assert.equal(textOf(later[1], ".heard"), "offline · last heard 1 min ago", "it says when it was last heard");
    assert.equal(later[1].querySelector(".heard")?.classList.contains("offline"), true, "its words are marked offline");
    assertNone(later[1].querySelector(".meter"), "an offline host draws no meters");
  }));

test("HostsOffline labels: a waiting host's label says its inbox, 'inbox 3 · oldest 2 min', and an offline host draws no inbox", () => {
  const waiting = create(HostStatusResponseSchema, {
    host: "halyard",
    hosts: [
      hostEntry({ name: "lantern", reachable: true, heardAgo: 5, inboxQueued: 3, inboxOldestAge: 120 }),
      hostEntry({ name: "kelp", reachable: false, heardAgo: 180, inboxQueued: 3, inboxOldestAge: 120 }),
    ],
  });
  return drawn(<HostsView status={waiting} now={now} />, (container) => {
    const [lantern, kelp] = rowsOf(container);
    assert.equal(lantern.getAttribute("data-state"), "reachable", "a waiting host that is heard is live");
    assert.equal(textOf(lantern, ".inbox-backlog"), "inbox 3 · oldest 2 min", "the label says how much of its inbox waits, and how old the oldest is");
    assertNone(kelp.querySelector(".inbox-backlog"), "a host offline on the clock says nothing of its inbox");
  });
});

test("A busy host leaves the directory name and path readable without queue diagnostics", () => {
  const project: Project = {
    key: "dock|/src/orrery", dir: "/src/orrery", name: "orrery", path: "/src/orrery", host: "dock", convos: [], ended: [],
  };
  const entry = hostEntry({ name: "dock", reachable: true, heardAgo: 5, inboxQueued: 321, inboxOldestAge: 120 });
  return drawn(
    <Dir project={project} folded={false} waiting={0} endedOpen={false} onFold={noop} onEnded={noop}
      entry={entry} now={now} ended={null}>{null}</Dir>,
    (container) => {
      const head = one(container, ".dir-head");
      assert.equal(textOf(head, ".project-name"), "orrery");
      assert.equal(textOf(head, ".path"), "/src/orrery");
      assert.equal(textOf(head, ".dir-host .name"), "dock");
      assertNone(head.querySelector(".inbox-backlog"));
    },
  );
});

test("HostsOffline labels: a card head names its offline host beside it, 'offline · last heard 3 min ago'", () => {
  const project: Project = {
    key: "sextant|/work/app",
    dir: "/work/app",
    name: "app",
    path: "~/work/app",
    host: "sextant",
    convos: [],
    ended: [],
  };
  return drawn(
    <Dir
      project={project}
      folded={false}
      waiting={0}
      endedOpen={false}
      onFold={noop}
      onEnded={noop}
      entry={stale}
      now={now}
      ended={null}
    >
      {null}
    </Dir>,
    (container) => {
      const label = one(container, ".dir-head .host-label.heading");
      assert.equal(label.querySelector(".name")?.textContent, "sextant", "the head names the host");
      const words = label.nextElementSibling;
      assert.equal(words?.textContent, "offline · last heard 3 min ago", "the head says when the host was last heard");
      assert.equal(words?.classList.contains("offline"), true, "the words are marked offline");
    },
  );
});

test("HostsOffline labels: the conversation strip of an offline host names it with its offline words and draws no meters, and a live host's strip draws its meters and no hearing words", async () => {
  await drawn(<PaneStrip host={{ host: "sextant", stats: meters }} band entry={stale} now={now} />, (container) => {
    const band = one(container, ".machine-band");
    assert.equal(textOf(band, ".pane-strip-host .heard"), "offline · last heard 3 min ago", "the strip says when its host was last heard");
    assertNone(band.querySelector(".meter"), "a strip of an offline host draws no meters");
  });
  await drawn(<PaneStrip host={{ host: "brine", stats: meters }} band entry={hosts.hosts[1]} now={now} />, (container) => {
    const band = one(container, ".machine-band");
    assertNone(band.querySelector(".pane-strip-host .heard"), "a live host's strip says nothing of when it was last heard");
    assert.equal(band.querySelectorAll(".meter").length, 2, "a live host's strip draws its meters");
  });
});
