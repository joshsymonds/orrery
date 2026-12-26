import assert from "node:assert/strict";
import { test, type TestContext } from "node:test";

import type { Transport } from "@connectrpc/connect";
import { render } from "preact";
import { act } from "preact/test-utils";

import { App } from "./app";
import { createClients } from "./client";
import { createFixtureTransport } from "./fixtures/transport";
import { makeRun, makeSchedule } from "./fixtures/schedules";
import { emptySlices, type Slices } from "./fixtures/slices";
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

// Sent is a unary call the page made: its procedure, as "orrery.v1.Schedules/Create", and its request.
interface Sent {
  procedure: string;
  request: unknown;
}

// recording passes each unary call on to inner and keeps it in sent, so a test can see what the page asked for.
function recording(inner: Transport, sent: Sent[]): Transport {
  return {
    unary: (method, signal, timeoutMs, header, input, contextValues) => {
      sent.push({ procedure: `${method.parent.typeName}/${method.name}`, request: input });
      return inner.unary(method, signal, timeoutMs, header, input, contextValues);
    },
    stream: (method, signal, timeoutMs, header, input, contextValues) =>
      inner.stream(method, signal, timeoutMs, header, input, contextValues),
  };
}

interface Mounted {
  root: HTMLElement;
  reports: Address[];
  shows: (selector: string, words?: string) => Promise<HTMLElement>;
  press: (selector: string, words?: string) => Promise<void>;
  type: (label: string, value: string) => Promise<void>;
}

// withApp mounts App fresh, with no address, over the rows and slices: nothing is remembered from an earlier page.
// When sent is given, the page's calls are recorded there. The page is then given clients made over the recording transport.
async function withApp(
  t: TestContext,
  rows: Row[],
  slices: Partial<Slices>,
  check: (mounted: Mounted) => Promise<void>,
  sent?: Sent[],
): Promise<void> {
  const window = installTestDom();
  const root = document.createElement("div");
  document.body.append(root);
  const fixture = createFixtureTransport({ ...emptySlices, ...slices });
  const clients = sent === undefined ? fixture.clients : createClients(recording(fixture.transport, sent));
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
      <App rows={rows} now={now} clients={clients} onAddress={(address) => reports.push(address)}
        host={{ host: "halyard", hosts: [] } as unknown as Parameters<typeof App>[0]["host"]} />, root));
    await check({
      root, reports, shows,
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
  const sent: Sent[] = [];
  await withApp(t, [row("creator")], {}, async ({ root, press, type, shows }) => {
    await press(".btn.more");
    await press('.head-menu [role="menuitem"]', "Schedule work");
    await type("Title", "Evaluate caching experiment");
    await type("Prompt", "Read the dashboard and recommend.");
    await type("From now", "10d");
    await press('[role="dialog"] button[type="submit"]');
    const page = await shows("section.read.project .job-body");
    assertNone(root.querySelector('[role="dialog"]'), "the form is shut");
    // The fixture's schedule carries the constant time and inheritance, so the request is what shows the creator is right.
    const creators = sent.filter((call) => call.procedure === "orrery.v1.Schedules/Create").map((call) => (call.request as { creator: string }).creator);
    assert.deepEqual(creators, ["creator"], "the schedule names the conversation the form was opened from");
    assert.ok(page.textContent.includes("Tue 2026-11-24 14:41 UTC"));
    assert.ok(page.textContent.includes("halyard · inherited"));
    await shows('.dir[aria-label="lighthouse"] [data-scheduled]');
  }, sent);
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
    await type("Title", "Report");
    await type("Prompt", "Report.");
    await type("From now", "10d");
    await press('[role="dialog"] button[type="submit"]');
    const page = await shows("section.read.project .job-body");
    assertNone(root.querySelector('[role="dialog"]'), "the form is shut");
    assert.ok(page.textContent.includes("halyard · default"));
  });
});
