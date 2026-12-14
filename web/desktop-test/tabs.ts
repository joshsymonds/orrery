import type { Row } from "../src/rows";
import type { InstalledWindow, Scenario } from "./api";

function synthetic(id: string): Row {
  return {kind:"session",key:"session:"+id,id,archiveId:id,archiveKind:"headless",label:"Release notes",
    project:"/synthetic/"+id,host:"fixture",state:"idle",summary:"",question:"",questionHash:"",tool:"",
    changed:1,seen:0,unseen:true,archived:false,putOff:false};
}
const assertions = ["today","new","pin","many","reading positions","windows","focus","native titles",
  "closed","draft recovered","server session alive"] as const;

export const tabs: Scenario = {
  assertions,
  async run(capture) {
    const {service,installed,compositor} = capture;
    const rows = [synthetic("alpha"),synthetic("beta")];
    await service.seed(rows);
    const win = await installed.launch("tabs");
    const page = win.page;
    const button = (name:string) => page.getByRole("button",{name,exact:true});
    const strip = page.locator(".dt-bar");
    const selected = strip.locator('[data-tab]:has([aria-selected=true])');
    const open = async (project:string) => {
      await button("New tab").click();
      const dialog = strip.getByRole("dialog");
      await dialog.getByRole("searchbox").fill(project);
      await dialog.getByRole("button").filter({hasText:project}).click();
      await selected.filter({hasText:project}).waitFor();
    };
    const compare = async (name:string, w:InstalledWindow) => {
      const {bounds,focused,png} = await compositor.observe(w);
      const metrics = await w.page.locator(".dt-bar").evaluate(el => ({
        height:el.clientHeight, tabs:el.querySelectorAll("[data-tab]").length,
        pins:el.querySelectorAll("[data-pinned]").length,
        active:el.querySelectorAll("[aria-selected=true]").length,
      }));
      capture.trace(name,capture.redact({bounds,focused,bytes:png.length,...metrics}));
      return metrics.height >= 50 && metrics.height <= 52 && metrics.active === 1 && png.length > 0;
    };
    await open("alpha");
    const first = await selected.getAttribute("data-tab");
    capture.assert("today",await compare("today",win) && await selected.locator("b").innerText() === "Release notes"
      && await selected.locator("small").innerText() === rows[0].project);
    await open("beta");
    capture.assert("new",await compare("new",win) && await selected.getAttribute("data-tab") !== first &&
      await strip.getByRole("tab",{name:/Release notes/}).count() >= 2);
    await button("Window menu").click();
    await button("Pin tab").click();
    await strip.locator("[data-pinned]").click({button:"middle"});
    capture.assert("pin",await compare("pin",win) && await strip.locator("[data-pinned]").count() === 1);
    await button("Window menu").click();
    await button("Unpin tab").click();
    await page.setViewportSize({width:900,height:680});
    for (const row of ["alpha","beta","alpha","beta","alpha"]) await open(row);
    const copy = await selected.getAttribute("data-tab");
    if (!copy || !first || first === copy) throw new Error("Missing independent view");
    await button("Search open tabs").click();
    await strip.getByRole("searchbox").fill("alpha");
    capture.assert("many",await compare("many",win) && await strip.locator(".dt-flow").evaluate(el => el.scrollWidth > el.clientWidth)
      && await strip.getByRole("dialog").getByRole("button").filter({hasText:"alpha"}).count() >= 2);
    await button("Dismiss").click();
    const tab = (id:string) => strip.locator('[data-tab="'+id+'"] [role=tab]');
    const reader = page.locator(".dt-view:not([hidden]) .reader:visible").first();
    await service.stream("alpha",Array.from({length:150},(_,i) => "Synthetic paragraph "+i).join("\n\n"));
    await reader.getByText(/Synthetic paragraph 149/).last().waitFor();
    const position = async (id:string,top:number) => {
      await tab(id).click();
      await reader.getByText(/Synthetic paragraph 149/).last().waitFor();
      return reader.evaluate((el,y) => el.scrollTop = y,top);
    };
    const a = await position(first,80);
    const b = await position(copy,420);
    await tab(first).click();
    const firstPosition = await reader.evaluate(el => el.scrollTop);
    await tab(copy).click();
    capture.assert("reading positions",firstPosition === a && a !== b && await reader.evaluate(el => el.scrollTop) === b);
    await installed.drag(win,null,copy);
    const other = (await installed.windows()).find(w => w.id !== win.id);
    if (!other) throw new Error("Detach did not open another native window");
    const moved = other.page.locator('[data-tab="'+copy+'"]');
    await moved.waitFor();
    await tab(copy).waitFor({state:"detached"});
    await other.activate();
    const focused = (await compositor.observe(other)).focused;
    const titled = (await other.page.title()).includes(rows[0].label);
    const separate = await compare("windows",other);
    await installed.drag(other,win,copy);
    await tab(copy).waitFor();
    await win.activate();
    capture.assert("windows",separate && (other.page.isClosed() || await moved.count() === 0));
    capture.assert("focus",focused && (await compositor.observe(win)).focused);
    capture.assert("native titles",titled && (await page.title()).includes(rows[0].label));
    await tab(copy).click();
    const draft = page.locator(".dt-view:not([hidden]) .dock-input textarea:visible").first();
    await draft.fill("Synthetic unsent note");
    await selected.getByRole("button",{name:"Close tab"}).click();
    await tab(copy).waitFor({state:"detached"});
    capture.assert("closed",await compare("closed",win) && await button("Undo close").isVisible());
    await button("Undo close").click();
    await tab(copy).waitFor();
    capture.assert("draft recovered",await draft.inputValue() === "Synthetic unsent note");
    for (const current of await installed.windows()) await current.close();
    const browser = await capture.browser(service.origin);
    await browser.goto(service.origin+"/#/inbox/session/alpha");
    await browser.locator(".reader").getByText(/Synthetic paragraph 149/).last().waitFor();
    capture.assert("server session alive",(await installed.windows()).length === 0 &&
      await browser.locator('[data-key="session:alpha"]').count() > 0);
    await browser.close();
  },
};
