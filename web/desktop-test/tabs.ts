import type { Page } from "playwright-core";
import { nativeTitle } from "./compositor";
import type { Row } from "../src/rows";
import type { InstalledWindow, Scenario } from "./api";

export async function conversations(page: Page) {
  await page.getByRole("button", { name: "Conversations", exact: true }).click();
  await page.locator(".list:visible").waitFor();
}

export async function chooseProject(page: Page, name: string) {
  await page.locator(".fp-project:visible").click();
  await page.locator('[data-menu="projects"] .fp-row:visible').filter({hasText:name}).click();
  await page.locator(".dt-bar").getByRole("tab",{selected:true}).filter({hasText:"Field · " + name}).waitFor();
}

function synthetic(id: string): Row {
  return {kind:"session",key:"session:"+id,id,archiveId:id,archiveKind:"headless",label:"Release notes",
    project:"/synthetic/"+id,host:"fixture",state:"idle",summary:"",question:"",questionHash:"",tool:"",
    changed:1,seen:0,unseen:true,archived:false,putOff:false};
}
const assertions = ["new window","last close","explicit Field","today","new","pin","many","reading positions","windows","focus","native titles",
  "closed","draft recovered","live read across windows and reload","server session alive"] as const;

export const tabs: Scenario = {
  assertions,
  async run(capture) {
    const {service,installed,compositor} = capture;
    const rows = [synthetic("alpha"),synthetic("beta")];
    await service.seed(rows);
    for (let i=0;i<150;i++) await service.stream("alpha","Synthetic paragraph "+i);
    const win = await installed.launch("tabs");
    const page = win.page;
    const button = (name:string) => page.getByRole("button",{name,exact:true});
    const strip = page.locator(".dt-bar");
    const selected = strip.locator('[data-tab]:has([aria-selected=true])');
    const open = async (project:string) => {
      const match = {name:new RegExp("Release notes.*"+project)};
      const existing = strip.getByRole("tab", match).first();
      if (await existing.count()) {
        await existing.click({button:"right"});
        await button("Duplicate tab").click();
      } else {
        if (await strip.getByRole("tab",{name:/Release notes/}).count()) {
          await button("New tab").click();
        }
        await selected.getByRole("tab",{name:/Field/}).waitFor();
        await conversations(page);
        await page.locator(`.list:visible [data-key="session:${project}"] .title`).click();
      }
      await selected.getByRole("tab", match).waitFor();
    };
    const compare = async (name:string, w:InstalledWindow) => {
      const {bounds,focused,png} = await compositor.observe(w);
      const metrics = await w.page.locator(".dt-bar").evaluate(el => ({
        height:el.clientHeight, tabs:el.querySelectorAll("[data-tab]").length,
        pins:el.querySelectorAll("[data-pinned]").length,
        active:el.querySelectorAll("[aria-selected=true]").length,
      }));
      capture.trace(name,{...bounds,focused,bytes:png.length,count:metrics.tabs});
      return metrics.height >= 50 && metrics.height <= 52 && metrics.active === 1 && png.length > 0;
    };
    const home = async (w: InstalledWindow) => {
      const p = w.page;
      await p.locator(".fp-board:visible .fp-node").first().waitFor();
      const label = await p.locator(".fp-project:visible").innerText();
      const title = "Field · " + label.trim();
      return await p.locator(".dt-bar [data-tab]").count() === 1 &&
        await p.getByRole("tab",{selected:true}).locator("b").innerText() === title &&
        await p.getByRole("button",{name:"New",exact:true}).isVisible() &&
        await p.getByRole("button",{name:"Background",exact:true}).isVisible() &&
        !await p.locator(".reader, .list:visible").count() && await nativeTitle(w,title+" · Vada");
    };
    if (!await home(win)) throw Error("Missing initial Field");
    await button("Window menu").click();
    const [created] = await Promise.all([page.context().waitForEvent("page"),button("New window").click()]);
    await created.locator(".dt-bar").waitFor();
    const fresh = (await installed.windows()).find(w => w.page === created)!;
    capture.assert("new window",await home(fresh));
    const freshButton = (name:string) => created.getByRole("button",{name,exact:true});
    await created.locator(".fp-board:visible .fp-node").first().click();
    await created.getByRole("tab",{name:/Release notes/,selected:true}).waitFor();
    if (await created.locator("[data-tab]").count() !== 2) throw Error("Reader consumed Field");
    await created.locator("[data-tab]:has([aria-selected=true])").getByRole("button",{name:"Close tab"}).click();
    await created.getByRole("tab",{name:/Field/,selected:true}).waitFor();
    const old = await created.locator("[data-tab]").getAttribute("data-tab");
    await freshButton("Close tab").click();
    await created.locator(`[data-tab="${old}"]`).waitFor({state:"detached"});
    capture.assert("last close",await home(fresh) &&
      await created.getByRole("button",{name:"Undo close"}).isVisible());
    await freshButton("New tab").click();
    await created.getByRole("tab",{name:/Field/}).nth(1).waitFor();
    if (await created.locator(".dt-popup").count()) throw Error("Unexpected tab picker");
    await freshButton("Window menu").click();
    await freshButton("Pin tab").click();
    const pin = created.locator("[data-pinned]");
    await pin.waitFor();
    capture.assert("explicit Field",await pin.getByRole("tab",{name:/Field/,selected:true}).isVisible() &&
      await created.locator("[data-tab]").count() === 2 && !await pin.getByRole("button",{name:"Close tab"}).count());
    await freshButton("Window menu").click();
    await freshButton("Unpin tab").click();
    await created.locator("[data-tab]:has([aria-selected=true])").getByRole("button",{name:"Close tab"}).click();
    await created.locator("[data-tab]").nth(1).waitFor({state:"detached"});
    await fresh.close();
    await win.activate();
    await open("alpha");
    const first = await selected.getAttribute("data-tab");
    capture.assert("today",await compare("today",win) && await selected.locator("b").innerText() === "Release notes"
      && (await selected.getAttribute("title"))?.endsWith(rows[0].project) === true);
    await open("beta");
    capture.assert("new",await compare("new",win) && await selected.getAttribute("data-tab") !== first &&
      await strip.getByRole("tab",{name:/Release notes/}).count() >= 2 &&
      await selected.locator("small").innerText() === rows[1].project);
    await button("Window menu").click();
    await button("Pin tab").click();
    await strip.locator("[data-pinned]").click({button:"middle"});
    capture.assert("pin",await compare("pin",win) && await strip.locator("[data-pinned]").count() === 1);
    await button("Window menu").click();
    await button("Unpin tab").click();
    for (const row of ["alpha","beta","alpha","beta","alpha"]) await open(row);
    const copy = await selected.getAttribute("data-tab");
    if (!copy || !first || first === copy) throw new Error("Missing independent view");
    await button("Search open tabs").click();
    await strip.getByRole("searchbox").fill("alpha");
    capture.assert("many",await compare("many",win) && await strip.locator(".dt-flow").evaluate(el => el.scrollWidth > el.clientWidth)
      && await strip.getByRole("dialog").getByRole("button").filter({hasText:"alpha"}).count() >= 2);
    await button("Dismiss").click();
    const tab = (id:string) => strip.locator('[data-tab="'+id+'"] [role=tab]');
    // Each retained App holds a streaming HTTP/1 request. Release the
    // overflow views so both copies can read from the loopback fixture.
    const ids = await strip.locator("[data-tab]").evaluateAll(nodes => nodes.map(n => n.getAttribute("data-tab")!));
    for (const id of ids) {
      if (id === first || id === copy) continue;
      await tab(id).click({button:"middle"});
      await tab(id).waitFor({state:"detached"});
    }
    const active = (id:string) => selected.and(strip.locator('[data-tab="'+id+'"]'));
    const position = async (id:string,top?:number) => {
      await tab(id).click();
      await active(id).waitFor();
      const reader = page.locator(".dt-view:not([hidden]) .reader:visible");
      await reader.getByText("Synthetic paragraph 149",{exact:true}).waitFor();
      // Opening older history prepends paragraphs and shifts scrollTop. Measure
      // both copies from the beginning of the same transcript.
      if (top !== undefined) {
        await reader.evaluate(el => { el.scrollTop = 0; });
        await reader.getByText("Synthetic paragraph 0",{exact:true}).waitFor({state:"attached"});
      }
      return reader.evaluate(async (el,y) => {
        if (y !== undefined) el.scrollTop = y;
        await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)));
        return el.scrollTop;
      },top);
    };
    const a = await position(first,80);
    const b = await position(copy,420);
    const firstPosition = await position(first);
    const copyPosition = await position(copy);
    console.log("Reader offsets",a,b,firstPosition,copyPosition);
    capture.assert("reading positions",a === 80 && b === 420 && firstPosition === a && copyPosition === b);
    await installed.drag(win,null,copy);
    const other = (await installed.windows()).find(w => w.id !== win.id);
    if (!other) throw new Error("Detach did not open another native window");
    const moved = other.page.locator('[data-tab="'+copy+'"]');
    await moved.waitFor();
    await tab(copy).waitFor({state:"detached"});
    await other.activate();
    const focused = (await compositor.observe(other)).focused;
    const title = "Release notes · 4 · Vada";
    const titled = await nativeTitle(other,title) && await nativeTitle(win,"Release notes · Vada");
    const separate = await compare("windows",other) && await other.page.getByRole("tab").count() === 1;
    await installed.drag(other,win,copy);
    await tab(copy).waitFor();
    await win.activate();
    const returnedHome = await home(other);
    capture.assert("windows",separate && returnedHome);
    capture.assert("focus",focused && (await compositor.observe(win)).focused);
    capture.assert("native titles",titled && await nativeTitle(win,title) && returnedHome);
    await active(copy).waitFor();
    const draft = page.locator(".dt-view:not([hidden]) .dock-input textarea:visible").first();
    await draft.fill("Synthetic unsent note");
    await active(copy).getByRole("button",{name:"Close tab"}).click();
    await tab(copy).waitFor({state:"detached"});
    capture.assert("closed",await compare("closed",win) && await button("Undo close").isVisible());
    await button("Undo close").click();
    await active(copy).waitFor();
    capture.assert("draft recovered",await draft.inputValue() === "Synthetic unsent note");

    const live: Row = {...synthetic("%3"),kind:"pane",key:"pane:local:%3",archiveId:"",archiveKind:"none",
      host:"local",project:"/work/atlas",repositoryId:"atlas",label:"Live pane",state:"waiting",changed:10};
    await service.seed([...rows,live]);
    await service.stream(live.id,"Live reply");
    const marker = (p: Page) => p.locator('.fp-node[data-title="Live pane"]:visible');
    await other.activate();
    await chooseProject(other.page,"atlas");
    await marker(other.page).filter({hasText:"Unread"}).waitFor();
    await win.activate();
    await button("New tab").click();
    await chooseProject(page,"atlas");
    await marker(page).filter({hasText:"Unread"}).click();
    await page.locator(".reader:visible").getByText("Live reply",{exact:true}).click();
    const read = marker(other.page).filter({hasNotText:"Unread"});
    await read.waitFor();
    await other.page.reload();
    await read.waitFor();
    const reads = await service.calls("Panes.MarkSeen") as {
      host: string; pane?: string; live?: { pane: string; claude_session: string; changed: number };
    }[];
    const [report] = reads;
    capture.assert("live read across windows and reload",reads.length === 1 && report.host === live.host &&
      !report.pane && report.live?.pane === live.id && report.live.claude_session === live.id &&
      report.live.changed === live.changed);
    for (const current of await installed.windows()) await current.close();
    await service.seed(rows);
    await service.stream("alpha","Still running after close");
    const browser = await capture.browser(service.origin);
    await browser.locator('[data-key="session:alpha"]').click();
    await browser.locator(".reader").getByText(/Synthetic paragraph 149/).last().waitFor();
    await browser.locator(".reader").getByText("Still running after close",{exact:true}).waitFor();
    capture.assert("server session alive",(await installed.windows()).length === 0 &&
      await browser.locator('[data-key="session:alpha"]').count() > 0);
    await browser.close();
  },
};
