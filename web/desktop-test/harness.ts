import {Code,ConnectError,createClient} from "@connectrpc/connect";
import {createConnectTransport} from "@connectrpc/connect-web";
import {Sessions,Control} from "../src/gen/orrery/v1/orrery_pb";
import {Inbox,ReceiptState} from "../src/gen/orrery/v1/inbox_pb";
import type {Row} from "../src/rows";
import {chromium} from "playwright-core";
import type {Capture,Scenario} from "./api";
import {app,compositor,input,ipc,until,windows} from "./compositor";
import {report} from "./report";
import {study} from "./study";
import {readFileSync,writeFileSync} from "node:fs";

const assertions=[
  "DesktopHarness admitted browser",
  "DesktopHarness refused access",
  "DesktopHarness compositor movement",
  "DesktopHarness missing assertion rejected"
] as const;

async function delivery(c:Capture,key:string,row:Row){
  const s=c.service;
  const transport=createConnectTransport({baseUrl:s.origin,interceptors:[next=>req=>{
    req.header.set("X-Orrery-Device",key);
    req.header.set("X-Orrery-Client","orrery web");
    return next(req);
  }]});
  const session=createClient(Sessions,transport);
  const inbox=createClient(Inbox,transport);
  const control=createClient(Control,transport);
  const id=row.id;
  await s.seed([row]);
  const stream=session.watchConversation({id})[Symbol.asyncIterator]();
  if((await stream.next()).value?.state?.session?.label!==row.label) return false;
  await s.seed([{...row,label:"External"}]);
  if((await stream.next()).value?.state?.session?.label!=="External")return false;
  await s.stream(id,"Synthetic reply");
  if((await stream.next()).value?.items[0]?.text!=="Synthetic reply")return false;
  await control.interrupt({id});
  if((await stream.next()).value?.state?.session?.state!=="interrupted")return false;
  await s.failNext("Sessions.WatchConversation","disconnected");
  try{await stream.next();return false}catch(error){
    if(ConnectError.from(error).code!==Code.Unavailable)throw error;
  }
  const release=await s.hold("Inbox.Receipt");
  const sent=inbox.send({message:{id:"receipt",body:{case:"say",value:{id,text:"capture"}}}});
  while(!(await s.calls("Inbox.Receipt")).length) await Promise.resolve();
  const deliveries=await s.calls("Inbox.Delivery");
  await release();
  const receipt=(await sent).receipt;
  await s.online(false);
  try{await session.list({});return false}catch(error){
    if(ConnectError.from(error).code!==Code.Unavailable)throw error;
  }finally{await s.online(true)}
  return deliveries.length===1&&receipt?.id==="receipt"&&receipt.state===ReceiptState.DELIVERED;
}

async function access(c:Capture){
  const s=c.service;
  const page=await c.browser(s.origin);
  await page.locator("#app > *").first().waitFor({state:"attached"});
  const key=await page.evaluate(()=>localStorage.getItem("orrery.device"));
  if(!key)throw Error("missing device");
  const call=(method:string,device=key)=>page.request.post(s.origin+"/orrery.v1."+method,{
    headers:{"X-Orrery-Client":"orrery web","X-Orrery-Device":device},data:{}
  });
  const sessions=await call("Sessions/List");
  const registered=(await s.calls("Devices.Register")).length;
  const accounts=await call("Accounts/List");
  const id="a".repeat(32);
  const row={key:"session:"+id,id,archiveId:id,kind:"session",label:"Orchid",project:"/capture",host:"capture",
    state:"done",summary:"",question:"",questionHash:"",tool:"",changed:1,seen:0,unseen:false,
    archived:false,putOff:false,archiveKind:"headless"} as const;
  await page.goto("about:blank");
  await s.seed([row]);
  const method="Sessions.ListHeadless";
  const before=(await s.calls(method)).length;
  const release=await s.hold(method);
  const stale=call("Sessions/ListHeadless");
  while((await s.calls(method)).length===before) await Promise.resolve();
  await s.seed([]);
  const missing=await call("Sessions/ListHeadless");
  await release();
  const original=await (await stale).json();
  await s.failNext(method,"synthetic failure");
  const failure=await call("Sessions/ListHeadless");
  const count=(await s.calls(method)).length-before;
  c.trace("comparison",{count});
  c.assert(assertions[0],registered>0 && sessions.ok() && accounts.ok() &&
    (await accounts.json()).accounts.length===2 && original.sessions[0].label===row.label &&
    missing.ok() && !(await missing.json()).sessions?.length && count===3 && failure.status()===503 && await delivery(c,key,row));
  await s.authorize(key,false);
  const denied=await call("Sessions/List");
  const forbidden=await page.request.get(s.origin,{headers:{"Tailscale-User-Login":"other@example.invalid"}});
  c.assert(assertions[1],denied.status()===401 && (await denied.json()).code==="unauthenticated" && forbidden.status()===403);
  const reference=await study(page,"color");
  c.trace("comparison",{bytes:reference.length});
  await page.close();
}

async function movement(c:Capture){
  const browser=await chromium.launch({executablePath:process.env.CHROMIUM,headless:false,
    args:["--ozone-platform=wayland","--class="+app,"--wayland-app-id="+app]});
  try{
    const page=await browser.newPage({viewport:null});
    await page.setContent('<style>body{background:#fe1256;margin:0}input{width:100%;height:100vh;background:transparent}</style><input>');
    const w=await until(()=>windows()[0]);
    const rule=readFileSync("web/desktop-test/niri.kdl","utf8");
    if(!/^    clip-fullscreen-backdrop-to-window true$/m.test(rule))throw Error("clip rule missing");
    if(w.app_id!==app||!w.is_floating)throw Error("rule mismatch");
    const win={id:String(w.id),page,async activate(){await page.bringToFront()},async close(){await page.close()}};
    await compositor.background("#123456");
    const sample=async(png:Uint8Array,x:number,y:number)=>page.evaluate(async ({data,x,y})=>{
      const image=new Image();
      image.src="data:image/png;base64,"+data;
      await image.decode();
      const ctx=document.createElement("canvas").getContext("2d")!;
      ctx.drawImage(image,-x,-y);
      return ctx.getImageData(0,0,1,1).data.slice(0,3).join(",");
    },{data:Buffer.from(png).toString("base64"),x,y});
    await page.evaluate(()=>new Promise<void>(resolve=>requestAnimationFrame(()=>requestAnimationFrame(()=>resolve()))));
    const before=await compositor.observe(win);
    const {x,y,width,height}=before.bounds;
    c.trace("match",{matched:true,x,y,width,height});
    console.log("Gnomon match",app,"floating",width,height,"clip-fullscreen-backdrop-to-window true");
    input([40,40],[Math.round(x+width/2),Math.round(y+height/2)],"+mouse","-mouse");
    await page.waitForFunction(()=>document.activeElement?.tagName==="INPUT");

    c.trace("pointer",{ok:true});
    input("+a","-a");
    await page.waitForFunction(()=>document.querySelector("input")?.value==="a");
    c.trace("keyboard",{ok:true});
    ipc("action","move-floating-window","--id",win.id,"-x","+90");
    const after=await compositor.observe(win);
    c.trace("comparison",{before:x,after:after.bounds.x});
    for(const [name,frame] of Object.entries({before,after})){
      writeFileSync(process.env.ARTIFACTS+"/"+name+".png",frame.png);
    }
    c.assert(assertions[2],before.focused&&after.focused&&after.bounds.x===x+90&&
      await sample(before.png,x+55,y+height/2)==="254,18,86"&&
      await sample(after.png,x+55,y+height/2)==="18,52,86"&&
      await sample(after.png,x+145,y+height/2)==="254,18,86");
  }finally{await browser.close()}
}
export default {
  assertions,
  async run(c){
    await access(c);
    await movement(c);
    const empty=report({assertions:["omitted"],async run(){}});
    let rejected=false;
    try{empty.finish()}catch(error){rejected=error instanceof Error&&error.message==="missing assertion"}
    c.assert(assertions[3],rejected);
  }
} satisfies Scenario;
