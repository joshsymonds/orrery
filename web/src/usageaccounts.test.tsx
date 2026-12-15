import assert from "node:assert/strict";
import { test, type TestContext } from "node:test";

import { create, fromJson, type JsonValue } from "@bufbuild/protobuf";
import { Code, ConnectError, createRouterTransport } from "@connectrpc/connect";
import { options } from "preact";
import { act } from "preact/test-utils";

import fixture from "../../testdata/usage/replay.json";
import { App } from "./app";
import { createClients } from "./client";
import { accountsServe, registry, type AccountsServe } from "./fixtures/accounts";
import { sessionTotals, usageSpend } from "./fixtures/usage";
import { AccountSchema } from "./gen/orrery/v1/accounts_pb";
import { Contracts } from "./gen/orrery/v1/contracts_pb";
import { Epics } from "./gen/orrery/v1/epics_pb";
import { Inbox } from "./gen/orrery/v1/inbox_pb";
import { Control, Host, Panes, Presence, Sessions } from "./gen/orrery/v1/orrery_pb";
import { Usage, type UsageReadingsResponse, UsageReadingsResponseSchema } from "./gen/orrery/v1/usage_pb";
import { start } from "./main";
import { mockTimers } from "./testclock";
import { assertNone, installTestDom, removeTestDom, teardownOnce } from "./testdom";
import { turn } from "./testwait";
import { projectQuota, type QuotaWindowView } from "./usagequotaview";

interface ExpectedRow {
  label: string;
  sources: string[];
  actions: string[];
  current?: boolean;
  isDefault?: boolean;
  unavailable?: boolean;
  windows: Record<string, Omit<QuotaWindowView, "claim" | "period"> & { period: string | null }>;
}
interface Step {
  name: string;
  now: number;
  event: "response" | "failure" | "advance" | "resume";
  response?: JsonValue;
  expected: { mode: string; rows: Record<string, ExpectedRow>; legacyPercent?: number };
}
interface Scenario {
  key: string;
  storedActions: Record<string, string[]>;
  steps: Step[];
}
const { scenarios } = fixture as { scenarios: Scenario[] };
const cases = {
  legacy: "legacy server and separate totals",
  native: "native unknowns without gateway accounts",
  mixed: "mixed providers and default switch",
  presence: "unavailable zero status and never read",
  refresh: "Fable 21% partial failure late reset resume recovery",
  withdrawal: "withdrawals and complete empty",
};
type Layout = "wide" | "rail" | "phone";
type Page = Parameters<typeof App>[0];

// Compare the actual inventory supplied to App. The fixture's action vocabulary
// is an input to the production projector, not a list of buttons to manufacture.
function checkModel(page: Page, scenario: Scenario, step: Step) {
  assert.equal(page.now, step.now);
  const data = page.usage;
  assert.ok(data?.quota);
  const view = projectQuota(data.quota, page.now, (id) => scenario.storedActions[id] ?? []);
  assert.equal(view.mode, step.expected.mode);
  const rows = Object.fromEntries(view.rows.map((row) => {
    const id = row.kind === "account" ? row.accountKey : row.sourceKey;
    const markers = row.kind === "account" ? { current: row.current, isDefault: row.isDefault } : {};
    const windows = Object.fromEntries(row.windows.map(({ claim, ...sample }) =>
      [claim, { ...sample, period: sample.period ?? null }]));
    return [`${row.provider}/${row.kind}/${id}`, {
      label: row.label, ...markers, actions: row.actions, windows,
      sources: row.sources.map((s) => `${s.key}:${s.kind}:${s.kind === "native" ? s.host : s.seat}`).sort(),
      ...(row.unavailable ? { unavailable: true } : {}),
    }];
  }));
  // Remove undefined properties, preserving present zero and false.
  assert.deepEqual(JSON.parse(JSON.stringify(rows)), step.expected.rows, step.name);
  if (view.mode === "Legacy") {
    assert.deepEqual(data.readings.map((r) => [r.account, r.claim, r.utilization, r.dropped, r.status]), [
      ["old", "5h", 0, true, "allowed"], ["old", "overage", undefined, false, "rejected"],
    ]);
  } else {
    assert.deepEqual(data.readings, [], "field one did not leak into the snapshot");
  }
}

function one(root: ParentNode, selector: string): HTMLElement {
  const found = root.querySelectorAll<HTMLElement>(selector);
  assert.equal(found.length, 1, `expected one ${selector}`);
  return found[0];
}

async function press(element: HTMLElement) {
  await act(async () => {
    element.click();
    await turn();
  });
}

// Check visible words against the fixture, not the projector or the button's accessible name.
function checkRows(list: HTMLElement, expected: Step["expected"], detail: boolean) {
  const rows = [...list.querySelectorAll<HTMLElement>(".quota-row")];
  const sources = Object.keys(expected.rows).filter(key => key.includes("/source/"));
  assert.equal(rows.length, Object.keys(expected.rows).length - (detail ? 0 : sources.length));
  if (detail && sources.length) {
    const disclosure = one(list, "details");
    assert.equal(disclosure.hasAttribute("open"), false);
    assert.equal(disclosure.querySelectorAll(".quota-row").length, sources.length);
    assert.match(one(disclosure, "summary").textContent ?? "", /Unattributed/);
  }
  assertNone(list.querySelector("button, a, input, [role=button]"));
  assert.equal(list.textContent?.startsWith("Unavailable"), expected.mode === "Unavailable");
  if (!rows.length && !sources.length) assert.equal(list.textContent, expected.mode === "Complete" ? "No quota accounts" : "Unavailable");
  for (const [key, row] of Object.entries(expected.rows)) {
    const [provider, kind, id] = key.split("/");
    if (!detail && kind === "source") continue;
    const sources = row.sources.map((source) => {
      const [, type, where] = source.split(":");
      return `${type === "native" ? "host" : "seat"} ${where}`;
    }).join(", ");
    const name = [provider === "claude" ? "Claude" : "Codex", row.label];
    if (kind === "source") name.push(sources);
    if (row.label === "Work" && expected.rows["codex/account/k2"]) name.push(id);
    const item = rows.find((el) => (detail ? one(el, "strong").textContent : one(el, "strong").title) === name.join(" · "));
    assert.ok(item, `${name.join(" · ")} missing in ${list.textContent}`);
    assert.equal(!!item.closest("details"), kind === "source");
    const text = item.textContent ?? "";
    if (detail && kind === "account") assert.ok(text.includes(sources), sources);
    assert.equal(text.includes("Current"), !!row.current);
    assert.equal(text.includes("Default"), !!row.isDefault);
    assert.equal(text.includes("Unavailable"), !!row.unavailable);
    const cells = [...item.querySelectorAll<HTMLElement>(".quota-window")];
    assert.equal(cells.length, Object.keys(row.windows).filter(k => detail || k !== "overage").length);
    for (const [claim, sample] of Object.entries(row.windows)) {
      if (!detail && claim === "overage") continue;
      const label = !detail && claim === "7d_oi" ? "Fable" : sample.label;
      const cell = cells.find((el) => (detail ? one(el, ".v").textContent : el.title)?.startsWith(`${label} `));
      assert.ok(cell, `${key}: ${label} missing in ${text}`);
      const { percent, age, reset, freshness, status, limited } = sample;
      const inactive = freshness === "Expired" || freshness === "No reading yet";
      const value = inactive ? freshness : percent === null ? status : `${percent}%`;
      const words = [`${label} ${value}`];
      if (!detail && !inactive && reset === "Reset unknown") words.push(reset);
      if (!detail && freshness === "Stale") words.push("Stale");
      assert.equal(detail ? one(cell, ".v").textContent : cell.title, words.join(" · "));
      if (!detail && percent !== null) assert.ok(one(cell, ".v").textContent?.includes(value!));
      if (percent === null) assertNone(cell.querySelector(".bar"));
      else assert.equal(one(cell, ".bar i").style.width, `${percent}%`);
      if (!detail) continue;
      const evidence: string[] = [];
      if (!inactive) evidence.push(typeof reset === "number" ? `Resets in ${reset}s` : reset);
      if (age !== null) evidence.push(`${age}s ago`);
      if (!inactive) {
        evidence.push(freshness);
        if (status && percent !== null) evidence.push(status);
        evidence.push(limited === undefined ? "Limit unknown" : limited ? "Limited" : "Not limited");
      }
      assert.equal(cell.textContent, words[0] + evidence.join(" · "), `${key}/${claim} evidence`);
    }
  }
}

function checkScreen(root: HTMLElement, layout: Layout, step: Step, routing: string) {
  const { expected } = step;
  const detail = one(root, '[role="dialog"][aria-label="Account usage"]');
  assert.equal(detail.classList.contains("sheet"), layout === "phone");
  if (layout === "rail") {
    const tile = one(root, ".rail .quota-tile");
    const keys = Object.keys(expected.rows).filter(key => key.includes("/account/"));
    assert.doesNotMatch(tile.title, /Account unknown/);
    const providers = [keys.some((k) => k.startsWith("claude/")) && "Claude",
      keys.some((k) => k.startsWith("codex/")) && "Codex"].filter(Boolean).join("");
    assert.equal(tile.textContent, (providers || "Usage") + (expected.mode === "Unavailable" ? "!" : ""));
    assert.ok(detail.closest(".rail"));
    if (step.name === "accounts") {
      assert.equal(tile.querySelectorAll("circle.arc").length, 2);
      assert.match(tile.title, /Claude · Max 5h 42% · 7d 30% · Fable 21%/);
      assert.match(tile.title, /Codex · Work · k1 Primary 7d 36% · Secondary 5h 12%/);
    }
  } else {
    checkRows(one(root, ".uband .quota-trigger .quota-list"), expected, false);
    assert.equal(one(root, ".uband .uspend").textContent, "Billed 7d $47.43 list $1,287");
    if (layout === "phone") assertNone(root.querySelector('[aria-label="Collapse the inbox"]'));
  }
  checkRows(one(detail, ".quota-list.detail"), expected, true);
  assert.match(one(detail, ".up-foot").textContent ?? "", /work-bedrock\$44\.33/);
  const controls = [...detail.querySelectorAll(".up-row")];
  assert.equal(controls.length, routing ? 2 : 0);
  assert.equal(detail.querySelectorAll(".up-use").length, routing ? 1 : 0);
  if (routing) {
    const other = routing === "s1" ? "s2" : "s1";
    assert.equal(one(detail, `[data-account="${routing}"] .up-inuse`).textContent, "Routing default");
    assert.equal(one(detail, `[data-account="${other}"] .up-use`).textContent, "Use");
  }
}

function writes(fake: AccountsServe) {
  return fake.calls.flatMap((call) => {
    if (call.method === "Accounts.List" || call.method === "Routes.Get") return [];
    return [call.method === "Accounts.SetDefault" ? call.request.account : call.method];
  });
}

// Exercise the actual stored account flow with a provider default that disagrees
// with routing. Neither confirmation nor reread may rewrite the quota markers.
async function controls(root: HTMLElement, layout: Layout, fake: AccountsServe, step: Step) {
  const phone = layout === "phone";
  const ask = async () => {
    await press(one(root, ".up-use"));
    assert.match(one(root, phone ? ".sheet-head" : ".up-q").textContent ?? "", /Make stored-s2 the default\?/);
  };
  const confirm = async () => {
    const before = fake.calls.length;
    await press(one(root, phone ? ".sheet .foot .primary" : ".up-ask .primary"));
    await act(turn);
    assert.deepEqual(fake.calls.slice(before).map((c) => c.method), ["Accounts.SetDefault", "Accounts.List"]);
  };
  await ask();
  await press(one(root, phone ? ".sheet .foot .quiet" : ".up-ask .quiet"));
  await ask();
  assert.deepEqual(writes(fake), []);
  fake.refuseNext("Accounts.SetDefault", Code.NotFound, "account: unknown id");
  await confirm();
  assert.match(one(root, phone ? ".sheet [role=status]" : ".up-note").textContent ?? "", /Not made the default: .*unknown id/);
  if (phone) await press(one(root, ".sheet .foot .quiet"));
  checkScreen(root, layout, step, "s1");
  await ask();
  await confirm();
  assert.equal(one(root, ".toast .grow").textContent, "stored-s2 is the default account.");
  assertNone(root.querySelector(".quota-list.detail"));
  await press(one(root, layout === "rail" ? ".quota-tile" : ".quota-trigger"));
  checkScreen(root, layout, step, "s2");
  if (layout !== "rail") {
    await press(one(root, '.uband button[aria-label="Accounts and routes"]'));
    assert.equal(one(root, ".accounts-read h2").textContent, "Accounts and routes");
  }
  assert.deepEqual(writes(fake), ["s2", "s2"]);
}

// The page's real listeners, load ordering, clock and App are in the loop. Only
// the server is fake. Hold each readings call until the corresponding event.
async function replay(t: TestContext, scenario: Scenario, layout: Layout) {
  mockTimers(t, ["Date", "setTimeout", "setInterval"]);
  t.mock.timers.setTime(scenario.steps[0].now * 1000);
  const win = installTestDom();
  win.innerWidth = layout === "phone" ? 390 : 1440;
  const root = document.createElement("div");
  document.body.append(root);
  const legacy = scenario.key === "legacy";
  const session = "0123456789abcdef0123456789abcdef";
  if (legacy) win.history.replaceState(null, "", `#/inbox/session/${session}`);
  const ids = legacy ? ["old"] : Object.keys(scenario.storedActions);
  const fake = accountsServe({
    accounts: ids.map((id) => create(AccountSchema, { id, name: `stored-${id}` })),
    defaultAccount: ids[0] ?? "", registry,
  });
  const sessions: string[] = [];
  const spend: bigint[] = [];
  const held = (signal: AbortSignal) => new Promise<void>((resolve) => {
    if (signal.aborted) resolve();
    else signal.addEventListener("abort", () => resolve(), { once: true });
  });
  const clients = createClients(createRouterTransport((router) => {
    fake.register(router);
    router.service(Panes, { list: () => ({}) });
    router.service(Sessions, {
      list: () => ({}),
      listHeadless: () => ({ sessions: legacy ? [{ id: session, dir: "/work", label: "api", state: "working" }] : [] }),
      watchConversation: async function* (_, ctx) { await held(ctx.signal); },
    });
    router.service(Epics, { list: () => ({}) });
    router.service(Contracts, { list: () => ({}) });
    router.service(Host, { status: () => ({ host: "den" }) });
    router.service(Presence, { report: () => ({}) });
    router.service(Control, { seen: () => ({}) });
    router.service(Inbox, {
      list: () => ({}),
      take: async function* (_, ctx) { await held(ctx.signal); },
    });
    router.service(Usage, {
      sessionTotals: (request) => {
        sessions.push(request.session);
        return { totals: sessionTotals };
      },
      spend: (request) => {
        spend.push(request.to);
        return { seats: [...usageSpend] };
      },
    });
  }));
  const reads: { atFetch: string; resolve: (response: UsageReadingsResponse) => void; reject: (error: Error) => void }[] = [];
  clients.usage.readings = () => new Promise<UsageReadingsResponse>((resolve, reject) => {
    reads.push({ atFetch: root.querySelector(".quota-list.detail")?.textContent ?? "", resolve, reject });
  });
  let page: Page | undefined;
  let firstDraw: number | undefined;
  const previous = options.diffed;
  options.diffed = (node) => {
    previous?.(node);
    if (Object.is(node.type, App)) {
      page = node.props as unknown as Page;
      firstDraw ??= page.now;
    }
  };
  function current(): Page {
    assert.ok(page, "App has drawn");
    return page;
  }
  const visibility = (state: string) => {
    Object.defineProperty(document, "visibilityState", { configurable: true, value: state });
    document.dispatchEvent(new Event("visibilitychange"));
  };
  let stop = () => {};
  const teardown = teardownOnce(t.signal, async () => {
    stop();
    options.diffed = previous;
    root.remove();
    await removeTestDom(win);
  });
  try {
    await act(async () => {
      stop = start(root, clients, 300_000);
      await turn();
    });
    assert.equal(firstDraw, scenario.steps[0].now);
    assert.equal(spend[0], BigInt(scenario.steps[0].now));
    let answered = 0;
    for (const [index, step] of scenario.steps.entries()) {
      if (step.event === "resume") visibility("hidden");
      if (step.name === "held-at-reset") {
        await act(() => visibility("visible"));
        assert.equal(reads.length, answered + 1, "next read held across reset");
      }
      t.mock.timers.setTime(step.now * 1000);
      if (step.event === "advance") {
        const calls = [reads.length, fake.calls.length, spend.length];
        await act(() => t.mock.timers.tick(0));
        assert.deepEqual([reads.length, fake.calls.length, spend.length], calls, "label-only redraw made no reads");
      } else if (step.event === "resume") {
        await act(() => t.mock.timers.tick(0));
        assert.equal(reads.length, answered, "hidden page did not fetch");
        await act(() => visibility("visible"));
        assert.equal(reads.length, answered + 1);
        assert.match(reads[answered].atFetch, /Fable 7d_oi Expired130s ago/, "foreground drew before fetching");
        await act(() => visibility("visible"));
        assert.equal(reads.length, answered + 1, "only one pending read");
      } else {
        if (answered === reads.length) await act(() => visibility("visible"));
        assert.equal(reads.length, answered + 1);
        const read = reads[answered++];
        await act(async () => {
          if (step.event === "failure") read.reject(new ConnectError("offline", Code.Unavailable));
          else {
            assert.ok(step.response);
            read.resolve(fromJson(UsageReadingsResponseSchema, step.response));
          }
          await turn();
        });
      }
      await act(turn);
      if (step.expected.legacyPercent !== undefined) {
        const quota = current().usage?.quota;
        assert.ok(quota);
        assert.equal(quota.mode, "Legacy");
        assert.equal(projectQuota(quota, current().now, () => []).mode, step.expected.mode);
        if (index === 0) {
          if (layout === "rail") await press(one(root, '.inbox-foot button[aria-label="Collapse the inbox"]'));
          await press(one(root, layout === "rail" ? ".rail .utile" : ".uband"));
        }
        checkLegacyMeters(root, layout, step.expected.legacyPercent, step.event === "failure");
        assert.deepEqual(writes(fake), []);
        continue;
      }
      checkModel(current(), scenario, step);
      if (legacy) {
        assert.match(one(root, ".uband .urow").textContent ?? "", /stored-old.*no reading yet/);
        assertNone(root.querySelector(".quota-trigger, .urow .bar"));
        await press(one(root, ".uband"));
        assert.equal(one(root, ".upop .up-nm").textContent, "stored-old");
        assert.match(one(root, ".upop .up-foot").textContent ?? "", /\$47\.43/);
        assert.deepEqual(sessions, [session]);
        assert.equal(one(root, ".title-row .usage-readout").textContent, "usage $3.77");
      } else {
        if (index === 0) {
          const before = [reads.length, fake.calls.length];
          if (layout === "rail") await press(one(root, '.inbox-foot button[aria-label="Collapse the inbox"]'));
          await press(one(root, layout === "rail" ? ".quota-tile" : ".quota-trigger"));
          assert.deepEqual([reads.length, fake.calls.length], before, "collapse and open share the page inventory");
        }
        checkScreen(root, layout, step, ids[0] ?? "");
      }
      assert.deepEqual(writes(fake), []);
      const outcome = legacy ? "drop, status-only, $47.43 spend and $3.77 session total" :
        Object.entries(step.expected.rows).map(([key, row]) => {
          const windows = Object.values(row.windows).map((w) =>
            `${w.label} ${w.percent === null ? w.status ?? w.freshness : `${w.percent}%`} (${w.reset})`);
          return `${key}${row.unavailable ? " Unavailable" : ""}: ${windows.join(", ")}`;
        }).join("; ") || "no rows";
      t.diagnostic(`${layout} ${scenario.key}/${step.name}: ${step.expected.mode}, model and screen checked: ${outcome}`);
    }
    assert.equal(reads.length, answered, "no unrequested reads");
    if (scenario.key === "mixed") {
      await controls(root, layout, fake, scenario.steps[scenario.steps.length - 1]);
      t.diagnostic(`${layout}: Use, cancel, refusal, confirmation, toast and default reread checked`);
    }
    stop();
    stop = () => {};
    visibility("visible");
    t.mock.timers.tick(300_000);
    assert.equal(reads.length, answered, "no usage calls after stop");
    assert.equal(root.childElementCount, 0);
  } finally {
    await teardown();
  }
}

for (const [key, title] of Object.entries(cases)) {
  test(`UsageAccounts: ${title}`, async (t) => {
    const scenario = scenarios.find((s) => s.key === key);
    assert.ok(scenario);
    await replay(t, scenario, "wide");
  });
}

// No stored ids or verified logins, even though both providers report the same
// native key. The answer to a pending call comes after the first window expires.
const nativePair: Scenario = {
  key: "native-pair", storedActions: {},
  steps: [
    {
      name: "both-native", now: 1800000000, event: "response",
      response: { accountSnapshot: { revision: "1", complete: true, rows: [
        { identity: { provider: "claude", sourceKey: "a" }, sources: [{ key: "a", kind: "native", host: "A" }],
          windows: [{ claim: "5h", observedAt: "1800000000", resetAt: "1800000001", utilization: 0.42 }] },
        { identity: { provider: "codex", sourceKey: "a" }, sources: [{ key: "a", kind: "native", host: "A" }],
          windows: [{ claim: "primary", observedAt: "1800000000", utilization: 0.18 }] },
      ] } },
      expected: { mode: "Complete", rows: {
        "claude/source/a": { label: "Account unknown", sources: ["a:native:A"], actions: [], windows: {
          "5h": { label: "5h", period: null, percent: 42, reset: 1, age: 0, freshness: "Unknown" },
        } },
        "codex/source/a": { label: "Account unknown", sources: ["a:native:A"], actions: [], windows: {
          primary: { label: "Primary", period: null, percent: 18, reset: "Reset unknown", age: 0, freshness: "Unknown" },
        } },
      } },
    },
    {
      name: "held-at-reset", now: 1800000001, event: "advance",
      expected: { mode: "Complete", rows: {
        "claude/source/a": { label: "Account unknown", sources: ["a:native:A"], actions: [], windows: {
          "5h": { label: "5h", period: null, percent: null, reset: "Expired", age: 1, freshness: "Expired" },
        } },
        "codex/source/a": { label: "Account unknown", sources: ["a:native:A"], actions: [], windows: {
          primary: { label: "Primary", period: null, percent: 18, reset: "Reset unknown", age: 1, freshness: "Unknown" },
        } },
      } },
    },
    { name: "pending-lands", now: 1800000002, event: "response",
      response: { accountSnapshot: { revision: "2", complete: true } }, expected: { mode: "Complete", rows: {} } },
  ],
};

test("UsageAccounts: wide rail and stacked phone detail", async (t) => {
  await t.test("wide: both providers native only", (sub) => replay(sub, nativePair, "wide"));
  for (const layout of ["rail", "phone"] as const) {
    for (const scenario of [...scenarios.filter((s) => s.key !== "legacy"), nativePair]) {
      await t.test(`${layout}: ${scenario.key}`, (sub) => replay(sub, scenario, layout));
    }
  }
});

function checkLegacyMeters(root: HTMLElement, layout: Layout, percent: number, failed: boolean) {
  const value = `${percent}%`;
  if (layout === "rail") {
    const tile = one(root, ".rail .utile");
    const summary = `stored-old · 5h ${value} · 7d no reading${failed ? " · Unavailable" : ""}`;
    assert.equal(tile.title, summary);
    assert.equal(tile.getAttribute("aria-label"), summary);
    assert.equal(tile.textContent, failed ? "!" : "");
    assert.equal(tile.querySelectorAll("circle.track").length, 2);
    const arc = one(tile, 'circle.arc[data-claim="5h"]');
    const length = 2 * Math.PI * 7;
    assert.equal(arc.getAttribute("stroke-dasharray"), `${(length * percent / 100).toFixed(1)} ${length.toFixed(1)}`);
  } else {
    const band = one(root, ".uband");
    assert.equal(one(band, ".urow .uname .t").textContent, "stored-old");
    assert.equal(one(band, ".urow .v").textContent, value);
    assert.equal(one(band, ".urow .bar i").style.width, value);
    assert.equal(band.querySelector(":scope > [role=status]")?.textContent, failed ? "Unavailable" : undefined);
    assert.match(one(band, ".uspend").textContent ?? "", /\$47\.43/);
  }
  const detail = one(root, '[role="dialog"][aria-label="Claude accounts"]');
  assert.equal(detail.classList.contains("sheet"), layout === "phone");
  assert.equal(one(detail, ".up-nm").textContent, "stored-old");
  assert.equal(one(detail, ".up-inuse").textContent, "in use");
  assert.equal(one(detail, ".up-win.d5 .up-v").textContent, value);
  assert.equal(one(detail, ".up-bar i").style.width, value);
  assert.equal(one(detail, ".up-r").textContent, failed ? "in 9m" : "in 10m");
  assert.equal(detail.textContent?.includes("Unavailable"), failed);
  assert.match(one(detail, ".up-foot").textContent ?? "", /\$47\.43/);
}

test("UsageAccounts: legacy meters survive failure and recover", async (t) => {
  const now = 1800000000;
  const live = (at: number, utilization: number): JsonValue => ({
    readings: [{ account: "old", claim: "5h", utilization, reset: String(at + 600), observed: String(at), status: "allowed" }],
  });
  const scenario: Scenario = {
    key: "legacy-refresh", storedActions: { old: [] },
    steps: [
      { name: "live", now, event: "response", response: live(now, 0.42),
        expected: { mode: "Legacy", rows: {}, legacyPercent: 42 } },
      { name: "offline", now: now + 60, event: "failure",
        expected: { mode: "Unavailable", rows: {}, legacyPercent: 42 } },
      { name: "recovered", now: now + 120, event: "response", response: live(now + 120, 0.67),
        expected: { mode: "Legacy", rows: {}, legacyPercent: 67 } },
    ],
  };
  for (const layout of ["wide", "rail", "phone"] as const) {
    await t.test(layout, (sub) => replay(sub, scenario, layout));
  }
});
