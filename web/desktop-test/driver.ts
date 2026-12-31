import {spawn,type ChildProcess} from "node:child_process";
import {createHash} from "node:crypto";
import {readFileSync} from "node:fs";
import {once} from "node:events";
import {createInterface} from "node:readline";
import {chromium, type Browser, type Page} from "playwright-core";
import type {InstalledDriver,InstalledWindow} from "./api";
import {app,compositor,input,ipc,until,windows} from "./compositor";

export function driver(origin:string,trace:(name:string,data:unknown)=>void){
  let lastProfile:string;
  let browser:Browser|undefined;
  let host:ChildProcess|undefined;
  let exited:Promise<unknown[]>|undefined;
  const mapped=new Map<Page,string>();
  async function close(){
    // Pinned windows veto a normal window close. Terminate only our child
    // when a scenario leaves windows open or explicitly requests restart.
    const terminate=host?.exitCode===null && host.signalCode===null;
    if(terminate && !host?.kill("SIGKILL")) throw Error("host shutdown");
    if(exited){
      const [code,signal]=await exited;
      if(terminate ? signal!=="SIGKILL" : code!==0) throw Error("host exit");
    }
    browser=undefined;
    host=undefined;
    exited=undefined;
    mapped.clear();
  }
  const api:InstalledDriver={
    async launch(profile){
      const entry=process.env.HOME+"/profile/share/applications/"+app+".desktop";
      const exec=readFileSync(entry,"utf8").split(/^\[/m).find(section=>section.startsWith("Desktop Entry]"))?.match(/^Exec=(.+)$/m)?.[1];
      if(!exec||!/^[-\w./]+(?: +[-\w./=]+)*(?: +%[uUfF])?$/.test(exec)) throw Error("unsupported desktop entry");
      const [command,...args]=exec.replace(/ +%[uUfF]$/,"").split(/ +/);
      const home=process.env.HOME+"/profiles/"+createHash("sha256").update(profile).digest("hex");
      lastProfile=profile;
      const child=spawn(command,[...args,"--ozone-platform=wayland","--remote-debugging-port=0","--user-data-dir="+home],{
        env:{...process.env,VADA_URL:origin,VADA_PROFILE:profile,XDG_CONFIG_HOME:home},
        stdio:["ignore","ignore","pipe"]
      });
      host=child;
      exited=once(child,"close");
      const lines=createInterface({input:child.stderr});
      for await(const line of lines){
        const endpoint=line.match(/DevTools listening on (ws:\/\/127\.0\.0\.1:\d+\/devtools\/browser\/[\w-]+)/);
        if(!endpoint) continue;
        browser=await chromium.connectOverCDP(endpoint[1]);
        child.stderr.on("data", chunk => { for (const line of String(chunk).split("\n")) if (/^HOSTTRACE [a-z]+ [0-9]+ [-0-9]+ [-a-z]+ [0-9]+$/.test(line)) console.log(line); });
        child.stderr.resume();
        break;
      }
      if(!browser?.isConnected()) throw Error("desktop launch");
      const context=browser.contexts()[0];
      const page=context.pages()[0]??await context.waitForEvent("page");
      await page.waitForURL(url=>url.origin===origin||url.protocol==="data:",{waitUntil:"domcontentloaded"});
      await until(()=>windows().find(w=>w.app_id===app));
      trace("launch",{ok:true});
      return (await api.windows()).find(w=>w.page===page)!;
    },
    async windows(){
      if(!browser?.isConnected())return [];
      const result:InstalledWindow[]=[];
      for(const page of browser.contexts()[0].pages()){
        let id=mapped.get(page);
        if(!id){
          await page.bringToFront();
          await page.waitForURL(url=>url.origin===origin||url.protocol==="data:",{waitUntil:"domcontentloaded"});
          const title=await page.title();
          const matches=windows().filter(w=>w.app_id===app&&![...mapped.values()].includes(String(w.id)));
          const match=matches.length===1?matches[0]:matches.find(w=>w.title===title&&w.is_focused)??matches.find(w=>w.title===title);
          if(!match) throw Error("native window identity");
          id=String(match.id);
          mapped.set(page,id);
        }
        result.push({id,page,async activate(){ipc("action","focus-window","--id",id!)},
          async close(){
            ipc("action","close-window","--id",id!);
            await until(()=>page.isClosed()||undefined);
            if(!page.context().pages().length && exited && (await exited)[0]!==0) throw Error("host exit");
            trace("close",{ok:true});
          }});
      }
      return result;
    },
    async restart(){
      // Closing individual pages deliberately removes windows from the workspace.
      // Restart the isolated process with the last committed snapshot intact.
      if(!browser?.isConnected()) throw Error("host unavailable");
      await close();
      await api.launch(lastProfile);
      return api.windows();
    },
    async drag(from,to,tab){
      await from.activate();
      const escaped=await from.page.evaluate(value=>CSS.escape(value),tab);
      const byId=from.page.locator(`.dt-tab[data-tab-id="${escaped}"]`).getByRole("tab");
      const handle=await byId.count()?byId:from.page.getByRole("tab",{name:tab,exact:true});
      const id=await handle.evaluate(el=>{
        const value=el.closest<HTMLElement>(".dt-tab")?.dataset.tabId;
        return value && CSS.escape(value);
      });
      if(!id) throw Error("missing tab identity");
      // Expose the receiving strip below the focused floating source.
      ipc("action","move-floating-window","--id",from.id,"-x","0","-y","0");
      if(to) ipc("action","move-floating-window","--id",to.id,"-x","0","-y","140");
      await handle.scrollIntoViewIfNeeded();
      const rect=await handle.boundingBox();
      if(!rect)throw Error("tab not visible");
      const a=(await compositor.observe(from)).bounds;
      const b=to?(await compositor.observe(to)).bounds:null;
      const x=Math.round(a.x+rect.x+rect.width/2),y=Math.round(a.y+rect.y+rect.height/2);
      const bar=await to?.page.locator(".dt-bar").boundingBox();
      if(to && !bar) throw Error("missing destination strip");
      const end=b && bar?[Math.round(b.x+bar.x+bar.width/2),Math.round(b.y+bar.y+bar.height/2)]:[8,790];
      if(end[0]>=a.x && end[0]<a.x+a.width && end[1]>=a.y && end[1]<a.y+a.height)
        throw Error("drag destination covered by source");
      // Give Wayland separate motion batches for drag initiation, entry and drop.
      const started = await from.page.evaluateHandle(() => ({
        ready: new Promise<void>(resolve => document.addEventListener("dragstart", () => resolve(), {once:true})),
      }));
      try {
        input([x,y],"+mouse");
        input([x+16,y]);
        await started.evaluate(state => state.ready);
        input([x+30,y+12]);
        input(end);
        if(to) input([end[0]+10,end[1]]);
      } finally {
        input("-mouse");
        await started.dispose();
      }
      await from.page.locator('[data-tab-id="'+id+'"]').waitFor({state:"detached"});
      if(to) await to.page.locator('[data-tab-id="'+id+'"] [aria-selected=true]').waitFor();
      trace("drag",{x,y});
    }
  };
  return {api,close};
}
