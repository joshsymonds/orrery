import assert from "node:assert/strict";
import { test, type TestContext } from "node:test";

import { create } from "@bufbuild/protobuf";
import { render } from "preact";
import { act } from "preact/test-utils";

import { App } from "./app";
import { createFixtureTransport } from "./fixtures/transport";
import { makeRun, makeSchedule, type SchedulesFake } from "./fixtures/schedules";
import { emptySlices, type Slices } from "./fixtures/slices";
import { HostStatusResponseSchema } from "./gen/orrery/v1/orrery_pb";
import type { SchedulesCreateRequest } from "./gen/orrery/v1/schedules_pb";
import type { Address } from "./router";
import type { Row } from "./rows";
import { assertNone, installTestDom, removeTestDom, teardownOnce } from "./testdom";
import { until } from "./testwait";

const here = "/home/owner/code/lighthouse";
const now = Date.parse("2026-11-14T14:41:00Z") / 1000;

function row(id: string, init: Partial<Row> = {}): Row {
  return {
    key: `session:${id}`, id, archiveId: id, archiveKind: "headless", kind: "session", label: id, project: here, host: "halyard",
    harness: "claude", model: "opus", state: "done", summary: "", question: "", questionHash: "", tool: "", changed: 1, seen: 1,
    unseen: false, archived: false, putOff: false, ...init,
  };
}

interface Mounted {
  root: HTMLElement;
  schedules: SchedulesFake;
  reports: Address[];
  shows: (selector: string, words?: string) => Promise<HTMLElement>;
  press: (selector: string, words?: string) => Promise<void>;
  type: (label: string, value: string) => Promise<void>;
}

// withApp mounts App fresh, with no address, over the rows and slices: nothing is remembered from an earlier page.
// The host brine is configured and offline.
async function withApp(t: TestContext, rows: Row[], slices: Partial<Slices>, check: (mounted: Mounted) => Promise<void>, address?: Address): Promise<void> {
  const window = installTestDom();
  const root = document.createElement("div");
  document.body.append(root);
  const { clients, schedules } = createFixtureTransport({ ...emptySlices, ...slices });
  const host = create(HostStatusResponseSchema, { host: "halyard", hosts: [{ name: "halyard", reachable: true }, { name: "brine" }] });
  const teardown = teardownOnce(t.signal, async () => {
    await act(() => render(null, root));
    await removeTestDom(window);
  });
  const step = () => act(() => new Promise<void>((resolve) => setTimeout(resolve, 1)));
  const find = (selector: string, words = "") =>
    [...root.querySelectorAll<HTMLElement>(selector)].find((node) => node.closest("[hidden]") === null && node.textContent.includes(words));
  const shows = async (selector: string, words = "") => {
    await until(t.signal, () => find(selector, words) !== undefined, `${selector} ${words}`, { step });
    return find(selector, words)!;
  };
  const reports: Address[] = [];
  try {
    await act(() => render(
      <App address={address} rows={rows} now={now} clients={clients} onAddress={(address) => reports.push(address)}
        host={host} />, root));
    await check({
      root, schedules, reports, shows,
      press: async (selector, words) => {
        const node = await shows(selector, words);
        await act(() => {
          if (node.getAttribute("type") === "submit") node.closest("form")!.dispatchEvent(new Event("submit", { bubbles: true, cancelable: true }));
          else node.click();
        });
      },
      type: async (label, value) => {
        const field = await shows(`[aria-label="${label}"]`) as HTMLInputElement;
        await act(() => {
          field.value = value;
          field.dispatchEvent(new Event("input", { bubbles: true }));
        });
      },
    });
  } finally {
    await teardown();
  }
}

test("a fresh page finds and manages a project's schedules after its last conversation was archived, apart from another project's", async (t) => {
  const schedules = [
    makeSchedule({ id: "mine", title: "Evaluate caching experiment", overrides: { host: "brine" } }),
    makeSchedule({ id: "other", title: "Tide report", project: { host: "halyard", dir: "/home/owner/code/tidepool" } }),
    makeSchedule({ id: "far", title: "Same path, other host", project: { host: "brine", dir: here } }),
  ];
  await withApp(t, [row("creator", { archived: true })], { schedules }, async ({ root, shows, press }) => {
    await shows('.dir[aria-label="tidepool"] [data-scheduled]');
    assert.equal(root.querySelectorAll('.dir[aria-label="lighthouse"]').length, 2, "one path on two hosts is two projects");
    await press('.dir[aria-label="lighthouse"] [data-scheduled]');
    const page = await shows('section.read.project');
    const titles = () => [...page.querySelectorAll(".job .t")].map((node) => node.textContent);
    const mine = titles()[0] === "Evaluate caching experiment";
    if (!mine) await act(() => root.querySelectorAll<HTMLElement>('.dir[aria-label="lighthouse"] [data-scheduled]')[1].click());
    assert.deepEqual(titles(), ["Evaluate caching experiment"]);
    await press("section.project .job > .pc-row");
    assert.ok(page.textContent.includes("brine · chosen for this schedule"));
    await press("section.project button", "Pause");
    await shows("section.project button", "Resume");
    await press('.dir[aria-label="tidepool"] [data-scheduled]');
    await shows("section.project .job .t", "Tide report");
    assert.deepEqual([...root.querySelectorAll("section.project .job .end .id")].map((node) => node.textContent), ["in 10d"]);
  });
});

test("a run opens its own conversation, from the inbox and from the archived list", async (t) => {
  const latestRun = makeRun({ number: 2n, session: "fresh", title: "Second" });
  const schedules = [makeSchedule({ id: "weekly", runCount: 2n, latestRun })];
  const scheduleRuns = { weekly: [latestRun, makeRun({ number: 1n, session: "old", title: "First" })] };
  const rows = [row("decoy"), row("fresh"), row("old", { archived: true })];
  await withApp(t, rows, { schedules, scheduleRuns }, async ({ press, reports, shows }) => {
    for (const [session, view] of [["fresh", "inbox"], ["old", "archived"]] as const) {
      if (view === "archived") await press('.dir[aria-label="lighthouse"] button.proj');
      else await press("[data-scheduled]");
      if (view === "inbox") await press("section.project .job > .pc-row");
      await press(`section.project li[data-session="${session}"] button`);
      await until(t.signal, () => {
        const shown = reports.at(-1);
        return shown?.view === view && shown.entry?.kind === "session" && shown.entry.id === session;
      }, `the address naming ${session}`, { step: () => act(() => new Promise<void>((resolve) => setTimeout(resolve, 1))) });
    }
    await shows(".list");
  });
});

test("a conversation schedules work that inherits from it, and the page then shows the resolved time", async (t) => {
  await withApp(t, [row("creator")], {}, async ({ root, schedules, press, type, shows }) => {
    await press(".btn.more");
    await press('.head-menu [role="menuitem"]', "Schedule work");
    await shows('[aria-label="Host"] option[value="brine"]', "brine (offline)");
    await type("Title", "Evaluate caching experiment");
    await type("Prompt", "Read the dashboard and recommend.");
    await type("From now", "10d");
    await press('[role="dialog"] button[type="submit"]');
    const page = await shows("section.read.project .job-body");
    assertNone(root.querySelector('[role="dialog"]'), "the form is shut");
    // The fixture's schedule carries the constant time and inheritance, so the request is what shows the creator is right.
    const made = schedules.calls.filter(({ method }) => method === "create").map(({ request }) => request as SchedulesCreateRequest);
    assert.deepEqual(made.map(({ creator, project }) => [creator, project?.host, project?.dir]), [["creator", "halyard", here]]);
    assert.ok(page.textContent.includes("Tue 2026-11-24 14:41 UTC"));
    assert.ok(page.textContent.includes("halyard · inherited"));
    await shows('.dir[aria-label="lighthouse"] [data-scheduled]');
  });
});

test("a project whose schedules are over is found under Archived", async (t) => {
  await withApp(t, [], { schedules: [makeSchedule({ id: "one", title: "Done once", status: "completed", nextRun: 0n })] }, async ({ root, press, shows }) => {
    assertNone(root.querySelector(".dir"));
    await press(".inbox-foot button", "Archived");
    await press("[data-scheduled]", "1 finished schedule");
    await press("section.project .fold-line", "1 finished");
    await shows("section.project .job .t", "Done once");
  });
});

test("a tmux conversation schedules work in its project with the defaults, since only a headless one passes on its selection", async (t) => {
  const pane = row("orrery-id", { key: "pane:halyard:%3", id: "%3", kind: "pane", archiveKind: "session", harness: undefined, model: undefined });
  await withApp(t, [pane], {}, async ({ root, press, type, shows }) => {
    await press(".btn.more");
    await press('.head-menu [role="menuitem"]', "Schedule work");
    await shows('[role="dialog"]', "Default: halyard");
    await shows('[role="dialog"] .inote', "Orrery cannot see which harness and model a tmux conversation runs");
    await type("Title", "Report");
    await type("Prompt", "Report.");
    await type("From now", "10d");
    await press('[role="dialog"] button[type="submit"]');
    const page = await shows("section.read.project .job-body");
    assertNone(root.querySelector('[role="dialog"]'), "the form is shut");
    assert.ok(page.textContent.includes("halyard · default"));
  });
});

test("A mapped project schedules from its working checkout and keeps the schedule on the same card", async t => {
  await withApp(t, [
    row("work", {repositoryId:"opaque"}),
    row("ship", {repositoryId:"opaque", serviceRole:"shipper", host:"brine", project:"/elsewhere/lighthouse"}),
  ], {}, async ({root, schedules, press, type, shows}) => {
    await press("button.proj");
    await press('section.read.project button', "Schedule");
    await type("Title", "Check");
    await type("Prompt", "Read dashboard");
    await type("From now", "10d");
    await press('[role="dialog"] button[type="submit"]');
    await shows(".dir [data-scheduled]");
    const made = schedules.calls.filter(({method}) => method === "create").map(({request}) => request as SchedulesCreateRequest);
    assert.deepEqual(made.map(({creator, project}) => [creator, project?.host, project?.dir]), [["","halyard",here]]);
    assert.equal(root.querySelectorAll(".dir").length, 1);
    assert.ok(root.querySelector('section.read.project [data-key="session:ship"]'));
  });
});

test("A schedule shows its actual directory alongside work elsewhere on the same repository", async t => {
  const project = { host: "halyard", dir: here };
  const schedules = [makeSchedule({ id: "local", project, inherited: project })];
  await withApp(t, [
    row("older", { repositoryId: "opaque", started: 1 }),
    row("newer", { repositoryId: "opaque", started: 2, project: "/other/lighthouse" }),
  ], { schedules }, async ({ press, shows }) => {
    await press("[data-scheduled]");
    await press("section.project .job > .pc-row");
    const facts = await shows(".job-facts");
    assert.ok(facts.textContent.includes(here), facts.textContent);
  });
});

test("Scheduling from the Shipper's directory returns to that checkout after save", async t => {
  const dir = "/controller/app";
  await withApp(t, [
    row("work", { repositoryId: "opaque", started: 1 }),
    row("ship", { repositoryId: "opaque", serviceRole: "shipper", project: dir }),
  ], {}, async ({ press, shows, type }) => {
    await press(".convo-head button", "app");
    assert.equal((await shows(".proj-head .path")).textContent, dir);
    await press("section.read.project button", "Schedule");
    await type("Title", "Review");
    await type("Prompt", "Check results");
    await type("From now", "10d");
    await press('[role="dialog"] button[type="submit"]');
    await shows(".job-body");
    assert.equal((await shows(".proj-head .path")).textContent, dir);
  });
});

test("Opening the card from an older remote conversation keeps that working checkout", async t => {
  await withApp(t, [
    row("remote", { repositoryId: "opaque", started: 1, host: "brine", project: "/remote/lighthouse" }),
    row("newer", { repositoryId: "opaque", started: 2 }),
    row("ship", { repositoryId: "opaque", serviceRole: "shipper", project: "/controller/app" }),
  ], {}, async ({ press, shows }) => {
    await press('.dir [data-key="session:remote"]');
    await press("button.proj");
    assert.equal((await shows(".proj-head .path")).textContent, "/remote/lighthouse");
  });
});

test("a saved checkout address still opens its schedule after repository discovery", async (t) => {
  const work = row("talk", { host: "brine", repositoryId: "mapped" });
  const schedule = makeSchedule({ id: "pending", title: "Still here", project: { host: work.host, dir: here } });
  await withApp(t, [work], { schedules: [schedule] }, async ({ shows }) => {
    await shows("section.project .job .t", "Still here");
  }, { view: "inbox", entry: { kind: "project", key: "brine|" + here } });
});

test("a fresh page puts a verified sibling schedule on its remote Shipper after the only pane closes", async (t) => {
  const host = "brine";
  const project = "/work/app";
  const shipper = row("Shipper", { host, project, serviceRole: "shipper", repositoryId: "remote" });
  const schedules = ["topic", "independent"].map(id =>
    makeSchedule({ id, primaryDir: id === "topic" ? project : "", project: { host, dir: project + ".worktrees/" + id } }));
  await withApp(t, [shipper], { schedules }, async ({ root, shows, press, schedules: service }) => {
    await shows('.dir[aria-label="independent"] [data-scheduled]');
    assert.equal(service.calls.filter(call => call.method === "list").length, 1, "recover all project memberships in the inventory read");
    assertNone(root.querySelector('.dir[aria-label="topic"]'), "the linked checkout has no separate card");
    await press('.dir[aria-label="app"] [data-scheduled]');
    await shows("section.project .job .t", "topic");
    assert.deepEqual([...root.querySelectorAll("section.project .job .t")].map(node => node.textContent), ["topic"]);
  });
});
