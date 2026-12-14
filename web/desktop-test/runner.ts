import {realpathSync} from "node:fs";
import {chromium} from "playwright-core";
import {once} from "node:events";
import type {Capture,Scenario} from "./api";
import {artifacts,redact,report} from "./report";
import {service} from "./service";
import {compositor,start} from "./compositor";
import {driver} from "./driver";

const mode=process.argv[2];
const {trace,save}=artifacts(mode);
let stage="scenario";
let results:ReturnType<typeof report>|undefined;

async function main(){
  // The entry point binds this module to exactly one canonical scenario.
  const module=require("desktop-scenario");
  const scenario:Scenario=module.default??module.scenario??module[mode]??module.scenarios?.[mode];
  results=report(scenario);
  const cleanup:Array<()=>Promise<void>>=[];
  try{
    stage="compositor";
    const niri=await start();
    const ended=once(niri,"exit");
    cleanup.push(async()=>{
      if(!niri.kill())throw Error("compositor lost");
      await ended;
    });
    stage="service";
    const fixture=await service(trace);
    cleanup.push(fixture.close);
    const installed=driver(fixture.api.origin,trace);
    cleanup.push(installed.close);
    const capture:Capture={
      service:fixture.api,installed:installed.api,compositor,
      async browser(origin){
        if(origin!==fixture.api.origin)throw Error("unknown origin");
        const browser=await chromium.launch({headless:true,executablePath:process.env.CHROMIUM});
        cleanup.push(()=>browser.close());
        const page=await browser.newPage();
        const response=await page.goto(origin);
        trace("browser",{ok:response?.ok()});
        return page;
      },
      assert:results.assert,trace,redact
    };
    stage="assertions";
    if(mode==="combined") console.log("Revision",process.env.REVISION,"package",realpathSync(process.env.HOME+"/profile/bin/orrery-desktop"));
    await scenario.run(capture);
    results.finish();
    stage="controls";
    await fixture.complete();
    stage="cleanup";
  }finally{
    let failed=false;
    for(const close of cleanup.reverse()){
      try{await close()}catch{failed=true}
    }
    if(failed)throw Error("cleanup failed");
  }
  stage="complete";
}
main().catch(error=>{
  for(const record of results?.records()??[]) {
    if(!record.passed) console.error("Unproved assertion",record.name);
  }
  const frame=String(error?.stack).match(/run.cjs:\d+:\d+/)?.[0];
  console.error("FAIL",mode,stage,frame??"");
  process.exitCode=1;
}).finally(()=>save(stage,results?.records()??[]));
