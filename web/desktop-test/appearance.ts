import { join } from "node:path";
import type { Scenario } from "./api";
import { ipc } from "./compositor";

// Capture only the isolated service's synthetic rows in a disposable profile.
const scenario: Scenario = {
  assertions: ["inbox", "conversation", "menu", "sidebar", "usage", "background", "picker", "narrow", "large", "split", "glass", "restored", "compact", "reset", "single", "minimum", "pinned", "many"],
  async run({ installed, service, assert }) {
    const now = Math.floor(Date.now() / 1000);
    const rows = ["Desktop workspace", "Verify release and restart recovery", "Conversation history", "Routing updates"]
      .map((label, i) => ({
        kind:"session" as const, id:"demo"+i, key:"session:demo"+i, archiveId:"demo"+i,
        archiveKind:"headless" as const, label, project:i < 3 ? "/work/orrery" : "/work/atlas", host:"local",
        state:"idle" as const, summary:["Both tabs kept their drafts and reading positions.", "Checking the release on both machines.", "Earlier messages are ready.", "The routes are up to date."][i], question:"", questionHash:"", tool:"",
        changed:now-(i+1)*600, seen:0, unseen:i>0, archived:false, putOff:false,
      }));
    await service.seed(rows);
    await service.stream("demo0", "The workspace is ready. I opened the same project in two tabs and moved one to another window.\n\n" +
      "Both tabs kept their drafts and reading positions. The original conversation is still open.\n\n" +
      "Next I’ll check the larger text size and the way long titles wrap.");
    const win = await installed.launch("appearance");
    const page = win.page;
    const button = (name: string) => page.getByRole("button", { name, exact:true });
    const resize = async (width: number, height: number) => {
      ipc("action", "set-window-width", "--id", win.id, String(width));
      await page.waitForFunction(w => innerWidth === w, width);
      ipc("action", "set-window-height", "--id", win.id, String(height));
      await page.waitForFunction(([w,h]) => innerWidth === w && innerHeight === h, [width,height]);
    };
    async function shot(name: string, size = 18) {
      await page.mouse.move(1,1);
      await page.evaluate(async () => {
        await document.fonts.ready;
        await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)));
      });
      await page.screenshot({ path: join(process.env.ARTIFACTS!, name + ".png"), animations:"disabled" });
      const overflow = await page.locator(".dt-bar, .dt-popup, .desktop-panel:visible, .desktop-content:visible, .list:visible, .read:visible, .title-row:visible, .dock-input:visible, .reader:visible")
        .evaluateAll(elements => elements.filter(e => e.scrollWidth > e.clientWidth + 1).map(e => [e.className,e.scrollWidth,e.clientWidth]));
      const fonts = await page.locator(".inbox .row .title:visible, .reader .t > .body:visible, .dock-input textarea:visible")
        .evaluateAll(nodes => nodes.map(node => parseFloat(getComputedStyle(node).fontSize)));
      const tops = await page.locator(".dt-head:visible").evaluateAll(nodes =>
        nodes.map(node => node.getBoundingClientRect().bottom));
      const boxes = await page.locator(".desktop-surface:visible").evaluateAll(nodes =>
        nodes.map(node => node.getBoundingClientRect().width));
      console.log(name, "overflow", JSON.stringify(overflow), "text", [...new Set(fonts)], "widths", boxes);
      assert(name, new Set(tops).size <= 1 && !overflow.length && fonts.length > 0 && fonts.every(font => font === size) &&
        Math.abs(boxes.reduce((sum, width) => sum + width, 0) - await page.evaluate(() => innerWidth)) <= 1);
    }
    await resize(1152,740);
    const item = page.locator('[data-key="session:demo0"] .title');
    await item.waitFor();
    await shot("inbox");
    await item.click();
    await page.locator(".reader:visible").getByText(/The workspace is ready/).waitFor();
    await page.locator(".dt-head:visible .meter").nth(1).waitFor();
    await page.locator(".dt-head:visible .ctx").waitFor();
    await shot("conversation");
    await button("Account usage").click();
    await page.locator(".dt-usage .upop").waitFor();
    await shot("usage");
    await page.keyboard.press("Escape");
    await button("Window menu").click();
    await button("Show Inbox sidebar").click();
    await page.locator(".list:visible").waitFor();
    await shot("sidebar");
    await button("Window menu").click();
    await button("Hide Inbox sidebar").click();
    await page.locator(".list:visible").waitFor({state:"hidden"});
    await button("Window menu").click();
    await shot("menu");
    await page.keyboard.press("Escape");
    await button("New tab").click();
    await shot("picker");
    await button("Dismiss").click();
    await resize(540,680);
    await shot("narrow");
    await resize(1152,740);
    await button("Window menu").click();
    for (let i=0;i<6;i++) await button("Increase text size").click();
    await shot("large", 24);
    await page.keyboard.press("Escape");
    await page.locator(".dt-popup").waitFor({state:"hidden"});
    await button("Window menu").click();
    await button("Split conversation").click();
    await page.locator(".reader:visible").nth(1).getByText(/The workspace is ready/).waitFor();
    await shot("split", 24);
    const grip = page.getByRole("separator", {name:"Resize panes"});
    const rect = (await grip.boundingBox())!;
    await page.mouse.move(rect.x+5,rect.y+110);
    await page.mouse.down();
    await page.mouse.move(rect.x-72,rect.y+110);
    await page.mouse.up();
    await page.waitForFunction(() => document.querySelector(".dt-divider")!.getBoundingClientRect().left < innerWidth/2-55);
    await page.locator(".dt-head:visible button.more").first().click();
    await page.getByRole("menuitem",{name:"Background"}).click();
    await page.locator(".desktop-options:visible select").selectOption("desktop");
    await page.locator(".desktop-options:visible input[aria-label='Background opacity']").fill("85");
    await page.locator(".desktop-options:visible output").getByText("85%").waitFor();
    await button("Set as default for new tabs").click();
    await page.getByText("Saved for new tabs",{exact:true}).waitFor();
    await shot("background",24);
    await button("Dismiss background").click();
    await shot("glass", 24);
    await page.reload();
    await page.locator(".reader:visible").nth(1).getByText(/The workspace is ready/).waitFor();
    await shot("restored", 24);
    await resize(720,680);
    await shot("compact", 24);
    await button("Window menu").click();
    await button("Reset text size").click();
    await page.keyboard.press("Escape");
    await shot("reset");
    await page.locator(".dt-head:visible button.more").first().click();
    await page.getByRole("menuitem",{name:"Close pane"}).click();
    await page.locator(".dt-view:not([hidden]) .dt-pane").nth(1).waitFor({state:"detached"});
    await shot("single");
    await button("Window menu").click();
    for (let i=0;i<4;i++) await button("Decrease text size").click();
    await page.keyboard.press("Escape");
    await page.locator(".dt-popup").waitFor({state:"hidden"});
    await shot("minimum", 14);
    await resize(1152,740);
    await button("Window menu").click();
    await button("Reset text size").click();
    await button("Pin tab").click();
    await page.locator("[data-pinned]").waitFor();
    await shot("pinned");
    for (const row of rows.slice(1)) {
      await button("New tab").click();
      await page.getByRole("dialog").getByRole("button").filter({hasText:row.label}).click();
      await page.getByRole("tab", {selected:true}).filter({hasText:row.label}).waitFor();
    }
    if (!await page.locator(".desktop-surface:visible").evaluate(el =>
      el.getAttribute("data-source") === "desktop" && getComputedStyle(el.querySelector(".desktop-tint")!).opacity === "0.85")) {
      throw Error("New tabs did not inherit the saved background");
    }
    await button("Search open tabs").click();
    await shot("many");
  },
};
export default scenario;
