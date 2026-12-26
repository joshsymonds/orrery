import assert from "node:assert/strict";
import { test, type TestContext } from "node:test";

import { Code, createClient, createRouterTransport } from "@connectrpc/connect";
import { type JSX, render } from "preact";
import { act } from "preact/test-utils";

import { makeRun, makeSchedule, schedulesServe, type SchedulesFake } from "./fixtures/schedules";
import { type Schedule, Schedules } from "./gen/orrery/v1/schedules_pb";
import { Scheduled } from "./scheduled";
import { ScheduleForm, type ScheduleTarget } from "./scheduleform";
import { schedulesOf, useSchedules } from "./schedules";
import { assertNone, installTestDom, removeTestDom, teardownOnce } from "./testdom";
import { until } from "./testwait";

const lighthouse = "|/home/owner/code/lighthouse";
const now = Date.parse("2026-11-14T14:41:00Z") / 1000;

interface Page {
  root: HTMLElement;
  fake: SchedulesFake;
  opened: string[];
  edited: string[];
  draw: (element: JSX.Element) => Promise<void>;
  ready: (words: string) => Promise<HTMLButtonElement>;
  press: (words: string) => Promise<void>;
  type: (label: string, value: string) => Promise<void>;
  shows: (words: string) => Promise<void>;
  client: ReturnType<typeof createClient<typeof Schedules>>;
}

async function withPage(t: TestContext, fake: SchedulesFake, check: (page: Page) => Promise<void>): Promise<void> {
  const window = installTestDom();
  const root = document.createElement("div");
  document.body.append(root);
  const teardown = teardownOnce(t.signal, async () => {
    act(() => render(null, root));
    await removeTestDom(window);
  });
  const step = () => act(() => new Promise<void>((resolve) => setTimeout(resolve, 1)));
  const named = (words: string) => [...root.querySelectorAll<HTMLButtonElement>("button")].find((button) => button.textContent.trim() === words);
  const page: Page = {
    root, fake, opened: [], edited: [],
    client: createClient(Schedules, createRouterTransport((router) => fake.register(router))),
    draw: async (element) => { await act(() => render(element, root)); },
    ready: async (words) => {
      await until(t.signal, () => named(words)?.disabled === false, `a ready button reading ${words}`, { step });
      return named(words)!;
    },
    press: async (words) => {
      const button = await page.ready(words);
      await act(() => {
        if (button.type === "submit") button.closest("form")!.dispatchEvent(new Event("submit", { bubbles: true, cancelable: true }));
        else button.click();
      });
    },
    type: async (label, value) => {
      const field = root.querySelector<HTMLInputElement>(`[aria-label="${label}"]`);
      assert.ok(field !== null, `no field ${label}`);
      await act(() => {
        field.value = value;
        field.dispatchEvent(new Event(field.tagName === "SELECT" ? "change" : "input", { bubbles: true }));
      });
    },
    shows: (words) => until(t.signal, () => root.textContent.includes(words), `the page saying ${words}`, { step }),
  };
  try {
    await check(page);
  } finally {
    await teardown();
  }
}

// Held draws the section as App does, over the list the hook reads. A new beat reads the list again.
function Held({ page, open, beat = 0 }: { page: Page; open: string; beat?: number }): JSX.Element {
  const book = useSchedules(page.client, beat, true);
  return (
    <Scheduled client={page.client} schedules={schedulesOf(book.schedules, lighthouse, "halyard")} book={book} now={now} open={open}
      onToggle={() => undefined} onEdit={(schedule) => page.edited.push(schedule.id)}
      onOpenRun={(run) => (run.session === "gone" ? undefined : () => page.opened.push(run.session))} />
  );
}

function last(fake: SchedulesFake, method: string): Record<string, unknown> {
  const call = fake.calls.filter((made) => made.method === method).at(-1);
  assert.ok(call, `no ${method} call`);
  return call.request as Record<string, unknown>;
}

test("a schedule unfolds to its prompt, timing, resolved next run, selections and runs, each opening its own conversation", async (t) => {
  const weekly = makeSchedule({
    id: "weekly", title: "Weekly report", timing: { cron: "0 9 * * 1", timeZone: "Asia/Tokyo" }, nextRunText: "Mon 2026-11-16 09:00 JST",
    prompt: "Compare the control group.\nRecommend one.", overrides: { model: "sonnet" }, runCount: 21n,
    latestRun: makeRun({ number: 21n, session: "run-21", title: "Weekly report", missed: 3n }),
  });
  const newer = Array.from({ length: 20 }, (_, index) => makeRun({ number: BigInt(21 - index), session: `run-${21 - index}`, title: "Weekly report" }));
  const runs = { weekly: [...newer, makeRun({ number: 1n, session: "gone", state: "" })] };
  await withPage(t, schedulesServe([weekly], runs), async (page) => {
    const listed = () => [...page.root.querySelectorAll<HTMLElement>("li[data-session]")].map((item) => item.dataset.session);
    await page.draw(<Held page={page} open="weekly" />);
    await page.ready("Show earlier");
    assert.deepEqual(listed(), newer.map(({ session }) => session));
    await page.press("Show earlier");
    await page.shows("no longer stored");
    assert.deepEqual(listed(), [...newer.map(({ session }) => session), "gone"]);
    assert.equal(page.root.textContent.includes("Show earlier"), false, "nothing is earlier than the first run");
    const words = page.root.textContent;
    for (const expected of [
      "Compare the control group.\nRecommend one.", "Repeats 0 9 * * 1 (Asia/Tokyo)", "Mon 2026-11-16 09:00 JST",
      "halyard · inherited", "Claude Code · sonnet · chosen for this schedule", "stands in for 3 missed",
    ]) assert.ok(words.includes(expected), `the page says ${expected}`);
    const started = page.root.querySelector<HTMLElement>('li[data-session="run-21"]')!.textContent;
    assert.ok(started.includes("18:00 Asia/Tokyo"), `run 21 starts in the schedule's zone, read ${started}`);
    page.root.querySelector<HTMLElement>('li[data-session="run-21"] button')!.click();
    assert.deepEqual(page.opened, ["run-21"]);
    assertNone(page.root.querySelector('li[data-session="gone"] button'), "a conversation no longer stored has no link");
  });
});

test("pause, resume, run now, edit and cancel act on the one schedule, and cancel asks first", async (t) => {
  await withPage(t, schedulesServe([makeSchedule({ id: "one" }), makeSchedule({ id: "other" })]), async (page) => {
    await page.draw(<Held page={page} open="one" />);
    await page.press("Pause");
    await page.press("Resume");
    await page.ready("Pause");
    assert.equal(page.fake.schedules()[0].status, "scheduled");
    await page.press("Run now");
    await page.shows("run now");
    await page.press("Edit");
    assert.deepEqual(page.edited, ["one"]);
    await page.press("Cancel schedule");
    assert.equal(page.fake.calls.some(({ method }) => method === "cancel"), false);
    await page.press("Yes, cancel it");
    await page.shows("1 finished");
    assert.deepEqual(page.fake.schedules().map(({ id, status }) => [id, status]), [["one", "cancelled"], ["other", "scheduled"]]);
    assertNone([...page.root.querySelectorAll("button")].find((button) => button.textContent.trim() === "Run now") ?? null);
    assert.ok(page.root.querySelector(`li[data-session]`) !== null, "a cancelled schedule keeps its conversations");
  });
});

test("Run now pressed again after a lost answer names the same conversation, so one starts", async (t) => {
  await withPage(t, schedulesServe([makeSchedule({ id: "one" })]), async (page) => {
    await page.draw(<Held page={page} open="one" />);
    await page.shows("Run now");
    page.fake.failNext("runNow", Code.Unavailable, "", true);
    await page.press("Run now");
    await page.shows("Could not tell");
    const lost = last(page.fake, "runNow").session;
    await page.press("Run now");
    await until(t.signal, () => page.fake.calls.filter(({ method }) => method === "runNow").length === 2, "the second press");
    assert.equal(last(page.fake, "runNow").session, lost);
    assert.equal(page.fake.schedules()[0].runCount, 1n);
  });
});

test("Run now pressed again after its line was folded and unfolded still names the same conversation", async (t) => {
  await withPage(t, schedulesServe([makeSchedule({ id: "folded" })]), async (page) => {
    await page.draw(<Held page={page} open="folded" />);
    await page.shows("Run now");
    page.fake.failNext("runNow", Code.Unavailable, "", true);
    await page.press("Run now");
    await page.shows("Could not tell");
    const lost = last(page.fake, "runNow").session;
    await page.draw(<Held page={page} open="" />);
    await page.draw(<Held page={page} open="folded" />);
    await page.press("Run now");
    await until(t.signal, () => page.fake.calls.filter(({ method }) => method === "runNow").length === 2, "the second press");
    assert.equal(last(page.fake, "runNow").session, lost);
    assert.equal(page.fake.schedules()[0].runCount, 1n);
  });
});

test("Show earlier pressed again while its read is in flight does not list the same earlier runs twice", async (t) => {
  const weekly = makeSchedule({ id: "weekly", runCount: 21n, latestRun: makeRun({ number: 21n, session: "run-21" }) });
  const newer = Array.from({ length: 20 }, (_, index) => makeRun({ number: BigInt(21 - index), session: `run-${21 - index}` }));
  const earlier = makeRun({ number: 1n, session: "gone", state: "" });
  await withPage(t, schedulesServe([weekly], { weekly: [...newer, earlier] }), async (page) => {
    const listed = () => [...page.root.querySelectorAll<HTMLElement>("li[data-session]")].map((item) => item.dataset.session);
    const showEarlier = () => [...page.root.querySelectorAll<HTMLButtonElement>("button")].find((button) => button.textContent.trim() === "Show earlier");
    const gets = () => page.fake.calls.filter(({ method }) => method === "get").length;
    await page.draw(<Held page={page} open="weekly" />);
    await page.ready("Show earlier");
    const release = page.fake.holdNext("get");
    await page.press("Show earlier");
    assert.equal(showEarlier()?.disabled, true, "Show earlier is disabled while its read is in flight");
    await until(t.signal, () => gets() === 2, "the earlier runs requested once");
    showEarlier()!.dispatchEvent(new Event("click", { bubbles: true }));
    await act(() => new Promise<void>((resolve) => setTimeout(resolve, 20)));
    assert.equal(gets(), 2, "one read of the earlier runs was sent, not a second");
    release();
    await page.shows("no longer stored");
    assert.deepEqual(listed(), [...newer.map(({ session }) => session), "gone"]);
  });
});

test("an earlier run that changes state is read again when the list is read", async (t) => {
  const schedule = makeSchedule({ id: "one", runCount: 21n, latestRun: makeRun({ number: 21n, session: "second", state: "working" }) });
  // The fake serves these run objects as they are, so only a read that is sent again shows the change made below.
  const first = makeRun({ number: 1n, session: "first", state: "working", title: "First" });
  const recent = Array.from({ length: 20 }, (_, i) => makeRun({ number: BigInt(21 - i), session: "run-" + i }));
  await withPage(t, schedulesServe([schedule], { one: [...recent, first] }), async (page) => {
    await page.draw(<Held page={page} open="one" />);
    await until(t.signal, () => page.root.querySelectorAll("li[data-session]").length === 20, "first page");
    await page.press("Show earlier");
    await page.shows("First");
    const gets = () => page.fake.calls.filter(({ method }) => method === "get").length;
    const before = gets();
    first.state = "failed";
    first.failure = "brine went quiet";
    await page.draw(<Held page={page} open="one" beat={1} />);
    await until(t.signal, () => gets() > before, "the earlier runs read again");
    await page.shows("brine went quiet");
  });
});

test("a schedule that could not start says why, says it stays due, and a refused act says its reason", async (t) => {
  const stuck = makeSchedule({ id: "stuck", problem: "host brine is not known", problemSince: 1794600000n });
  await withPage(t, schedulesServe([stuck]), async (page) => {
    await page.draw(<Held page={page} open="stuck" />);
    await page.shows("It never runs elsewhere");
    assert.ok(page.root.querySelector(".job-body [role=alert]")?.textContent.includes("host brine is not known. Held up since"));
    page.fake.failNext("runNow", Code.FailedPrecondition, "host brine is not known");
    await page.press("Run now");
    await page.shows("host brine is not known. Nothing changed.");
  });
});

test("a list that began before a write cannot undo it, and is read again", async (t) => {
  await withPage(t, schedulesServe([makeSchedule({ id: "one" })]), async (page) => {
    const lists = (count: number) => until(t.signal, () => page.fake.calls.filter(({ method }) => method === "list").length === count, `list ${count}`);
    await page.draw(<Held page={page} open="one" />);
    await page.ready("Pause");
    const releaseStale = page.fake.holdNext("list");
    await page.draw(<Held page={page} open="one" beat={1} />);
    await lists(2);
    await page.press("Pause");
    await page.ready("Resume");
    const releaseFresh = page.fake.holdNext("list");
    await act(async () => {
      releaseStale();
      await lists(3);
    });
    assert.ok(page.root.textContent.includes("Resume"), "the stale list is not drawn");
    await act(async () => releaseFresh());
    await page.ready("Resume");
  });
});

test("a list that fails says so and keeps the last one that answered", async (t) => {
  await withPage(t, schedulesServe([makeSchedule({ id: "one", title: "Kept" })]), async (page) => {
    await page.draw(<Held page={page} open="" />);
    await page.shows("Kept");
    page.fake.failNext("list", Code.Unavailable, "orreryd is restarting");
    await page.draw(<Held page={page} open="" beat={1} />);
    await page.shows("Scheduled work could not be read");
    assert.ok(page.root.textContent.includes("Kept"), "the last list stands");
  });
});

const newTarget: ScheduleTarget = {
  project: { host: "halyard", dir: "/home/owner/code/lighthouse" }, name: "lighthouse", creator: "conv", host: "halyard", engine: "Claude Code · opus",
};

function form(page: Page, target: ScheduleTarget, saved: Schedule[]): JSX.Element {
  return <ScheduleForm client={page.client} target={target} hosts={[{ name: "halyard", offline: false }, { name: "brine", offline: true }]} sheet={false}
    onSaved={(schedule) => saved.push(schedule)} onClose={() => undefined} />;
}

test("the form schedules ten days out from a conversation, inheriting what is not overridden", async (t) => {
  await withPage(t, schedulesServe(), async (page) => {
    const saved: Schedule[] = [];
    await page.draw(form(page, newTarget, saved));
    assert.ok(page.root.textContent.includes("Inherited: halyard"));
    await page.type("Title", "Evaluate caching experiment");
    await page.type("Prompt", "Compare the control group on the dashboard and recommend.");
    await page.type("From now", "10d");
    await page.type("Time zone", "Europe/London");
    await page.type("Model", "sonnet");
    await page.press("Schedule it");
    await until(t.signal, () => saved.length === 1, "the save");
    const { creator, project, timing, overrides, id } = last(page.fake, "create") as { creator: string; project: { dir: string }; timing: Record<string, string>; overrides: Record<string, string>; id: string };
    assert.match(id, /^[0-9a-f]{32}$/);
    assert.equal(creator, "conv");
    assert.equal(project.dir, "/home/owner/code/lighthouse");
    assert.deepEqual([timing.after, timing.at, timing.cron, timing.timeZone], ["10d", "", "", "Europe/London"]);
    assert.deepEqual([overrides.host, overrides.model, overrides.harness, overrides.dir], [undefined, "sonnet", undefined, undefined]);
    assert.deepEqual([saved[0].effective?.host, saved[0].effective?.model], ["halyard", "sonnet"]);
  });
});

test("the form has its focus once it is drawn, so it takes none from a field typed in at once", async (t) => {
  await withPage(t, schedulesServe(), async (page) => {
    render(form(page, newTarget, []), page.root);
    assert.equal(document.activeElement?.getAttribute("aria-label"), "Title");
  });
});

test("the form takes a date and time, and a host that is offline until then", async (t) => {
  await withPage(t, schedulesServe(), async (page) => {
    const saved: Schedule[] = [];
    await page.draw(form(page, newTarget, saved));
    await page.type("Title", "Report");
    await page.type("Prompt", "Report.");
    await page.type("When", "at");
    await page.type("Date and time", "2026-11-24T14:41");
    await page.type("Time zone", "Europe/London");
    const away = page.root.querySelector<HTMLOptionElement>('[aria-label="Host"] option[value="brine"]');
    assert.equal(away?.textContent, "brine (offline)");
    assert.equal(away.disabled, false);
    await page.type("Host", "brine");
    await page.press("Schedule it");
    await until(t.signal, () => saved.length === 1, "the save");
    const { timing, overrides } = last(page.fake, "create") as { timing: Record<string, string>; overrides: Record<string, string> };
    assert.deepEqual([timing.after, timing.at, timing.cron, timing.timeZone], ["", "2026-11-24 14:41", "", "Europe/London"]);
    assert.equal(overrides.host, "brine");
  });
});

test("a refused timing says why and keeps everything typed", async (t) => {
  await withPage(t, schedulesServe(), async (page) => {
    const saved: Schedule[] = [];
    await page.draw(form(page, newTarget, saved));
    await page.type("Title", "Report");
    await page.type("Prompt", "Report.");
    await page.type("When", "cron");
    await page.type("Cron expression", "61 * * * *");
    page.fake.failNext("create", Code.InvalidArgument, "minute 61 is outside 0-59");
    await page.press("Schedule it");
    await page.shows("minute 61 is outside 0-59. Nothing changed.");
    assert.equal(page.root.querySelector<HTMLInputElement>('[aria-label="Title"]')!.value, "Report");
    await page.type("Cron expression", "0 9 * * 1");
    await page.press("Schedule it");
    await until(t.signal, () => saved.length === 1, "the save");
    assert.equal(saved[0].timing?.cron, "0 9 * * 1");
  });
});

test("a create whose answer is lost holds its fields and is saved once", async (t) => {
  await withPage(t, schedulesServe(), async (page) => {
    const saved: Schedule[] = [];
    await page.draw(form(page, newTarget, saved));
    await page.type("Title", "Report");
    await page.type("Prompt", "Report.");
    await page.type("From now", "1h");
    page.fake.failNext("create", Code.Unavailable, "", true);
    await page.press("Schedule it");
    await page.shows("it is saved once");
    assert.equal(page.root.querySelector<HTMLInputElement>('[aria-label="Title"]')!.disabled, true);
    await page.press("Try again");
    await until(t.signal, () => saved.length === 1, "the save");
    assert.equal(page.fake.schedules().length, 1);
  });
});

test("an edit sends only what it changes, drops an override, and recovers from a schedule changed meanwhile", async (t) => {
  const schedule = makeSchedule({ id: "one", title: "Report", overrides: { host: "brine", model: "sonnet" } });
  await withPage(t, schedulesServe([schedule]), async (page) => {
    const saved: Schedule[] = [];
    await page.draw(form(page, { schedule }, saved));
    await page.client.update({ id: "one", prompt: "An agent's newer prompt." });
    await page.type("Title", "Better report");
    await page.type("Host", "");
    await page.press("Save");
    await page.shows("the schedule has changed since it was read. Nothing changed.");
    await page.press("Save");
    await until(t.signal, () => saved.length === 1, "the save");
    const sent = last(page.fake, "update");
    assert.equal(sent.prompt, undefined);
    assert.equal(sent.timing, undefined);
    assert.equal(saved[0].title, "Better report");
    assert.equal(saved[0].prompt, "An agent's newer prompt.");
    assert.deepEqual([saved[0].effective?.host, saved[0].effective?.model], ["halyard", "sonnet"]);
  });
});

test("an edit refused for another reason does not take a version changed meanwhile, so its next Save is refused with the change", async (t) => {
  const schedule = makeSchedule({ id: "one", title: "Report" });
  await withPage(t, schedulesServe([schedule]), async (page) => {
    const saved: Schedule[] = [];
    await page.draw(form(page, { schedule }, saved));
    await page.client.update({ id: "one", prompt: "An agent's newer prompt." });
    await page.type("Prompt", "My prompt.");
    page.fake.failNext("update", Code.InvalidArgument, "folder refused");
    await page.press("Save");
    await page.shows("folder refused. Nothing changed.");
    await page.press("Save");
    await page.shows("the schedule has changed since it was read. Nothing changed.");
    assert.equal(last(page.fake, "update").version, schedule.version, "the next Save names the version it was opened at");
    assert.equal(saved.length, 0);
    assert.equal(page.fake.schedules()[0].prompt, "An agent's newer prompt.");
  });
});

test("an edit shows a directory chosen without a host, and keeps it unless it is changed", async (t) => {
  const schedule = makeSchedule({ id: "one", overrides: { dir: "/home/owner/code/lighthouse-next" } });
  await withPage(t, schedulesServe([schedule]), async (page) => {
    const saved: Schedule[] = [];
    await page.draw(form(page, { schedule }, saved));
    assert.equal(page.root.querySelector<HTMLInputElement>('[aria-label="Directory"]')?.value, "/home/owner/code/lighthouse-next");
    await page.type("Title", "Renamed");
    await page.press("Save");
    await until(t.signal, () => saved.length === 1, "the save");
    assert.equal(last(page.fake, "update").overrides, undefined);
    assert.equal(saved[0].effective?.dir, "/home/owner/code/lighthouse-next");
    await page.draw(<main>{form(page, { schedule: saved[0] }, saved)}</main>);
    await page.type("Directory", "");
    await page.press("Save");
    await until(t.signal, () => saved.length === 2, "the second save");
    assert.equal(saved[1].effective?.dir, "/home/owner/code/lighthouse");
  });
});

test("an edit names the folder its runs inherit when that is not the project's own", async (t) => {
  const placeholder = (page: Page) => page.root.querySelector<HTMLInputElement>('[aria-label="Directory"]')?.placeholder;
  const inherited = { host: "brine", dir: "/srv/lighthouse", harness: "claude", model: "opus" };
  await withPage(t, schedulesServe(), async (page) => {
    await page.draw(form(page, { schedule: makeSchedule({ id: "one", inherited }) }, []));
    assert.equal(placeholder(page), "Inherited: /srv/lighthouse");
    await page.draw(<main>{form(page, { schedule: makeSchedule({ id: "two" }) }, [])}</main>);
    assert.equal(placeholder(page), "The project's own path");
  });
});

test("a schedule that names no model says the harness's default runs", async (t) => {
  const inherited = { host: "halyard", dir: "/home/owner/code/lighthouse", harness: "claude" };
  await withPage(t, schedulesServe([makeSchedule({ id: "one", inherited })]), async (page) => {
    await page.draw(<Held page={page} open="one" />);
    await page.shows("Claude Code · its default model · inherited");
  });
});
