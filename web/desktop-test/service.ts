import {spawn} from "node:child_process";
import {randomUUID} from "node:crypto";
import {once} from "node:events";
import {createInterface} from "node:readline";
import type {SyntheticService} from "./api";

export async function service(trace:(name:string,data:unknown)=>void) {
  const cwd=process.env.HOME!;
  const child=spawn(cwd+"/service",[],{cwd,stdio:["pipe","pipe","inherit"]});
  const closed=once(child,"close");
  const lines=createInterface({input:child.stdout})[Symbol.asyncIterator]();
  async function read(){
    const line=await lines.next();
    if(line.done) throw Error("service ended");
    return JSON.parse(line.value);
  }
  const origin:string=await read();
  async function control(op:string, fields:object={}){
    child.stdin.write(JSON.stringify({op,...fields})+"\n");
    const {ok,data}=await read();
    if(!ok) throw Error("control rejected");
    if(op!=="calls") trace(op,{ok});
    return data;
  }
  const api:SyntheticService={
    origin,
    discovery:(ownerScope,checkouts)=>control("discovery",{ownerScope,checkouts}),
    seed:rows=>control("seed",{rows}),
    authorize:(key,enabled)=>control("authorize",{key,enabled}),
    online:enabled=>control("online",{enabled}),
    items:(key,items)=>control("items",{key,items}),
    stream:(key,text)=>control("stream",{key,text}),
    calls:async method=>(await control("calls",{method}))??[],
    failNext:(method,text)=>control("fail",{method,text}),
    async hold(method){
      const key=randomUUID();
      await control("hold",{method,key});
      return ()=>control("release",{method,key});
    }
  };
  return {api,complete:()=>control("complete"),async close(){
    child.stdin.end();
    if((await closed)[0]!==0) throw Error("service exit");
  }};
}
