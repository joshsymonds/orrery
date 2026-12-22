import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test, type TestContext } from "node:test";

import { create } from "@bufbuild/protobuf";
import { createRouterTransport } from "@connectrpc/connect";
import { render } from "preact";
import { act } from "preact/test-utils";

import { createClients } from "./client";
import { accountsServe } from "./fixtures/accounts";
import { AccountSchema, RouteRegistrySchema } from "./gen/orrery/v1/accounts_pb";
import { UsageAccountSnapshot_SourceSchema } from "./gen/orrery/v1/usage_pb";
import { mockTimers } from "./testclock";
import { installTestDom, removeTestDom, teardownOnce } from "./testdom";
import { turn } from "./testwait";
import { QuotaRows, UsageBand } from "./usageband";
import { noUsage } from "./usagedata";
import { bandRows } from "./usagemodel";
import { UsagePopover } from "./usagepopover";
import type { QuotaKey } from "./usagequota";
import type { QuotaRowView, QuotaView, QuotaWindowView } from "./usagequotaview";
import { UsageRailTile } from "./usagerail";

const now = 1800000000;
const noop = () => {};
const dismiss = { onClose: noop, onAccounts: noop };

function sample(claim: string, label: string, percent: number): QuotaWindowView {
  return { claim, label, percent, reset: 90, age: 10, freshness: "Fresh" };
}

const max: QuotaRowView = {
  provider: "claude", kind: "account", key: "claude/max" as QuotaKey, accountKey: "max", label: "Max",
  sources: [], unavailable: false, actions: [], current: true,
  windows: [sample("5h", "5h", 42), sample("7d", "7d", 30), sample("7d_oi", "Fable 7d_oi", 21)],
};
const work: QuotaRowView = {
  ...max, provider: "codex", key: "codex/work" as QuotaKey, accountKey: "work", label: "Work", current: false,
  windows: [sample("primary", "Primary 7d", 36), sample("secondary", "Secondary 5h", 12)],
};
const source: QuotaRowView = {
  provider: "codex", kind: "source", key: "source/work" as QuotaKey, sourceKey: "work", label: "Work",
  sources: [create(UsageAccountSnapshot_SourceSchema, { key: "work", kind: "native", host: "A" })],
  unavailable: false, actions: [], windows: [{ ...sample("primary", "Primary", 18), reset: "Reset unknown" }],
};

function page(t: TestContext) {
  mockTimers(t, ["setTimeout", "setInterval"]);
  const window = installTestDom();
  const root = document.createElement("div");
  document.body.append(root);
  t.after(teardownOnce(t.signal, async () => {
    await act(() => { render(null, root); });
    await removeTestDom(window);
  }));
  function get(selector: string) {
    const element = root.querySelector<HTMLElement>(selector);
    assert.ok(element, selector);
    return element;
  }
  return { root, get };
}

test("QuotaView: unreported columns follow the identified group", async (t) => {
  const { root, get } = page(t);
  const show = (rows: QuotaRowView[]) => act(() => {
    render(<UsageBand quota={{ mode: "Complete", rows }} now={now} spend={null} onOpen={noop} onAccounts={noop} />, root);
  });
  await show([{ ...max, windows: max.windows.slice(1) }, { ...work, windows: work.windows.slice(0, 1) },
    { ...source, windows: work.windows }]);
  assert.equal(get(".quota-head").textContent, "Claude7dFableResets");
  assert.equal(get(".codex .quota-head").textContent, "CodexPrimaryResets");
  assert.deepEqual(Array.from(root.querySelectorAll<HTMLElement>(".bar i"), bar => bar.style.width), ["30%", "21%", "36%"]);
  await show([max, work]);
  assert.equal(get(".quota-head").textContent, "Claude5h7dFableResets");
  assert.equal(get(".codex .quota-head").textContent, "CodexPrimarySecondaryResets");
});

test("QuotaView: five accounts stay five when eleven paths lack identity", async (t) => {
  const { root, get } = page(t);
  const accounts = ["Max", "Studio", "Personal", "Team"].map(label => ({
    ...max, label, accountKey: label, key: label as QuotaKey,
  }));
  const paths = Array.from({ length: 11 }, (_, i) => ({ ...source, key: String(i) as QuotaKey, sourceKey: String(i) }));
  const quota: QuotaView = { mode: "Complete", rows: [...accounts, work, ...paths] };
  await act(() => {
    render(<>
      <UsageBand quota={quota} now={now} spend={null} onOpen={noop} onAccounts={noop} />
      <QuotaRows view={quota} detail now={now} />
    </>, root);
  });
  assert.equal(root.querySelectorAll(".uband .quota-row").length, 5);
  assert.equal(root.querySelectorAll(".uband .bar").length, 14);
  assert.equal(root.querySelectorAll(".detail > .quota-row").length, 5);
  assert.equal(root.querySelectorAll("details .quota-row").length, 11);
  assert.equal(get("details").hasAttribute("open"), false);
  assert.equal(get("summary").textContent, "Unattributed readings (11)");
});

test("QuotaView: provider meters and rail access", async (t) => {
  const { root, get } = page(t);
  const quota: QuotaView = { mode: "Complete", rows: [max, work, source] };
  const presses: string[] = [];
  const spend = { billed: 3000000000n, list: 4000000000n, seats: [], subscriptionList: 1000000000n };
  await act(() => {
    render(<>
      <UsageBand quota={quota} now={now} spend={spend} onOpen={() => presses.push("band")} onAccounts={() => presses.push("gear")} />
      <UsageRailTile quota={quota} onOpen={() => presses.push("tile")} />
    </>, root);
  });
  assert.match(get(".uspend").textContent ?? "", /Billed 7d.*\$3.*list \$4/);
  const tile = get(".utile");
  for (const summary of ["Claude · Max 5h 42% · 7d 30% · Fable 21%", "Codex · Work Primary 7d 36% · Secondary 5h 12%"]) {
    assert.ok(get(".quota-trigger").getAttribute("aria-label")?.includes(summary), summary);
    assert.ok(tile.getAttribute("aria-label")?.includes(summary), summary);
  }
  assert.match(tile.textContent ?? "", /Claude.*Codex/);
  assert.equal(get('.arc[data-claim="7d"]').getAttribute("r"), "12");
  assert.equal(get('.arc[data-claim="5h"]').getAttribute("r"), "7");
  assert.deepEqual(Array.from(root.querySelectorAll<HTMLElement>(".bar i"), (bar) => bar.style.width),
    ["42%", "30%", "21%", "36%", "12%"]);
  assert.doesNotMatch(get(".uband").textContent ?? "", /Account unknown|host A/);
  assert.match(get(".uband").textContent ?? "", /Claude5h7dFable.*Max.*CodexPrimarySecondary.*Work.*7d 36%.*5h 12%/);
  get(".quota-trigger").click();
  get(".ctlq").click();
  tile.click();
  assert.deepEqual(presses, ["band", "gear", "tile"]);
  const other: QuotaRowView = { ...work, key: "codex/other" as QuotaKey, accountKey: "other", isDefault: true,
    windows: [sample("secondary", "Secondary 7d", 0), sample("primary", "Primary 5h", 9)] };
  await act(() => { render(<UsageRailTile quota={{ mode: "Complete", rows: [work, other] }} onOpen={noop} />, root); });
  const tip = get(".utile").getAttribute("aria-label") ?? "";
  assert.match(tip, /Work · work Primary 7d 36%.*Work · other Secondary 7d 0% · Primary 5h 9% Default/);
  assert.doesNotMatch(tip, /Current/);
  assert.equal(root.querySelectorAll(".ring").length, 0);
});

test("QuotaView: window detail and stacked phone sheet", async (t) => {
  const { root, get } = page(t);
  const row: QuotaRowView = { ...max, unavailable: true, windows: [
    { ...max.windows[0], status: "allowed", limited: false },
    { ...max.windows[1], percent: null, reset: "Expired", freshness: "Expired", age: 200 },
    { ...max.windows[2], reset: "Reset unknown", age: 150, freshness: "Stale", limited: true, status: "rejected" },
  ] };
  const missing: QuotaRowView = { ...work, windows: [
    { ...work.windows[0], percent: null, status: "rejected", age: 4, reset: 18 },
    { ...work.windows[1], percent: null, freshness: "No reading yet", age: null, reset: "Reset unknown" },
  ] };
  const draw = (quota: QuotaView, narrow: boolean) => act(() => {
    render(<UsagePopover {...dismiss} quota={quota} now={now} narrow={narrow} />, root);
  });
  await draw({ mode: "Unavailable", rows: [] }, false);
  assert.match(get(".upop").textContent ?? "", /Unavailable/);
  await draw({ mode: "Complete", rows: [] }, false);
  assert.match(get(".upop").textContent ?? "", /No quota accounts/);
  assert.doesNotMatch(root.textContent ?? "", /Unavailable|No reading yet/);
  await draw({ mode: "Unavailable", rows: [row, missing, source] }, true);
  const css = readFileSync(new URL("../src/style.css", import.meta.url), "utf8");
  assert.match(css, /\.sheet \.quota-windows \{[^}]*grid-template-columns: minmax\(0, 1fr\);/);
  assert.match(css, /\.upop\.quota-pop \{[^}]*max-height:[^}]*overflow-y: auto/);
  const sheet = get(".sheet .sheet-body .quota-list.detail");
  assert.match(sheet.textContent ?? "", /Unavailable.*Claude · Max.*Current · Unavailable.*Codex · Work.*Account unknown · host A/);
  const windows = sheet.querySelectorAll(".quota-window");
  assert.match(windows[0].textContent ?? "", /5h 42%.*Resets in 90s · 10s ago · Fresh · allowed · Not limited/);
  assert.match(windows[1].textContent ?? "", /7d Expired.*200s ago/);
  assert.doesNotMatch(windows[1].textContent ?? "", /%|limit/i);
  assert.equal(windows[1].querySelectorAll(".bar").length, 0);
  assert.match(windows[2].textContent ?? "", /Fable 7d_oi 21%.*Reset unknown · 150s ago · Stale · rejected · Limited/);
  assert.equal(windows[2].querySelector<HTMLElement>("i")?.style.width, "21%");
  assert.match(windows[3].textContent ?? "", /Primary 7d rejected.*18s · 4s ago · Fresh · Limit unknown/);
  assert.equal(windows[4].textContent, "Secondary 5h No reading yet");
  assert.equal(sheet.querySelectorAll(".bar").length, 3);
});

test("QuotaView: stored controls never transfer to sources", async (t) => {
  const { root, get } = page(t);
  const accounts = [create(AccountSchema, { id: "stored", name: "Work", provider: "claude" })];
  const fake = accountsServe({ accounts, registry: create(RouteRegistrySchema), defaultAccount: "" });
  const clients = createClients(createRouterTransport((router) => fake.register(router)));
  const done: string[] = [];
  const use = { accounts: clients.accounts, onDone: (id: string) => done.push(id), onRead: noop };
  const linked: QuotaRowView = { ...max, storedAccountId: "stored", actions: ["use"] };
  const rows = bandRows({ ...noUsage, accounts, answered: true }, now);
  const draw = (samples: QuotaRowView[], narrow: boolean, stored = true) => act(() => {
    render(<UsagePopover {...dismiss} quota={{ mode: "Complete", rows: samples }} rows={stored ? rows : []}
      now={now} use={use} narrow={narrow} />, root);
  });
  for (const narrow of [false, true]) {
    await draw([linked, source], narrow);
    assert.equal(root.querySelectorAll(".quota-row button, .quota-row a").length, 0);
    await act(() => get(".stored-table .up-use").click());
    assert.match(root.textContent ?? "", /Make Work the default\?/);
    await draw([source], narrow);
    assert.doesNotMatch(root.textContent ?? "", /Make default|Make Work/);
    await draw([source], narrow, false);
    assert.equal(root.querySelectorAll(".up-use, .btn.primary, .quota-row button").length, 0);
  }
  assert.equal(fake.calls.length, 0);
  await draw([source, linked], false);
  await act(() => get(".stored-table .up-use").click());
  await act(async () => { get(".up-ask .btn.primary").click(); await turn(); });
  assert.deepEqual(fake.calls.flatMap((call) => call.method === "Accounts.SetDefault" ? [call.request.account] : []), ["stored"]);
  assert.deepEqual(done, ["stored"]);
});

test("Node subscriptions show each Google group and distinguish missing Muse allowance from zero", async (t) => {
  const { root, get } = page(t);
  const rows: QuotaRowView[] = [
    { ...source, key: "ag/g" as QuotaKey, provider: "antigravity", label: "Gemini Models · studio",
      windows: [sample("5h", "5h", 0), sample("weekly", "Weekly", 24)] },
    { ...source, key: "ag/c" as QuotaKey, provider: "antigravity", label: "Claude and GPT models · studio",
      windows: [sample("5h", "5h", 8)] },
    { ...source, key: "m/s" as QuotaKey, provider: "muse", label: "studio",
      windows: [{ ...sample("current", "Current", 0), percent: null, freshness: "No reading yet" }] },
  ];
  await act(() => {
    render(<QuotaRows view={{ mode: "Complete", rows }} now={now} />, root);
  });
  assert.match(get(".antigravity").textContent ?? "", /Gemini Models · studio0%24%/);
  assert.match(get(".antigravity").textContent ?? "", /Claude and GPT models · studio8%/);
  assert.match(get(".muse").textContent ?? "", /No reading yet/);
  assert.doesNotMatch(get(".muse").textContent ?? "", /0%/);
});
