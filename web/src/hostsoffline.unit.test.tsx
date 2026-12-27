import assert from "node:assert/strict";
import { test } from "node:test";

import { create } from "@bufbuild/protobuf";
import { createRouterTransport } from "@connectrpc/connect";
import { render } from "preact";
import { act } from "preact/test-utils";

import { createClients } from "./client";
import {
  Host,
  HostEntrySchema,
  type HostEntry,
  HostStatusResponseSchema,
  type HostStatusResponse,
} from "./gen/orrery/v1/orrery_pb";
import { heardAgo, heardWords, hostOffline, hostsToChoose, inboxWords, liveHosts, sightOf } from "./hostreach";
import { Starter } from "./starter";
import { assertNone, installTestDom, removeTestDom, teardownOnce } from "./testdom";
import { turn, until } from "./testwait";

// Each test's name carries the token HostsOffline sight: the judgement draws on its own, against a fixed clock.

// now is the page's clock as unix seconds, fixed for every test. later is an hour on, read against the same entries.
const now = 1_790_000_000;
const later = now + 3600;

// HostInit is the parts of a host's entry a test sets. A host is reachable and never heard unless it says otherwise.
interface HostInit {
  name: string;
  reachable?: boolean;
  heard?: number;
  inboxQueued?: number;
  inboxOldestAge?: number;
  waiting?: boolean;
  folders?: string[];
}

// entry is the HostEntry the server would list for init, with heard and the inbox age as unix seconds and seconds.
function entry(init: HostInit): HostEntry {
  return create(HostEntrySchema, {
    name: init.name,
    reachable: init.reachable ?? true,
    heard: BigInt(init.heard ?? 0),
    inboxQueued: init.inboxQueued ?? 0,
    inboxOldestAge: BigInt(init.inboxOldestAge ?? 0),
    waiting: init.waiting ?? false,
    folders: init.folders ?? [],
  });
}

// status is an invented status: box is the controller, never heard and live; dock was heard 20 s before now; kelp was
// heard 90 s before now while the server still lists it reachable; brine does not answer.
const status: HostStatusResponse = create(HostStatusResponseSchema, {
  host: "box",
  hosts: [
    entry({ name: "box" }),
    entry({ name: "dock", heard: now - 20 }),
    entry({ name: "kelp", heard: now - 90 }),
    entry({ name: "brine", reachable: false }),
  ],
});

// ageCases are a host heard the given seconds before now, with the judgement and the words the page draws for it.
const ageCases = [
  { age: 5, offline: false, words: "", ago: "5 s ago" },
  { age: 25, offline: false, words: "", ago: "25 s ago" },
  { age: 59, offline: false, words: "", ago: "59 s ago" },
  { age: 61, offline: true, words: "offline · last heard 1 min ago", ago: "1 min ago" },
  { age: 180, offline: true, words: "offline · last heard 3 min ago", ago: "3 min ago" },
];

test("HostsOffline sight: a host the server lists as reachable goes offline after 60 s unheard, and says when it was last heard only once offline", () => {
  for (const { age, offline, words, ago } of ageCases) {
    const host = entry({ name: "dock", heard: now - age });
    assert.equal(hostOffline(host, now), offline, `offline judgement at ${age} s since heard`);
    assert.equal(heardWords(host, now), words, `heard words at ${age} s since heard`);
    assert.equal(heardAgo(now - age, now), ago, `heard ago at ${age} s since heard`);
  }
});

test("HostsOffline sight: the same host read at a later clock is offline, and says how long ago it was last heard then", () => {
  const host = entry({ name: "dock", heard: now - 5 });
  assert.equal(hostOffline(host, now), false, "live at the first clock");
  assert.equal(hostOffline(host, later), true, "offline at the later clock");
  assert.equal(heardWords(host, later), "offline · last heard 1 h ago", "the words read the later age");
});

test("HostsOffline sight: a host never heard is offline when it does not answer, and the controller's own entry is live", () => {
  const silent = entry({ name: "brine", reachable: false });
  assert.equal(hostOffline(silent, now), true, "an unreachable host never heard is offline");
  assert.equal(heardWords(silent, later), "offline · never heard", "it says it was never heard");
  const controller = entry({ name: "box" });
  assert.equal(hostOffline(controller, now), false, "the controller is live");
  assert.equal(hostOffline(controller, later), false, "the controller stays live on a later clock");
  assert.equal(heardWords(controller, later), "", "the controller says nothing of when it was heard");
});

test("HostsOffline sight: an undefined entry is not offline and says nothing", () => {
  assert.equal(hostOffline(undefined, now), false);
  assert.equal(heardWords(undefined, now), "");
  assert.equal(inboxWords(undefined, now), "");
});

test("HostsOffline sight: heardAgo reads whole units, and a heard later than now as 0 s", () => {
  assert.equal(heardAgo(now - 59, now), "59 s ago");
  assert.equal(heardAgo(now - 60, now), "1 min ago");
  assert.equal(heardAgo(now - 3599, now), "59 min ago");
  assert.equal(heardAgo(now - 3600, now), "1 h ago");
  assert.equal(heardAgo(now - 86399, now), "23 h ago");
  assert.equal(heardAgo(now - 86400, now), "1 d ago");
  assert.equal(heardAgo(now + 10, now), "0 s ago");
});

test("HostsOffline sight: inboxWords names the queued count and the oldest age while a live host is waiting, and nothing otherwise", () => {
  const waiting = (inboxOldestAge: number) =>
    entry({ name: "dock", heard: now - 5, waiting: true, inboxQueued: 3, inboxOldestAge });
  assert.equal(inboxWords(waiting(120), now), "inbox 3 · oldest 2 min", "a live waiting host names its inbox");
  assert.equal(inboxWords(waiting(45), now), "inbox 3 · oldest 45 s", "an age under a minute is in seconds");
  assert.equal(inboxWords(waiting(7200), now), "inbox 3 · oldest 2 h", "an age under a day is in hours");
  assert.equal(inboxWords(waiting(172800), now), "inbox 3 · oldest 2 d", "an older age is in days");
  const idle = entry({ name: "dock", heard: now - 5, waiting: false, inboxQueued: 3, inboxOldestAge: 120 });
  assert.equal(inboxWords(idle, now), "", "a host that is not waiting says nothing");
  const offline = entry({ name: "dock", heard: now - 180, waiting: true, inboxQueued: 3, inboxOldestAge: 120 });
  assert.equal(inboxWords(offline, now), "", "an offline host says nothing of its inbox");
});

test("HostsOffline sight: sightOf maps each listed host to its entry, and a null status lists none", () => {
  const sight = sightOf(status);
  assert.equal(sight.size, 4, "every listed host is mapped");
  assert.equal(sight.get("dock")?.name, "dock", "a listed host maps to its entry");
  assert.equal(sightOf(null).size, 0, "a null status maps no host");
});

test("HostsOffline sight: liveHosts names the listed hosts live at the clock, in the order listed, and drops one that has gone quiet", () => {
  assert.deepEqual(liveHosts(status, now), ["box", "dock"], "kelp was heard 90 s before, and brine does not answer");
  assert.deepEqual(liveHosts(status, later), ["box"], "dock has gone quiet on a later clock");
  assert.deepEqual(liveHosts(null, now), [], "a null status names none");
  assert.deepEqual(hostsToChoose(status, now).map(({ name, offline }) => [name, offline]),
    [["box", false], ["dock", false], ["kelp", true], ["brine", true]], "the choices keep the offline hosts and mark them");
});

// startStarter mounts a Starter over the live hosts of status, with folders as what Host.Status lists for each host, in a
// fresh DOM. The DOM is removed when the test ends, or as soon as signal aborts first.
async function startStarter(
  signal: AbortSignal,
  folders: Record<string, string[]>,
  check: (container: HTMLElement) => Promise<void>,
): Promise<void> {
  const window = installTestDom();
  const container = document.createElement("div");
  document.body.append(container);
  const teardown = teardownOnce(signal, async () => {
    await act(() => {
      render(null, container);
    });
    container.remove();
    await removeTestDom(window);
  });
  const clients = createClients(
    createRouterTransport((router) => {
      router.service(Host, {
        status: async () =>
          create(HostStatusResponseSchema, {
            host: status.host,
            hosts: status.hosts.map((host) => ({ ...host, folders: folders[host.name] ?? [] })),
          }),
      });
    }),
  );
  try {
    await act(() => {
      render(
        <Starter
          clients={clients}
          hosts={liveHosts(status, now)}
          defaultHost={status.defaultHost || status.host}
          sheet={false}
          onStarted={() => {}}
          onClose={() => {}}
        />,
        container,
      );
    });
    await check(container);
  } finally {
    await teardown();
  }
}

// folderBox is the Starter's folder field, which the drawing must hold.
function folderBox(container: HTMLElement): HTMLInputElement {
  const box = container.querySelector<HTMLInputElement>('input[aria-label="Folder"]');
  assert.ok(box, "the Starter has its folder field");
  return box;
}

// textOf is the text the container draws.
function textOf(container: HTMLElement): string {
  return container.textContent ?? "";
}

// hostChoices are the hosts the Starter's host field lists.
function hostChoices(container: HTMLElement): string[] {
  return [...container.querySelectorAll<HTMLOptionElement>('select[aria-label="Host"] option')].map((option) => option.value);
}

// offered are the folders the Starter lists.
function offered(container: HTMLElement): (string | null)[] {
  return [...container.querySelectorAll('[role="listbox"] [role="option"]')].map((option) => option.getAttribute("aria-label"));
}

// pickHost chooses the host name in the Starter's host field.
async function pickHost(container: HTMLElement, name: string): Promise<void> {
  const select = container.querySelector<HTMLSelectElement>('select[aria-label="Host"]');
  assert.ok(select, "the Starter has its host field");
  await act(() => {
    select.value = name;
    select.dispatchEvent(new Event("change", { bubbles: true }));
  });
}

// search types text in the Starter's folder field.
async function search(container: HTMLElement, text: string): Promise<void> {
  const box = folderBox(container);
  await act(() => {
    box.value = text;
    box.dispatchEvent(new Event("input", { bubbles: true }));
  });
}

test("HostsOffline sight: the starter offers a folder on a host heard 20 s before, and none on a host heard 90 s before", (t) =>
  startStarter(t.signal, { kelp: ["/work/old"], dock: ["/work/web"] }, async (container) => {
    assert.deepEqual(hostChoices(container), ["", "box", "dock"], "the host choice offers default and live hosts");
    await pickHost(container, "dock");
    await search(container, "work");
    await until(t.signal, () => offered(container).length > 0, "the folders are listed", { step: () => act(turn) });
    assert.deepEqual(offered(container), ["/work/web"], "only the folder on the live host is offered");
    assert.equal(textOf(container).includes("old"), false, "the offline host's folder is drawn nowhere");
  }));

test("HostsOffline sight: the starter offers no folder for a search only a host heard 90 s before could answer", (t) =>
  startStarter(t.signal, { kelp: ["/work/old"], box: ["/srv/live"] }, async (container) => {
    // The controller's own folder shows that the status was read before the search for the offline host's.
    await search(container, "live");
    await until(t.signal, () => offered(container).length > 0, "the status is read", { step: () => act(turn) });
    for (const name of hostChoices(container)) {
      await pickHost(container, name);
      await search(container, "work");
      assertNone(container.querySelector('[role="listbox"]'), `no folder is listed on ${name}`);
      assert.equal(
        textOf(container).includes("Choose a directory or enter an absolute path."),
        true,
        `the Starter asks for a folder on ${name}`,
      );
      assert.equal(textOf(container).includes("old"), false, `the offline host's folder is drawn nowhere on ${name}`);
    }
  }));
