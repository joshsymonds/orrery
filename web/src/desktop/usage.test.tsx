import assert from "node:assert/strict";
import { test } from "node:test";
import { create } from "@bufbuild/protobuf";
import { render } from "preact";
import { AccountSchema } from "../gen/orrery/v1/accounts_pb";
import { UsageReadingSchema } from "../gen/orrery/v1/usage_pb";
import { installTestDom, removeTestDom } from "../testdom";
import { noUsage } from "../usagedata";
import { bandRows, spendTotals } from "../usagemodel";
import type { QuotaKey } from "../usagequota";
import type { QuotaRowView, QuotaWindowView } from "../usagequotaview";
import { UsageStrip, UsageDetail, usageGroups } from "./usage";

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
    assert.deepEqual(text(".u-name small"), ["+1"]);
    render(<UsageDetail {...props} close={() => {}}/>,root);
    assert.equal(text(".u-row > span:last-child")[0],new Date((now+5520)*1000).toLocaleString(undefined,
      {weekday:"short",hour:"numeric",minute:"2-digit"}));
  } finally {
    render(null, root);
    await removeTestDom(win);
  }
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
