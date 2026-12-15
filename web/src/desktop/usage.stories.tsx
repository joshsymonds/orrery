import type { Stories } from "../catalog/story";
import { at } from "../fixtures/clock";
import { usageSpend } from "../fixtures/usage";
import { spendTotals } from "../usagemodel";
import { UsageDetail as Detail, UsageStrip as Strip } from "./usage";

const now = Number(at("@14:41"));
const sample = {
  now, spend: spendTotals(usageSpend, undefined), status: "",
  groups: [
    { provider:"Claude", account:"Work", extra:0, windows:[
      {slot:0,label:"5h",percent:64,reset:now+5520}, {slot:1,label:"7d",percent:32,reset:now+254400},
      {slot:2,label:"Fable",percent:18,reset:now+254400},
    ]},
    { provider:"Codex", account:"Personal", extra:0, windows:[
      {slot:0,label:"5h",percent:31,reset:now+8760}, {slot:1,label:"7d",percent:48,reset:now+117600},
    ]},
  ],
};
const noPress = () => undefined;

export const UsageStrip: Stories = {
  providers: () => <div class="dt-workspace"><div class="dt-usage"><Strip {...sample} open={false} toggle={noPress}/></div></div>,
};
export const UsageDetail: Stories = {
  resets: () => <div class="dt-workspace"><div class="dt-usage"><div class="upop"><Detail {...sample} close={noPress}/></div></div></div>,
};
