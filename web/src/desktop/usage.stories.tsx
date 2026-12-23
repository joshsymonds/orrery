import { create } from "@bufbuild/protobuf";
import { useState } from "preact/hooks";
import type { Stories } from "../catalog/story";
import { at } from "../fixtures/clock";
import { createFixtureTransport } from "../fixtures/transport";
import { usageSpend } from "../fixtures/usage";
import { AccountSchema } from "../gen/orrery/v1/accounts_pb";
import { noUsage } from "../usagedata";
import { bandRows, spendTotals } from "../usagemodel";
import { UsageDetail as Detail, UsageStrip as Strip, usageGroups } from "./usage";
import type { QuotaKey } from "../usagequota";
import type { QuotaView } from "../usagequotaview";

const now = Number(at("@14:41"));
const accounts = ["Personal","Studio","Research","Orrery","Projects","Sandbox","Archive","Lab","Writing","Backup"]
  .map((name,i) => create(AccountSchema,{name,id:name,provider:"anthropic",plan:i%3 ? "Max" : "Pro",
    accessStatus:[2,6].includes(i) ? "expired" : i===8 ? "unknown" : "active", lastPingAt:BigInt(now-60*(i+1))}));
const rows = bandRows({...noUsage,accounts,defaultAccount:accounts[0].id},now);
const quota: QuotaView = {mode:"Complete",rows:[
  ...accounts.map((account,i) => ({
    provider:"claude",label:account.name,storedAccountId:account.id,
    samples:account.accessStatus === "active" ? [["5h",i ? 10*i : null],["7d",61-i*4],["7d_oi",17+i]] as const : [],
  })),
  {provider:"codex",label:"Personal",samples:[["secondary",54]] as const},
  {provider:"antigravity",label:"Gemini Models",samples:[["5h",0],["weekly",0]] as const},
  {provider:"muse",label:"vermissian",samples:[["current",null],["weekly",null]] as const},
].map(({samples,...item}) => ({
  ...item,kind:"account",key:item.label+item.provider as QuotaKey,accountKey:item.label,actions:[],sources:[],unavailable:false,
  windows:samples.map(([claim,percent]) => ({
    claim,percent,label:claim==="secondary" ? "Secondary 7d" : claim==="weekly" ? "Weekly" : claim,
    age:60,reset:percent===null ? "Reset unknown" as const : claim==="5h" ? 5520 : 187200,
    freshness:percent===null ? "No reading yet" as const : "Fresh" as const,
  })),
}))};
const sample = {now,spend:spendTotals(usageSpend,undefined),status:"",groups:usageGroups(rows,quota,now)};
const clients = createFixtureTransport().clients;
function Example({expanded=false}) {
  const [open,setOpen] = useState(expanded);
  const [selected,select] = useState("Claude");
  return <div class="dt-workspace"><div class="dt-usage">
    <Strip {...sample} selected={selected} open={open} toggle={name => {
      if (name) select(name);
      setOpen(!open || !!name && name!==selected);
    }}/>
    {open && <Detail {...sample} quota={quota} selected={selected} select={select} clients={clients}
      refresh={async () => {}} onAccounts={() => {}} close={() => setOpen(false)}/>}
  </div></div>;
}
export const UsageStrip: Stories = {providers: () => <Example/>};
export const UsageDetail: Stories = {resets: () => <Example expanded/>};
