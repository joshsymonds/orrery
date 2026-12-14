import { randomUUID } from "node:crypto";
import { writeFileSync } from "node:fs";
import { arch, release } from "node:os";
import type {Scenario} from "./api";

// Persist measurements only. Never serialize arbitrary field names, errors,
// screenshots of the app, request bodies, or even snippets of page text.
const metrics = new Set(["x","y","width","height","focused","count","bytes","ok","matched","changed","before","after","rss","cpu","calls"]);
export function redact(data: unknown):string {
  return JSON.stringify(data, (key,value) => {
    if(key && !metrics.has(key)) return undefined;
    if(typeof value==="number" || typeof value==="boolean" || value===null) return value;
    if(typeof value==="object" && !Array.isArray(value)) return value;
    return "[redacted]";
  });
}
export function report(scenario: Scenario) {
  const expected=scenario?.assertions;
  if(!Array.isArray(expected)||!expected.length||expected.some(n=>typeof n!=="string"||!n.trim())||
      new Set(expected).size!==expected.length||typeof scenario.run!=="function") throw Error("invalid scenario");
  const results=new Map<string,boolean>();
  let failed=false;
  return {
    assert(name:string,passed:boolean){
      const ok=expected.includes(name)&&passed===true&&!results.has(name);
      if(expected.includes(name)) results.set(name,ok);
      console.log(ok?"PASS":"FAIL",expected.includes(name)?name:"undeclared assertion");
      if(!ok){failed=true;throw Error("assertion failed")}
    },
    finish(){
      if(failed||expected.some(name=>!results.get(name))) throw Error("missing assertion");
    },
    records(){return expected.map(name=>({name,passed:results.get(name)===true}))}
  };
}

export function artifacts(mode:string){
  const attempt=randomUUID();
  const events:unknown[]=[];
  const actions=new Set(["seed","authorize","online","hold","release","stream","fail","complete","launch","drag","close","background","observe","match","keyboard","pointer","comparison","browser"]);
  return {
    trace(name:string,data:unknown){
      events.push({action:actions.has(name)?name:"scenario",data:JSON.parse(redact(data))});
    },
    save(stage:string,records:unknown){
      const summary={mode,attempt,revision:process.env.REVISION,niri:process.env.NIRI_REV,
        environment:{arch:arch(),kernel:release(),node:process.version},stage,records,events,
        resources:process.resourceUsage()};
      writeFileSync(process.env.ARTIFACTS+"/report.json",JSON.stringify(summary,null,2));
      console.log("Sanitized report.json",mode,attempt,stage,events.length,"events, max RSS",summary.resources.maxRSS,"KiB");
    }
  }
}
