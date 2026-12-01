import assert from "node:assert/strict";
import { test } from "node:test";

import { create } from "@bufbuild/protobuf";
import { createRouterTransport } from "@connectrpc/connect";
import { render } from "preact";
import { act } from "preact/test-utils";

import { createClients } from "./client";
import {
  HostEntrySchema,
  type HostEntry,
  HostStatusResponseSchema,
  type HostStatusResponse,
  Picker,
  ProposeResponseSchema,
} from "./gen/orrery/v1/orrery_pb";
import { heardAgo, heardWords, hostOffline, inboxWords, liveHosts, sightOf } from "./hostreach";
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
  { age: 25, offline: false, words: "last heard 25 s ago", ago: "25 s ago" },
  { age: 59, offline: false, words: "last heard 59 s ago", ago: "59 s ago" },
  { age: 61, offline: true, words: "offline · last heard 1 min ago", ago: "1 min ago" },
  { age: 180, offline: true, words: "offline · last heard 3 min ago", ago: "3 min ago" },
];

test("HostsOffline sight: a host the server lists as reachable goes offline after 60 s unheard, and says it was last heard after 10 s", () => {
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
});

// startStarter mounts a Starter over the live hosts of status, with places as the answer Picker.Propose gives, in a fresh
// DOM. The DOM is removed when the test ends, or as soon as signal aborts first.
async function startStarter(
  signal: AbortSignal,
  places: { host: string; dir: string }[],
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
      router.service(Picker, {
        propose: async () => create(ProposeResponseSchema, { proposals: places }),
      });
    }),
  );
  try {
    await act(() => {
      render(
        <Starter
          clients={clients}
          hosts={liveHosts(status, now)}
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

// promptBox is the Starter's prompt field, which the drawing must hold.
function promptBox(container: HTMLElement): HTMLInputElement {
  const box = container.querySelector<HTMLInputElement>('input[aria-label="Prompt"]');
  assert.ok(box, "the Starter has its prompt field");
  return box;
}

// textOf is the text the container draws.
function textOf(container: HTMLElement): string {
  return container.textContent ?? "";
}

// ask types the prompt and presses ⏎ in it, which sends it to Picker.Propose.
async function ask(container: HTMLElement, text: string): Promise<void> {
  const box = promptBox(container);
  await act(() => {
    box.value = text;
    box.dispatchEvent(new Event("input", { bubbles: true }));
  });
  await act(() => {
    box.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true, cancelable: true }));
  });
}

test("HostsOffline sight: the starter offers a folder on a host heard 20 s before, and none on a host heard 90 s before", (t) =>
  startStarter(
    t.signal,
    [
      { host: "kelp", dir: "/work/old" },
      { host: "dock", dir: "/work/web" },
    ],
    async (container) => {
      await ask(container, "fix the flaky web test");
      await until(
        t.signal,
        () => container.querySelector('[role="listbox"]') !== null,
        "the proposals are listed",
        { step: () => act(turn) },
      );
      const folders = [...container.querySelectorAll<HTMLElement>('[role="listbox"] [role="option"] .t')].map(
        (folder) => folder.textContent,
      );
      assert.deepEqual(folders, ["/work/web"], "only the folder on the live host is proposed");
      const hosts = [...container.querySelectorAll<HTMLOptionElement>('select[aria-label="Host"] option')].map(
        (option) => option.value,
      );
      assert.deepEqual(hosts, ["box", "dock"], "the host choice lists only the live hosts");
      assert.equal(
        container.querySelector<HTMLInputElement>('input[aria-label="Folder"]')?.value,
        "/work/web",
        "the folder set is the live host's",
      );
      assert.equal(textOf(container).includes("/work/old"), false, "the offline host's folder is drawn nowhere");
    },
  ));

test("HostsOffline sight: the starter proposes no folder when the only one is on a host heard 90 s before", (t) =>
  startStarter(t.signal, [{ host: "kelp", dir: "/work/old" }], async (container) => {
    await ask(container, "fix the flaky web test");
    await until(
      t.signal,
      () => textOf(container).includes("No reachable host has a folder that fits this"),
      "the Starter says no host fits",
      { step: () => act(turn) },
    );
    assertNone(container.querySelector('[role="listbox"]'), "no proposal is listed");
    assert.equal(
      container.querySelector<HTMLInputElement>('input[aria-label="Folder"]')?.value,
      "",
      "no folder is set",
    );
    assert.equal(textOf(container).includes("/work/old"), false, "the offline host's folder is drawn nowhere");
  }));
