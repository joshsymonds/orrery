import assert from "node:assert/strict";
import { test } from "node:test";
import { create } from "@bufbuild/protobuf";
import { render } from "preact";
import { act } from "preact/test-utils";
import { createRouterTransport } from "@connectrpc/connect";
import { createClients } from "../client";
import { accountsServe } from "../fixtures/accounts";
import { turn } from "../testwait";
import { AccountSchema, RouteRegistrySchema } from "../gen/vada/v1/accounts_pb";
import { UsageReadingSchema } from "../gen/vada/v1/usage_pb";
import { installTestDom, removeTestDom } from "../testdom";
import { noUsage } from "../usagedata";
import { bandRows, spendTotals } from "../usagemodel";
import type { QuotaKey } from "../usagequota";
import type { QuotaRowView, QuotaWindowView } from "../usagequotaview";
import { createFixtureTransport } from "../fixtures/transport";
import { UsageDetail, UsageStrip, usageGroups } from "./usage";

const now = 1800000000;
function reading(claim: string, label: string, percent: number): QuotaWindowView {
  return { claim, label, percent, reset: 5520, age: 5, freshness: "Fresh" };
}
function row(provider: string, label: string, ...windows: QuotaWindowView[]): QuotaRowView {
  return { kind: "account", key: label as QuotaKey, provider, label, accountKey: label, sources: [], windows,
    unavailable: false, actions: [], current: true };
}

test("the strip uses current accounts, stable window order, reported periods, local reset times and actual billing", async () => {
  const other = row("claude", "Other");
  const rows: QuotaRowView[] = [
    row("codex", "Personal", reading("secondary", "Secondary 7d", 48), reading("primary", "Primary 4h", 31)),
    {...other, kind:"account", accountKey:"Other", current:false, isDefault:true},
    row("claude", "Work", reading("7d_oi","Fable 7d_oi",18), reading("5h","5h",64), reading("7d","7d",32)),
  ];
  const groups = usageGroups([], {mode:"Complete", rows}, now);
  const spend = {...spendTotals(null, undefined), billed:128600000000n};
  const props = {groups, now, spend, status:""};
  const win = installTestDom();
  const root = document.createElement("div");
  try {
    render(<UsageStrip {...props} open={false} toggle={() => {}}/>, root);
    const text = (selector:string) => [...root.querySelectorAll(selector)].map(el => el.textContent);
    assert.deepEqual(text(".u-account"), ["Work","Personal"]);
    assert.deepEqual(text(".u-metric"), ["5h64%","7d32%","Fable18%","4h31%","7d48%"]);
    assert.deepEqual(text(".u-clock"), ["1h 32m","1h 32m"]);
    assert.deepEqual(text(".u-total b"), ["$128.60"]);
    assert.deepEqual(text(".u-name small"), []);
    // Claude may only supply weekly windows. Codex can reverse the primary and secondary durations.
    const weekly = {...reading("7d","7d",42), reset:4*86400+20*3600};
    const missing = {...reading("5h","5h",0), reset:"Expired" as const, freshness:"Expired" as const};
    const inventory = [
      row("claude", "Work", weekly, {...weekly,claim:"7d_oi", label:"Fable 7d_oi"}),
      row("codex", "Personal", {...weekly,claim:"primary",label:"Primary 7d"}, reading("secondary","Secondary 5h",12)),
    ];
    const draw = (rows: QuotaRowView[]) => render(<UsageStrip {...props}
      groups={usageGroups([], {mode:"Complete",rows},now)} open={false} toggle={() => {}}/>,root);
    draw(inventory);
    assert.deepEqual(text(".u-clock"), ["4d 20h","1h 32m"]);
    assert.match(root.querySelector(".u-clock")!.getAttribute("title")!, /^7d resets /);
    draw([row("claude","Work",missing,{...weekly,limited:true})]);
    assert.deepEqual(text(".u-clock"), ["4d 20h"]);
    assert.ok(root.querySelector(".u-note"));
    draw([row("claude","Work",{...weekly,reset:"Reset unknown"})]);
    assert.deepEqual(text(".u-clock"), []);
    assert.deepEqual(text(".u-note"), ["Reset unknown"]);
    render(<UsageDetail {...props} clients={createFixtureTransport().clients} select={() => {}} refresh={async () => {}} onAccounts={() => {}} close={() => {}}/>,root);
    assert.ok(root.querySelector('.u-reset[title^="5h resets"]'));
    assert.deepEqual(text(".u-tabs button"),["Claude","Codex"]);
    assert.equal(root.querySelectorAll(".u-use,.u-delete").length,0);
  } finally {
    render(null, root);
    await removeTestDom(win);
  }
});

test("the latest usable verified Codex reading wins independently of source and key order", () => {
  const sample = (key:string, percent:number, age:number): QuotaRowView => ({
    ...row("codex","Account",{...reading("primary","Primary 7d",percent),age}),
    kind:"account", key:key as QuotaKey, accountKey:key, current:undefined,
  });
  const old = sample("old",55,28800);
  const latest = sample("latest",1,25);
  const unknown: QuotaRowView = {
    ...sample("source",57,1), kind:"source", sourceKey:"source", actions:[],
  };
  const expired = sample("expired",90,2);
  expired.windows = [{...expired.windows[0],reset:"Expired",freshness:"Expired"}];
  for (const rows of [[old,unknown,expired,latest],[latest,expired,unknown,old]]) {
    const [group] = usageGroups([],{mode:"Complete",rows},now);
    assert.equal(group.windows[0].percent,1);
    assert.deepEqual(group.items.map(item => item.key),["latest"]);
    assert.equal(group.passed,undefined);
    assert.equal(rows.length,4);
  }
  const [fallback] = usageGroups([],{mode:"Complete",rows:[unknown]},now);
  assert.equal(fallback.windows[0].percent,57);
  assert.equal(fallback.passed,undefined);
});

test("one control per stored ID, only successful checks count, all readings remain inspectable", async () => {
  const accounts = ["active","active","unknown","rejected","expired",""].map((accessStatus,i) =>
    create(AccountSchema,{id:String(i),name:"Shared",accessStatus,lastPingAt:i<5 ? BigInt(now-5) : undefined}));
  const rows = bandRows({...noUsage,accounts,defaultAccount:"0"},now);
  const sample = (key:string, id:string, age:number, percent:number): QuotaRowView => ({
    ...row("claude","Shared",{...reading("5h","5h",percent),age}),
    kind:"account", key:key as QuotaKey, accountKey:key, storedAccountId:id, current:undefined,
  });
  const source: QuotaRowView = {
    ...row("claude","Unknown",reading("5h","5h",99)), kind:"source",sourceKey:"unknown",actions:[],
  };
  const quota = {mode:"Complete" as const,rows:[source,sample("old","0",500,55),sample("new","0",25,0),sample("other","1",1,72)]};
  const groups = usageGroups(rows,quota,now);
  assert.equal(groups[0].windows[0].percent,0);
  assert.equal(groups[0].items.length,accounts.length);
  const win = installTestDom();
  const root = document.createElement("div");
  const props = {groups,now,spend:null,status:""};
  try {
    render(<UsageStrip {...props} open={false} toggle={() => {}}/>,root);
    assert.equal(root.querySelector(".u-name small")?.textContent,"2");
    render(<UsageDetail {...props} quota={quota} clients={createFixtureTransport().clients}
      select={() => {}} refresh={async () => {}} onAccounts={() => {}} close={() => {}}/>,root);
    assert.equal(root.querySelector(".u-tabs small")?.textContent,"2");
    assert.equal(root.querySelectorAll(".u-record[data-account='0']").length,1);
    assert.equal(root.querySelectorAll(".u-breakdown .quota-row").length,4);
    assert.equal(root.querySelector('[data-account="0"] .u-who b')?.textContent,"Shared · 0");
    assert.equal(root.querySelector('[data-account="1"] .u-delete')?.getAttribute("aria-label"),"Remove Shared · 1");
    assert.equal(root.querySelectorAll(".u-rows .u-delete").length,accounts.length);
  } finally {
    render(null,root);
    await removeTestDom(win);
  }
  assert.equal(usageGroups(rows.slice(2),undefined,now)[0].passed,0);
});

test("expired and absent readings never become zero usage and legacy accounts still show their meters", () => {
  const expired = {...reading("primary","Primary",84), reset:"Expired" as const};
  const [group] = usageGroups([], {mode:"Complete", rows:[row("codex","Work",expired)]}, now);
  assert.equal(group.windows[0].percent,null);
  assert.equal(group.windows[0].reset,null);
  assert.deepEqual(usageGroups([],undefined,now),[]);
  const rows = bandRows({...noUsage, accounts:[create(AccountSchema,{id:"a",name:"Work"})],
    readings:[create(UsageReadingSchema,{account:"a",claim:"5h",utilization:0.71,observed:BigInt(now)})]},now);
  assert.equal(usageGroups(rows,undefined,now)[0].windows[0].percent,71);
});

test("desktop usage links controls only by stored ID and distinguishes access from quota expiry", async () => {
  const win = installTestDom();
  const root = document.createElement("div");
  document.body.append(root);
  const accounts = ["main","spare","expired"].map(id => create(AccountSchema,{
    id,name:id,provider:"anthropic",plan:"Max",accessStatus:id === "expired" ? "expired" : "active",
    lastPingAt:BigInt(now-120),
  }));
  const fake = accountsServe({accounts,registry:create(RouteRegistrySchema),defaultAccount:"main"});
  const clients = createClients(createRouterTransport(router => fake.register(router)));
  const rows = bandRows({...noUsage,accounts,defaultAccount:"main"},now);
  const oldWindow = {...reading("5h","5h",50),reset:"Expired" as const,freshness:"Expired" as const};
  const linked: QuotaRowView = {...row("claude","spare",oldWindow),kind:"account",accountKey:"other",
    storedAccountId:"spare",current:false};
  const unlinked = {...row("claude","main"),key:"unlinked" as QuotaKey};
  const draw = (samples:QuotaRowView[], listing = rows) => act(() => {
    render(<UsageDetail groups={usageGroups(listing,{mode:"Complete",rows:samples},now)} now={now} spend={null} status=""
      clients={clients} close={() => {}} select={() => {}} refresh={async () => {}} onAccounts={() => {}}/>,root);
  });
  const click = async (selector:string) => {
    const button = root.querySelector<HTMLButtonElement>(selector);
    assert.ok(button,selector);
    await act(async () => {button.click();await turn();});
  };
  try {
    await draw([linked,unlinked]);
    assert.equal(root.querySelectorAll(".u-rows .u-record").length,4);
    assert.equal(root.querySelectorAll(".u-record:not([data-account]) button").length,0);
    assert.equal(root.querySelector('[data-account="spare"] .u-access')?.textContent,"Active");
    assert.equal(root.querySelector('[data-account="expired"] .u-ping')?.textContent,"2m ago");
    assert.equal(root.querySelector('[data-account="expired"] .u-access')?.textContent,"Expired");
    assert.equal(root.querySelectorAll('[data-account="expired"] .u-use').length,0);
    await click(".u-use");
    await draw([unlinked]);
    assert.equal(root.querySelectorAll("dialog[open]").length,0,"confirmation dropped when link disappears");
    await draw([linked,unlinked]);
    await click(".u-use");
    const duplicate = create(AccountSchema,{id:"another",name:"spare",provider:"anthropic"});
    await draw([linked,unlinked],bandRows({...noUsage,accounts:[...accounts,duplicate],defaultAccount:"main"},now));
    assert.equal(root.querySelectorAll("dialog[open]").length,0,"confirmation dropped when the displayed name changes");
    await click('[data-account="spare"] .u-use');
    assert.equal(root.querySelector("#usage-action")?.textContent,"Use spare · spare by default?");
    await click("dialog .u-buttons button");
    await draw([linked,unlinked]);
    await click(".u-use");
    assert.equal(fake.calls.length,0);
    await click("dialog .u-primary");
    await click('[data-account="expired"] .u-delete');
    await click("dialog .u-danger");
    await click("footer .u-primary");
    assert.ok(root.querySelector("dialog input[type=password]"));
    await click(".acc-add .btn.primary");
    assert.deepEqual(fake.calls.map(call => call.method),["Accounts.SetDefault","Accounts.Remove","Accounts.Add"]);
    const [use,remove] = fake.calls;
    assert.ok(use.method === "Accounts.SetDefault" && use.request.account === "spare");
    assert.ok(remove.method === "Accounts.Remove" && remove.request.id === "expired");
    assert.equal(root.querySelectorAll("input[type=password]").length,0);
  } finally {
    await act(() => render(null,root));
    await removeTestDom(win);
  }
});
