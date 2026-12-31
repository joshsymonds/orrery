import { join } from "node:path";
import type { Scenario } from "./api";
import { ipc } from "./compositor";

// Capture only the isolated service's synthetic rows in a disposable profile.
const scenario: Scenario = {
  assertions: ["inbox", "hover", "conversation", "live-activity", "finished-activity", "menu", "sidebar", "usage", "background", "new-inbox", "narrow", "large", "split", "glass", "restored", "compact", "reset", "single", "minimum", "pinned", "colored", "many", "waiting", "steady", "resumed", "waiting-list", "waiting-jump", "open-colors", "archive-return", "archive-inbox"],
  async run({ installed, service, assert }) {
    const now = Math.floor(Date.now() / 1000);
    const rows = ["Desktop workspace", "Verify release and restart recovery", "Conversation history", "Routing updates"]
      .map((label, i) => ({
        kind:"session" as const, id:"demo"+i, key:"session:demo"+i, archiveId:"demo"+i,
        archiveKind:"headless" as const, label, project:i < 3 ? "/work/vada" : "/work/atlas", host:"local",
        state:"idle" as const, summary:["Both tabs kept their drafts and reading positions.", "Checking the release on both machines.", "Earlier messages are ready.", "The routes are up to date."][i], question:"", questionHash:"", tool:"",
        changed:now-(i+1)*600, seen:0, unseen:i>0, archived:false, putOff:false,
      }));
    await service.seed(rows);
    await service.stream("demo0", "The workspace is ready. I opened the same project in two tabs and moved one to another window.\n\n" +
      "Both tabs kept their drafts and reading positions. The original conversation is still open.\n\n" +
      "Next I’ll check the larger text size and the way long titles wrap.");
    const win = await installed.launch("appearance");
    const page = win.page;
    const positions = () => page.locator(".dt-bar [data-tab]").evaluateAll(nodes => nodes.map(node => {
      const {left, width} = node.getBoundingClientRect();
      return [node.getAttribute("data-tab"), left, width, node.querySelector(".dt-lines")?.getBoundingClientRect().width];
    }));
    const button = (name: string) => page.getByRole("button", { name, exact:true });
    const resize = async (width: number, height: number) => {
      ipc("action", "set-window-width", "--id", win.id, String(width));
      await page.waitForFunction(w => innerWidth === w, width);
      // Wait for the width configure to reach niri before requesting height.
      await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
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
      const layout = await page.locator(".dt-bar").evaluate(bar => {
        const bounds = bar.getBoundingClientRect();
        const selected = bar.querySelector(".dt-tab:has([aria-selected=true])");
        const popups = [...bar.querySelectorAll(".dt-popup, .dt-undo")];
        const undo = bar.querySelector(".dt-undo")?.getBoundingClientRect();
        const inputs = [...document.querySelectorAll(".dt-view:not([hidden]) .dock-input")];
        return Math.abs(bounds.bottom - innerHeight) <= 1 &&
          document.querySelector(".dt-stage")!.getBoundingClientRect().bottom <= bounds.top + 1 &&
          document.querySelector(".dt-usage")!.getBoundingClientRect().top === 0 &&
          (!selected || (getComputedStyle(selected).outlineStyle === "solid" && selected.querySelector(".tab-corner")?.getBoundingClientRect().width === 63)) &&
          (!undo || inputs.every(input => input.getBoundingClientRect().bottom <= undo.top)) &&
          popups.every(el => el.getBoundingClientRect().bottom <= bounds.top && el.getBoundingClientRect().top >= 0);
      });
      if (!layout) throw Error("Bottom tabs, selection or popup bounds at " + name);
      const overflow = await page.locator(".u-strip, .dt-usage .upop, .dt-bar, .dt-popup, .desktop-options:visible, .dt-tint-control:visible, .desktop-panel:visible, .desktop-content:visible, .list:visible, .read:visible, .title-row:visible, .dock-input:visible, .reader:visible")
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
    // Exercise both providers before any spend read. Only this disposable
    // window receives the synthetic quota snapshot.
    const readings = {accountSnapshot:{
      complete:true, revision:"1", rows:["claude","codex"].map((provider,i) => ({
        identity:{provider,accountKey:provider},
        label:i ? "Personal" : "Work", current:true,
        windows:(i ? ["primary","secondary"] : ["7d","7d_oi"]).map((claim,index) => ({
          claim, utilization:(i ? [.31,.48] : [.32,.18])[index],
          durationSeconds:i && !index ? "18000" : "604800", observedAt:String(now), staleAt:String(now+3600),
          resetAt:String(now+(i && !index ? 5600 : 420000)),
        })),
      })),
    }};
    await page.route("**/vada.v1.Usage/Readings", route => route.fulfill({
      json:readings,
    }));
    await page.reload({waitUntil:"domcontentloaded"});
    await page.locator(".u-strip .u-provider").nth(1).waitFor();
    await resize(1152,740);
    const fields = page.getByRole("tab", {name:/^Field · /});
    const home = page.getByRole("tab", {name:/^Field · /, selected:true});
    const conversations = async () => {
      await home.waitFor();
      if (await page.locator(".dt-popup").count()) throw Error("Field opened a picker");
      if (!await page.locator(".list:visible").count()) await button("Conversations").click();
      await page.locator(".list:visible").waitFor();
    };
    // Restore the reader-only strip for the original color, count and width comparisons.
    const closeField = async () => {
      await fields.click({button:"middle"});
      await fields.waitFor({state:"detached"});
    };
    await home.waitFor();
    if (await page.getByRole("tab").count() !== 1) throw Error("Expected a single home Field");
    await conversations();
    const item = page.locator('.list:visible [data-key="session:demo0"] .title');
    await item.waitFor();
    await shot("inbox");
    // The timestamp and More affordance trade places without reflowing any
    // line, including the next row under the pointer.
    const row = page.locator('[data-row][data-key="session:demo0"]:visible');
    const geometry = () => page.locator(".inbox [data-row]:visible, .inbox [data-row] .title:visible")
      .evaluateAll(nodes => nodes.map(node => {
        const {x,y,width,height} = node.getBoundingClientRect();
        return [x,y,width,height];
      }));
    const before = await geometry();
    const more = row.getByRole("button", {name:"more",exact:true});
    await item.hover();
    await more.waitFor();
    const hovered = await geometry();
    console.log("Inbox bounds", JSON.stringify({before,hovered}));
    await page.screenshot({ path:join(process.env.ARTIFACTS!, "hover.png") });
    await more.click();
    await row.locator(".row-menu-list").waitFor();
    const opened = await geometry();
    await page.keyboard.press("Escape");
    await page.mouse.move(1,1);
    await row.locator(".age").waitFor();
    assert("hover", [hovered,opened,await geometry()].every(rects => JSON.stringify(rects) === JSON.stringify(before)));
    await button("Open Field").click();
    await page.locator(".fp-node:visible").filter({hasText:"Desktop workspace"}).click();
    await page.locator(".reader:visible").getByText(/The workspace is ready/).waitFor();
    await page.locator(".u-strip .u-metric").nth(1).waitFor();
    await page.locator(".dt-head:visible .ctx").waitFor();
    await closeField();
    // Opening the menu clears Undo close without waiting for its timer.
    await button("Window menu").click();
    await page.keyboard.press("Escape");
    await page.locator(".dt-popup, .dt-undo").waitFor({state:"hidden"});
    await page.locator(".dock-input textarea:visible").focus();
    await shot("conversation");
    // A live call remains visible with its clock while it runs. Only
    // the work summary remains after the final reply. Reveal the exact result.
    await service.seed(rows.map((r, i) => i === 0 ? {...r, state: "working"} : r));
    const activity = "Checking split-pane focus";
    await service.items("demo0", [
      {kind:"reply", time:now-110, text:"I’ll check both sides of the split.\n\n**Activity · "+activity+"**"},
      {kind:"tool", time:now-109, tool:"Read", id:"a", input:"web/src/reader.tsx"},
      {kind:"result", time:now-107, id:"a", text:"Reader"},
      {kind:"tool", time:now-106, tool:"Edit", id:"b", input:"web/src/app.tsx"},
      {kind:"result", time:now-102, id:"b", text:"Moved listener", added:12, removed:4},
      {kind:"tool", time:now-100, tool:"Bash", id:"c", input:"npm test -- focus"},
      {kind:"result", time:now-90, id:"c", text:"Failed focus check", error:true},
      {kind:"tool", time:now-85, tool:"Bash", id:"d", input:"git diff --check"},
      {kind:"result", time:now-84, id:"d", text:""},
      {kind:"tool", time:now-52, tool:"commandExecution", id:"e", input:"/bin/zsh -lc 'scripts/test-linux-desktop focus'"},
    ]);
    const run = page.locator(".reader:visible .line.run").filter({hasText:activity});
    await run.locator(".call.running .activity-time").waitFor();
    if (await run.locator(".call").count() !== 4 || await run.locator(".flagged").textContent() !== "1 flagged" ||
        await run.locator(".running .in").textContent() !== "scripts/test-linux-desktop focus") throw Error("live activity");
    await shot("live-activity");
    await service.items("demo0", [
      {kind:"result", time:now, id:"e", text:"28 checks passed"},
      {kind:"reply", time:now, text:"Both sides kept focus."},
    ]);
    await service.seed(rows);
    await run.locator(".call").first().waitFor({state:"detached"});
    await shot("finished-activity");
    await run.locator(".fold.calls").click();
    await run.locator(".call").last().click();
    await run.getByText("28 checks passed").waitFor();
    await run.locator(".fold.calls").click();
    await button("Account usage").click();
    await page.locator(".dt-usage .upop").waitFor();
    const metrics = await page.locator(".u-strip .u-metric").allTextContents();
    if (metrics.join(" ") !== "7d32% Fable18% 5h31% 7d48%" ||
        await page.locator(".u-strip .u-clock").count() !== 2 ||
        !(await page.locator(".u-strip .u-clock").first().innerText()).includes("4d") ||
        await page.locator(".u-detail .u-tabs button").count() !== 2 ||
        await page.locator(".u-detail .u-record .u-metric[data-empty=false]").count() !== 2 ||
        (await button("Account usage").innerText()).includes("unavailable")) throw Error("Desktop usage meters");
    await shot("usage");
    await page.locator('.u-tabs button[data-provider="Codex"]').click();
    const codex = await page.locator(".u-detail .u-record .u-metric[data-empty=false]").allTextContents();
    if (codex.join(" ") !== "5h31% 7d48%") throw Error("Codex account windows");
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
    await conversations();
    await page.locator('.list:visible [data-key="session:demo0"]').waitFor();
    await shot("new-inbox");
    // A retained Inbox keeps its current row. Its More button must stay hidden with the tab.
    await row.evaluate(node => node.classList.add("cur"));
    await more.waitFor();
    await page.getByRole("tab", {name:/Desktop workspace/}).click();
    await page.locator(".reader:visible").waitFor();
    const retainedMenu = page.locator(".dt-view[hidden] .row.cur .row-menu .more").first();
    await retainedMenu.waitFor({state:"attached"});
    if (await retainedMenu.isVisible()) throw Error("Hidden Inbox painted More over the conversation");
    await page.screenshot({ path:join(process.env.ARTIFACTS!, "retained-inbox.png") });
    await fields.click();
    await conversations();
    // Start through the real form. The service publishes the new session after Control.Start answers.
    const foldersRPC = "**/vada.v1.Host/Status";
    const projects = ["/work/vada", "/archive/vada", "/work/"+ "long-name-".repeat(12),
      ...Array.from({length:12},(_,i) => "/work/project-"+i)];
    await page.route(foldersRPC, async route => {
      const response = await route.fetch();
      const status = await response.json();
      // Keep the signed-in owner and checkout mappings from the isolated service.
      await route.fulfill({response, json:{...status, hosts:status.hosts.map((host: {name:string}) =>
        host.name === status.host ? {...host, folders:projects} : host)}});
    });
    await page.route("**/vada.v1.Control/Start", route => route.fulfill({json:{id:"fresh"}}));
    await page.locator('.inbox-head:visible button[title="Start a session, or find one"]').click();
    const results = page.locator(".starter-list");
    await results.locator(".pick-row").last().waitFor({state:"attached"});
    await page.evaluate(() => document.fonts.ready);
    const separated = await results.evaluate(list => {
      const options = [...list.querySelectorAll(".pick-row")];
      return list.scrollHeight > list.clientHeight && options.every(option => {
        const name = option.querySelector(".folder-copy strong")!.getBoundingClientRect();
        const parent = option.querySelector(".folder-copy span")!.getBoundingClientRect();
        const bounds = option.getBoundingClientRect();
        return bounds.top <= name.top && name.bottom < parent.top && parent.bottom <= bounds.bottom;
      });
    });
    if (!separated) throw Error("Directory names and paths must fit in their own scrolling rows");
    await page.screenshot({path:join(process.env.ARTIFACTS!, "session-directories.png"), animations:"disabled"});
    await page.unroute(foldersRPC);
    const prompt = page.getByLabel("Prompt", {exact:true});
    await prompt.fill("Check the new session layout");
    await prompt.press("Enter");
    await page.getByLabel("Folder", {exact:true}).fill("/work/vada");
    await page.getByLabel("Folder", {exact:true}).blur();
    await button("Start the session").click();
    await prompt.waitFor({state:"detached"});
    await service.seed([...rows, {...rows[0], id:"fresh", archiveId:"fresh", key:"session:fresh", label:"Session layout"}]);
    await service.stream("fresh", "The new conversation is open.");
    await page.locator(".reader:visible").getByText("The new conversation is open.").waitFor();
    const fresh = page.getByRole("tab", {name:/Session layout/, selected:true});
    await fresh.waitFor();
    if (await page.locator(".list:visible").count() || await page.getByRole("tab").count() !== 3 || await fields.count() !== 1)
      throw Error("Starting a session left an Inbox beside it");
    await page.screenshot({path:join(process.env.ARTIFACTS!, "started-session.png"), animations:"disabled"});
    await closeField();
    await fresh.click({button:"middle"});
    await service.seed(rows);
    await page.locator(".reader:visible").waitFor();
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
    const hex = page.getByRole("textbox", {name:"Tint hex"});
    await hex.fill("#243148");
    const tints = () => page.locator(".desktop-surface:visible .desktop-tint")
      .evaluateAll(nodes => nodes.map(node => getComputedStyle(node).backgroundColor));
    const checkTint = async () => {
      const [left,right] = await tints();
      if (left !== "rgb(36, 49, 72)" || right !== "rgb(18, 20, 25)") throw Error("Independent pane tints");
    };
    await checkTint();
    await button("Vada").click();
    if ((await tints())[0] !== "rgb(18, 20, 25)") throw Error("Reset tint");
    await page.locator(".desktop-options:visible input[type=color]").fill("#243148");
    await checkTint();
    await button("Set as default for new tabs").click();
    await page.getByText("Saved for new tabs",{exact:true}).waitFor();
    await shot("background",24);
    await button("Dismiss background").click();
    await shot("glass", 24);
    await page.reload();
    await page.locator(".reader:visible").nth(1).getByText(/The workspace is ready/).waitFor();
    await checkTint();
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
      await conversations();
      if ((await tints())[0] !== "rgb(36, 49, 72)") throw Error("New Field tint");
      await page.locator(`.list:visible [data-key="${row.key}"] .title`).click();
      await page.getByRole("tab", {selected:true}).filter({hasText:row.label}).waitFor();
      await closeField();
    }
    if ((await tints())[0] !== "rgb(36, 49, 72)") throw Error("New conversation tint");
    if (!await page.locator(".desktop-surface:visible").evaluate(el =>
      el.getAttribute("data-source") === "desktop" && getComputedStyle(el.querySelector(".desktop-tint")!).opacity === "0.85")) {
      throw Error("New tabs did not inherit the saved background");
    }
    await page.locator(".dt-head:visible .dt-directory").waitFor();
    await page.evaluate(() => Promise.all(document.getAnimations().filter(a =>
      (a.effect as KeyframeEffect)?.target?.classList.contains("desktop-content")).map(a => a.finished)));
    const colors = await page.locator("[data-tab]").evaluateAll(tabs => tabs.map(tab => {
      const selected = tab.querySelector("[aria-selected=true]");
      const label = tab.querySelector("[role=tab] > span")!;
      const color = getComputedStyle(label).color;
      const edge = selected ? getComputedStyle(tab).outlineColor : getComputedStyle(tab).borderLeftColor;
      const title = tab.querySelector(".dt-lines b");
      if (title && getComputedStyle(title).color !== (selected ? "rgb(255, 254, 247)" : color)) return "";
      return color === edge ? color : "";
    }));
    if (colors.length !== rows.length || colors.includes("") || new Set(colors).size !== rows.length ||
        colors.at(-1) !== await page.locator(".dt-head:visible .dt-directory").evaluate(node=>getComputedStyle(node).color)) {
      throw Error("Tab labels or directory did not match the automatic colors");
    }
    const folders = await page.locator(".dt-flow .dt-lines small").allTextContents();
    if (folders.join(",") !== "vada,vada,atlas") throw Error("Missing tab directories: " + folders);
    await shot("colored");
    await button("Search open tabs").click();
    await shot("many");
    await page.keyboard.press("Escape");
    // A waiting tab can be pinned, in the background or already being read.
    const waiting = rows.map((row,i) => i === 0 || i === 3 ?
      {...row, state:"waiting", question:"Continue?"} : row);
    const resting = await positions();
    await service.seed(waiting);
    const glowing = page.locator(".dt-tab[data-waiting]");
    await glowing.nth(1).waitFor();
    const panel = page.locator(".dt-pane[data-waiting]:visible .desktop-panel");
    await panel.waitFor();
    const motion = () => page.evaluate(() => document.getAnimations()
      .filter(a => a instanceof CSSAnimation && a.animationName === "dt-breathe").length);
    if (await glowing.count() !== 2 || await motion() !== 3) throw Error("Unexpected waiting effects");
    await shot("waiting");
    if (JSON.stringify(await positions()) !== JSON.stringify(resting)) throw Error("Waiting moved the tabs");
    await page.emulateMedia({reducedMotion:"reduce"});
    await page.waitForFunction(() => getComputedStyle(document.querySelector(".dt-tab[data-waiting]")!, "::before").animationName === "none");
    if (await motion() || !await panel.evaluate(el => Number(getComputedStyle(el,"::after").opacity) > 0)) {
      throw Error("Waiting should stay visible without motion");
    }
    await shot("steady");
    await page.emulateMedia({reducedMotion:"no-preference"});
    await service.seed(rows.map(row => ({...row, state:"working"})));
    await glowing.first().waitFor({state:"detached"});
    await panel.waitFor({state:"detached"});
    if (await motion() || JSON.stringify(colors) !== JSON.stringify(await page.locator("[data-tab]").evaluateAll(
      tabs => tabs.map(tab => getComputedStyle(tab.querySelector("[role=tab] > span")!).color)))) throw Error("Accent changed after waiting");
    await shot("resumed");
    if (JSON.stringify(await positions()) !== JSON.stringify(resting)) throw Error("Resuming moved the tabs");
    await page.locator(".dt-waiting").waitFor({state:"detached"});
    const outside = {...rows[0], id:"outside", archiveId:"outside", key:"session:outside",
      label:"Draft release notes for the Linux desktop app and check the changes since the previous release", state:"waiting", question:"Which changes should I include?"};
    await service.seed([...waiting, outside]);
    await button("3 waiting for you").click();
    const list = page.getByRole("dialog",{name:"Waiting for you"});
    await list.getByText(outside.label,{exact:true}).waitFor();
    await shot("waiting-list");
    await list.getByText(rows[0].label,{exact:true}).click();
    await page.locator("[data-pinned] [aria-selected=true]").waitFor();
    if (await page.getByRole("tab").count() !== 4) throw Error("Duplicated a waiting conversation");
    await button("3 waiting for you").click();
    await list.getByText(outside.label,{exact:true}).click();
    await page.getByRole("tab",{name:/Draft release notes/, selected:true}).waitFor();
    await page.locator(".dock-input textarea:focus").waitFor();
    if (await page.getByRole("tab").count() !== 5) throw Error("Did not open a new conversation");
    const paneTitle = page.locator(".dt-head:visible .dt-name");
    if (await paneTitle.innerText() !== outside.label || !await paneTitle.evaluate(el =>
      getComputedStyle(el).color === getComputedStyle(document.querySelector('[data-tab]:has([aria-selected=true])')!).outlineColor))
      throw Error("Pane title or color mismatch");
    await shot("waiting-jump");
    const draft = page.locator(".dock-input textarea:focus");
    await draft.fill("Keep this draft");
    await button("New tab").click();
    await conversations();
    const openRow = page.locator('.list:visible [data-key="session:outside"] .title');
    await openRow.waitFor();
    const color = await page.getByRole("tab",{name:/Draft release notes/}).evaluate(el =>
      getComputedStyle(el.closest("[data-tab]")!).borderLeftColor);
    if (await openRow.evaluate(el => getComputedStyle(el).color) !== color) throw Error("Inbox color mismatch");
    await shot("open-colors");
    await openRow.click();
    await draft.waitFor();
    if (await draft.inputValue() !== "Keep this draft" || await page.getByRole("tab").count() !== 6)
      throw Error("The original draft did not receive focus");
    await closeField();
    await draft.waitFor();
    if (await draft.inputValue() !== "Keep this draft" || await page.getByRole("tab").count() !== 5)
      throw Error("Inbox lost the original tab");
    const archive = async () => {
      await page.locator(".dt-head:visible button.more").click();
      await page.getByRole("menuitem",{name:"Archive",exact:true}).click();
    };
    await archive();
    await page.locator("[data-pinned] [aria-selected=true]").waitFor();
    await page.getByRole("tab",{name:/Draft release notes/}).waitFor({state:"detached"});
    await draft.waitFor();
    await shot("archive-return");
    // Archive a pinned conversation, then close the remaining conversations
    // by archiving them. The last close should reveal one usable Field.
    for (let count = 4; count > 0; count--) {
      await archive();
      if (count > 1) await page.locator("[data-tab]").nth(count-1).waitFor({state:"detached"});
    }
    await conversations();
    await page.locator(".list:visible [data-row]").first().waitFor({state:"detached"});
    await page.screenshot({path:join(process.env.ARTIFACTS!, "archive-inbox.png")});
    assert("archive-inbox", await page.getByRole("tab").count() === 1 && await home.isVisible() && await page.locator(".reader:visible").count() === 0);

    // Reproduce the ten-tab workspace without relying on the test compositor's output size.
    await page.setViewportSize({width:2560, height:1440});
    await service.seed(rows);
    await item.click();
    await page.getByRole("tab", {name:/Desktop workspace/, selected:true}).waitFor();
    await closeField();
    const tabs = page.locator(".dt-flow [role=tab]");
    await tabs.first().waitFor();
    for (let i = 1; i < 10; i++) {
      await button("Window menu").click();
      await button("Duplicate tab").click();
      await tabs.nth(i).waitFor();
    }
    const ten = await positions();
    if (await page.locator(".dt-flow").evaluate(el => el.scrollWidth > el.clientWidth)) {
      throw Error("Ten tabs should fit at desktop width");
    }
    await tabs.nth(2).click();
    await page.locator(".dt-flow [data-tab]:nth-child(3) [aria-selected=true]").waitFor();
    if (JSON.stringify(await positions()) !== JSON.stringify(ten)) throw Error("Selection moved the tabs");
    await page.screenshot({path:join(process.env.ARTIFACTS!, "ten-tabs.png"), animations:"disabled"});
    await button("New tab").click();
    await home.waitFor();
    const next = await positions();
    if (next.length !== 11 || next.some(([id,,width],i) => i < 10 && (id !== ten[i][0] || width !== ten[i][2]))) {
      throw Error("Opening a Field changed the order or width of existing tabs");
    }
    await page.setViewportSize({width:540,height:680});
    const fullyVisible = async () => {
      const bounds = await page.locator(".dt-flow").evaluate(el => {
        const strip = el.getBoundingClientRect();
        const tab = el.querySelector("[data-tab]:has([aria-selected=true])")!.getBoundingClientRect();
        const labels = [...el.querySelectorAll(".dt-lines")].map(line => line.getBoundingClientRect());
        return {
          left:tab.left-strip.left, right:strip.right-tab.right,
          top:Math.min(...labels.map(label => label.top)) - strip.top,
          bottom:strip.top + el.clientHeight - Math.max(...labels.map(label => label.bottom)),
          verticalScrollbar:strip.width - el.clientWidth,
        };
      });
      console.log("Overflow selection", bounds);
      return bounds.left >= -1 && bounds.right >= -1 && bounds.top >= 0 && bounds.bottom >= 0 &&
        bounds.verticalScrollbar < 1;
    };
    await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
    await page.screenshot({path:join(process.env.ARTIFACTS!, "resized-tabs.png"), animations:"disabled"});
    if (!await fullyVisible()) throw Error("Selected tab clipped after resizing");
    await page.keyboard.press("Control+Tab");
    await page.locator(".dt-flow [data-tab]:first-child [aria-selected=true]").waitFor();
    if (!await fullyVisible()) throw Error("Selected tab clipped on a narrow display");
    await page.screenshot({path:join(process.env.ARTIFACTS!, "overflow-tabs.png"), animations:"disabled"});
  },
};
export default scenario;
