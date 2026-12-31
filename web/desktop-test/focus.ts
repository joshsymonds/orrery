import { chooseProject, conversations } from "./tabs";
import { create } from "@bufbuild/protobuf";
import type { Page } from "playwright-core";
import { HeadlessSessionSchema } from "../src/gen/vada/v1/vada_pb";
import { rowsFrom } from "../src/rows";
import type { Capture, Scenario } from "./api";
import { input, ipc } from "./compositor";

const first = "focus-one";
const second = "focus-two";
const interruptMethod = "Control.Interrupt";
const interrupt = "/vada.v1.Control/Interrupt";
const list = "Sessions.ListHeadless";
const composer = ".dock-input textarea:visible";
const focused = composer + ":focus";
const row = (id: string) => `[data-row][data-key="session:${id}"]:visible`;
const checks = ["long draft", "pointer", "back", "forward", "refresh", "former shortcuts", "overlay and IME", "interrupt"];

async function typeImmediately(page: Page, capture: Capture, name: string) {
  const input = page.locator(focused);
  const before = await page.evaluate(() => {
    const active = document.activeElement;
    return active instanceof HTMLTextAreaElement ? active.value : null;
  });
  await page.keyboard.type("jk1");
  const passed = before !== null && await input.count() === 1 && await input.inputValue() === before + "jk1";
  capture.trace("keyboard", { ok: passed });
  capture.assert(name, passed);
}

async function escape(page: Page, capture: Capture, name: string, expected: string) {
  const before = (await capture.service.calls(interruptMethod)).length;
  const response = page.waitForResponse(r => r.url().endsWith(interrupt));
  await page.keyboard.press("Escape");
  const ok = (await response).ok();
  const calls = (await capture.service.calls(interruptMethod)).slice(before);
  capture.trace("keyboard", { calls: calls.length, ok });
  capture.assert(name, ok && calls.length === 1 && (calls[0] as { id?: string })?.id === expected);
}

async function readers(page: Page, capture: Capture, mode: string) {
  const name = (check: string) => mode + " " + check;
  const baseline = (await capture.service.calls(interruptMethod)).length;
  const select = async (id: string) => {
    await page.locator(row(id)).click();
    await page.locator(row(id) + '[aria-current="true"]').waitFor();
  };
  await select(second);
  await select(first);
  await select(second);
  await typeImmediately(page, capture, name("pointer"));
  if (mode === "browser") await page.evaluate(() => history.back());
  else await page.getByRole("button", { name: "Go back", exact: true }).click();
  await page.locator(row(first) + '[aria-current="true"]').waitFor();
  await typeImmediately(page, capture, name("back"));
  if (mode === "browser") await page.evaluate(() => history.forward());
  else await page.getByRole("button", { name: "Go forward", exact: true }).click();
  await page.locator(row(second) + '[aria-current="true"]').waitFor();
  await typeImmediately(page, capture, name("forward"));

  const input = page.locator(focused);
  const saved = await input.inputValue();
  const gap = () => input.evaluate(async el => {
    await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)));
    return el.scrollHeight - el.clientHeight - el.scrollTop;
  });
  await input.fill("A long draft with soft wrapping. ".repeat(55));
  await page.keyboard.type("end");
  const wrapped = await gap();
  await page.keyboard.press("Shift+Enter");
  const newline = await gap();
  const overflow = await input.evaluate(el => el.scrollTop > 0);
  await input.evaluate(el => {
    el.scrollTop = 0;
    (el as HTMLTextAreaElement).setSelectionRange(3, 3);
  });
  await page.keyboard.type("x");
  const earlier = await gap();
  console.log(mode,"draft gaps after wrap, newline and earlier edit",wrapped,newline,earlier);
  capture.assert(name("long draft"), overflow && Math.abs(wrapped) <= 1 && Math.abs(newline) <= 1 && earlier > 0 &&
    await input.evaluate(el => (el as HTMLTextAreaElement).selectionStart === 4));
  await input.fill(saved);
  await input.evaluate(el => (el as HTMLTextAreaElement).setSelectionRange(1, 2));
  const marker = mode + " stream update";
  await capture.service.stream(second, marker);
  await page.getByText(marker, { exact: true }).first().waitFor();
  capture.assert(name("refresh"), await input.evaluate(el => {
    const box = el as HTMLTextAreaElement;
    return box.selectionStart === 1 && box.selectionEnd === 2;
  }));

  const tabs = page.getByRole("tab");
  const count = await tabs.count();
  const value = await input.inputValue();
  const keys = "jkggGnm12/?";
  await page.keyboard.type(keys);
  const typed = await input.inputValue() === value.slice(0, 1) + keys + value.slice(2);
  await input.evaluate(el => (el as HTMLElement).blur());
  await page.keyboard.type(keys);
  if (await input.count()) throw Error("Unrelated keys focused the composer");
  await page.keyboard.press("i");
  if (await input.inputValue() !== value.slice(0, 1) + keys + value.slice(2)) {
    throw Error("Refocusing with i changed the draft");
  }
  await page.keyboard.press("i");
  if (await input.inputValue() !== value.slice(0, 1) + keys + "i" + value.slice(2)) {
    throw Error("Typing i in the focused draft did not insert text at the caret");
  }
  await input.blur();
  if (mode === "installed") {
    await page.keyboard.press("Control+1");
    if (await tabs.count() !== count) throw Error("Control+1 changed tabs");
    await page.keyboard.press("Control+t");
    await tabs.nth(count).and(page.getByRole("tab",{selected:true,name:/Field/})).waitFor();
    await page.keyboard.press("Control+w");
    await tabs.nth(count).waitFor({state:"detached"});
    await page.locator(row(second) + '[aria-current="true"]').waitFor();
  }
  capture.assert(name("former shortcuts"), typed && await tabs.count() === count &&
    await page.locator(row(second) + '[aria-current="true"]').isVisible() &&
    await page.locator('[role="dialog"]:visible, .find input:visible, .read.pinned:visible').count() === 0);

  await select(second);
  await input.dispatchEvent("keydown", { key: "Escape", isComposing: true, bubbles: true });
  for (const modifier of ["Shift", "Alt", "Control", "Meta"]) await page.keyboard.press(modifier + "+Escape");
  const more = page.locator(".convo-head button.more:visible");
  await more.click();
  const menu = page.locator(".head-menu:visible");
  await menu.waitFor();
  await page.keyboard.press("Escape");
  if (await menu.isVisible()) await more.click();
  await page.getByRole("button", { name: "Search conversations", exact: true }).click();
  const search = page.locator('input[aria-label="Search conversations"]:visible');
  await search.waitFor();
  await page.keyboard.type("focus");
  if (await search.inputValue() !== "focus") throw Error("Search form lost input");
  await page.keyboard.press("Escape");
  await search.waitFor({ state: "hidden" });
  await select(second);
  capture.assert(name("overlay and IME"), (await capture.service.calls(interruptMethod)).length === baseline);
  // Exercise actual copy and paste inside the disposable browser/compositor.
  const code = "  echo 'Vada'\necho ✓";
  const source = "**" + mode + " sample**\n\n~~~sh\n" + code + "\n~~~";
  await capture.service.stream(second, source);
  const reply = page.locator(".reply:visible").filter({hasText:mode + " sample"}).last();
  const draft = page.locator(composer);
  const prior = await draft.inputValue();
  for (const [label, expected] of [["Copy response", source], ["Copy code", code]]) {
    const button = reply.locator('button.copy-source').nth(label === "Copy response" ? 0 : 1);
    await button.click();
    await button.and(page.locator('[aria-label="Copied"],[aria-label="Copy failed"]')).waitFor();
    const status = await button.getAttribute("aria-label");
    console.log(mode, label, status);
    if (status !== "Copied") throw Error("Copy feedback");
    await draft.fill("");
    await page.keyboard.press("Control+v");
    await page.waitForFunction(value => (document.activeElement as HTMLTextAreaElement)?.value === value, expected);
  }
  await draft.fill(prior);
  await escape(page, capture, name("interrupt"), second);
}

async function delayed(page: Page, capture: Capture, mode: string) {
  const before = (await capture.service.calls(list)).length;
  const release = await capture.service.hold(list);
  try {
    await Promise.all([
      page.waitForRequest(request => request.url().endsWith("/vada.v1.Sessions/ListHeadless")),
      page.reload(),
    ]);
    while ((await capture.service.calls(list)).length === before) await page.evaluate(() => new Promise(requestAnimationFrame));
    capture.trace("comparison", { before, after: (await capture.service.calls(list)).length });
    if (await page.locator(composer).count()) throw Error("Composer available before list");
  } finally {
    await release();
  }
  await page.locator(composer).waitFor();
  await typeImmediately(page, capture, mode + " delayed loading");
}

export const focus: Scenario = {
  assertions: ["browser delayed loading", "installed delayed loading", ...["browser", "installed"].flatMap(mode => checks.map(c => mode + " " + c)),
    "Field home", "status alignment", "single pane layout", "Field retained", "retained tab", "tab shortcuts", "mixed shortcuts", "Find to composer", "Find to interrupt", "split reselected", "paired left", "paired right", "native window", "window interrupt"],
  async run(capture) {
    const { service, installed } = capture;
    const seed = (moved = false) => service.seed(rowsFrom([], [], [first, second].map(id =>
      create(HeadlessSessionSchema, { id, host: "capture", dir: moved && id === second ? "/relocated" : "/" + id, label: id, state: "working" }))));
    await seed();
    const browser = await capture.browser(service.origin);
    await browser.goto(service.origin + "/#/inbox/session/" + first);
    await browser.locator(composer).waitFor();
    await delayed(browser, capture, "browser");
    await readers(browser, capture, "browser");
    await browser.close();

    await seed();
    const source = await installed.launch("focus");
    await source.activate();
    const page = source.page;
    // Check the wide layout in the floating window.
    ipc("action", "set-window-width", "--id", source.id, "1000");
    await page.waitForFunction(() => innerWidth >= 900);
    const strip = page.locator(".dt-bar");
    const all = strip.getByRole("tab");
    const field = strip.getByRole("tab",{name:/Field/,selected:true});
    await field.waitFor();
    const tabId = (index: number) => all.nth(index).locator("..").getAttribute("data-tab");
    const surface = page.locator(".desktop-surface:visible");
    const prepareField = async (index: number, project: string, dx: number) => {
      await chooseProject(page, project);
      const tab = await tabId(index);
      const pane = await surface.getAttribute("data-surface");
      if (!tab || !pane) throw Error("Missing Field identity");
      const viewport = surface.locator(".fp-viewport");
      await viewport.dragTo(viewport, {
        sourcePosition: { x: 160, y: 160 }, targetPosition: { x: 160 + dx, y: 160 },
      });
      await page.getByRole("button", { name: "Recenter Field" }).waitFor();
      return { tab, pane, project, dx };
    };
    await page.locator(".fp-board:visible .fp-node").first().waitFor();
    const home = await prepareField(0, first, 60);
    await conversations(page);
    const entry = page.locator(row(first) + " .title");
    await entry.waitFor();
    capture.assert("Field home", await page.locator(".list:visible").evaluate(el =>
      el.getBoundingClientRect().width === innerWidth) &&
      await entry.evaluate(el => getComputedStyle(el).fontSize === "18px") &&
      !await page.locator(".reader, [data-row][aria-current=true]").count() && await all.count() === 1);
    await entry.click();
    await page.locator(focused).waitFor();
    capture.assert("single pane layout", await page.locator(".desktop-surface:visible").evaluate(el =>
      el.getBoundingClientRect().width === innerWidth) &&
      await page.locator(composer).evaluate(el => getComputedStyle(el).fontSize === "18px"));
    capture.assert("status alignment", await page.locator(focused).evaluate(box => {
      const dock = box.closest(".dock-box")!;
      const bar = dock.querySelector(".statebar")!.getBoundingClientRect();
      const word = dock.querySelector(".statebar .word")!.getBoundingClientRect();
      return getComputedStyle(dock).boxShadow === "none" && word.height > 0 &&
        Math.abs(word.left - box.getBoundingClientRect().left) <= 1 &&
        Math.abs(word.top + word.height / 2 - bar.top - bar.height / 2) <= 1;
    }));
    if (await all.count() !== 2 || await tabId(0) !== home.tab) throw Error("Lost first Field");
    await page.getByRole("button", {name:"New tab",exact:true}).click();
    await all.nth(2).and(field).waitFor();
    const prior = await prepareField(2, second, -60);
    await conversations(page);
    await page.locator(row(second) + " .title").click();
    await page.locator(focused).waitFor();
    const selected = strip.getByRole("tab", {selected:true});
    capture.assert("Field retained", await all.count() === 4 && home.tab !== prior.tab && home.pane !== prior.pane &&
      await tabId(0) === home.tab && await tabId(2) === prior.tab &&
      await all.nth(3).and(strip.getByRole("tab",{selected:true,name:/focus-two/})).isVisible());

    const checkField = async (index: 0 | 2) => {
      const expected = index === 0 ? home : prior;
      await all.nth(index).and(field).waitFor();
      await surface.locator(".fp-board:visible").waitFor();
      if (await tabId(index) !== expected.tab || await surface.getAttribute("data-surface") !== expected.pane ||
          await surface.locator(".fp-project").innerText() !== expected.project) {
        throw Error("Lost Field for " + expected.project);
      }
      await page.waitForFunction(dx => {
        const world = document.querySelector(".dt-view:not([hidden]) .fp-world");
        if (!world) return false;
        const viewport = world.parentElement!;
        const origin = new DOMMatrix(getComputedStyle(world).transform);
        return origin.m41 === viewport.clientWidth / 2 + dx && origin.m42 === viewport.clientHeight / 2;
      }, expected.dx);
      if (await page.locator(composer).count()) throw Error("Field exposed a composer");
    };
    for (const index of [0,2] as const) {
      await all.nth(index).click();
      await page.getByRole("button",{name:"Open Field",exact:true}).click();
      await checkField(index);
    }
    await all.nth(3).click();
    await page.locator(focused).waitFor();
    // Visit every stop in both directions, including wraparound from the last reader.
    await page.locator(focused).fill("second recipient");
    for (const [keys, index] of [
      [["Control_L","Tab"],0], [["Control_L","Tab"],1],
      [["Super_L","Shift_L","bracketright"],2], [["Super_L","Shift_L","bracketright"],3],
      [["Control_L","Shift_L","Tab"],2], [["Control_L","Shift_L","Tab"],1],
      [["Super_L","Shift_L","bracketleft"],0], [["Super_L","Shift_L","bracketleft"],3],
    ] as const) {
      input(...keys.map(k => "+" + k), ...[...keys].reverse().map(k => "-" + k));
      await all.nth(index).and(selected).waitFor();
      if (index === 0 || index === 2) {
        await checkField(index);
      } else {
        await page.locator(focused).waitFor();
        if (await page.locator(focused).inputValue() !== (index === 3 ? "second recipient" : "")) {
          throw Error("Wrong reader after cycling");
        }
      }
    }
    // Leave the outgoing Field's search editor focused. The selected
    // reader must receive the very first keystroke without a focus click.
    await all.nth(0).click();
    await page.getByRole("button",{name:"Find",exact:true}).click();
    const find = page.getByLabel("Find conversation",{exact:true}).and(page.locator("input:visible"));
    await find.fill("focus");
    input("+Control_L","+Tab","-Tab","-Control_L");
    await all.nth(1).and(selected).waitFor();
    await typeImmediately(page,capture,"Find to composer");
    await escape(page,capture,"Find to interrupt",first);
    await page.locator(composer).fill("");
    await all.nth(3).click();
    await page.locator(focused).waitFor();
    const accepted = page.waitForResponse("**/vada.v1.Inbox/Send");
    await page.keyboard.press("Enter");
    if (!(await accepted).ok()) throw Error("Shortcut send failed");
    const sent = await service.calls("Inbox.Delivery") as { Body: { Say: { id: string; text: string } } }[];
    capture.assert("mixed shortcuts",sent.length === 1 && sent[0].Body.Say.id === second &&
      sent[0].Body.Say.text === "second recipient");
    for (const index of [3,2,0]) {
      const closing = await all.nth(index).elementHandle();
      await closing.click({button:"middle"});
      await closing.waitForElementState("hidden");
    }
    await strip.getByRole("tab",{selected:true,name:/focus-one/}).waitFor();
    await delayed(page, capture, "installed");
    await page.getByRole("button", {name:"Window menu"}).click();
    await page.getByRole("button", {name:"Show Inbox sidebar"}).click();
    await readers(page, capture, "installed");
    await page.locator(row(first)).click();
    await page.getByRole("tab", { selected: true, name: /focus-one/ }).waitFor();
    const original = page.getByRole("tab", { selected: true });
    await original.click({ button: "right" });
    await page.getByText("Duplicate tab", { exact: true }).click();
    const tabs = page.getByRole("tab");
    await tabs.nth(1).and(original).waitFor();
    await tabs.first().click();
    await tabs.first().and(original).waitFor();
    await typeImmediately(page, capture, "retained tab");
    const draft = await page.locator(focused).inputValue();
    // keyd sends the Control chords on Gnomon. Test raw Meta events too.
    for (const [keys, index] of [
      [["Control_L", "Shift_L", "Tab"], 1], [["Control_L", "Tab"], 0],
      [["Super_L", "Shift_L", "bracketright"], 1], [["Super_L", "Shift_L", "bracketleft"], 0],
    ] as const) {
      input(...keys.map(k => "+" + k), ...[...keys].reverse().map(k => "-" + k));
      await tabs.nth(index).and(original).waitFor();
      await page.locator(focused).waitFor();
      if (await page.locator(focused).inputValue() !== (index === 0 ? draft : "")) {
        throw Error("Tab shortcut changed drafts");
      }
    }
    capture.assert("tab shortcuts", await tabs.count() === 2 && await tabs.first().and(original).isVisible());
    const hidden = page.locator(".dt-view[hidden] .dock-input textarea");
    await hidden.dispatchEvent("keydown", { key: "Escape", bubbles: true });
    const copy = tabs.nth(1);
    const tab = await copy.getAttribute("aria-label");
    const id = await copy.locator("..").getAttribute("data-tab-id");
    if (!id || !tab) throw new Error("Missing transferable tab identity");
    const [destination] = await Promise.all([page.context().waitForEvent("page"), installed.drag(source, null, tab)]);
    await destination.locator(`[data-tab-id="${id}"] [aria-selected=true]`).waitFor();
    await page.locator(`[data-tab-id="${id}"]`).waitFor({ state: "detached" });
    const other = (await installed.windows()).find(w => w.page === destination);
    if (!other) throw new Error("Detached tab did not create a window");
    await source.activate();
    await original.click({ button: "right" });
    await page.getByRole("button", {name:"Hide Inbox sidebar"}).click();
    await original.click({button:"right"});
    await page.getByRole("button", { name: "Split conversation" }).click();
    const panes = page.locator(composer);
    await panes.nth(1).waitFor();
    for (const [index, side] of ["left", "right"].entries()) {
      await page.locator(".read:visible").nth(index).click();
      if (!await panes.nth(index).evaluate(el => document.activeElement === el)) {
        throw new Error("Wrong paired pane focused");
      }
      await panes.nth(index).blur();
      await page.keyboard.press("i");
      if (!await panes.nth(index).evaluate(el => document.activeElement === el)) {
        throw Error("i did not return to the selected pane");
      }
      // The original pane has a past. The new pane starts with just its own reader.
      // Empty navigation controls are hidden. The new pane must have
      // neither a visible Back action nor any hidden history to activate.
      const back = page.locator('.dt-bar button[aria-label="Go back"]');
      if (index === 1 && await back.isVisible()) throw Error("Empty history occupied the tab bar");
      if (await back.isEnabled() !== (index === 0)) throw Error("History belongs to the wrong pane");
      if (index === 0) {
        await back.click();
        const pair = page.locator(".dt-pane:visible");
        const current = (id: string) => `.dt-head .dt-directory[title="/${id}"]`;
        await pair.first().locator(current(second)).waitFor({ state: "attached" });
        if (await pair.last().locator(current(first)).count() !== 1 ||
            !await panes.first().evaluate(el => document.activeElement === el)) {
          throw Error("Back changed the other conversation or lost composer focus");
        }
      }
      await typeImmediately(page, capture, "paired " + side);
    }
    await service.stream(second,Array.from({length:80},(_,i) => "History " + i).join("\n\n"));
    const pair = page.locator(".desktop-surface:visible");
    await pair.first().getByText("History 79",{exact:true}).waitFor();
    const scroll = pair.first().locator(".reader");
    await scroll.evaluate(el => el.scrollTop = 120);
    const ids = () => pair.evaluateAll(nodes => nodes.map(el => el.getAttribute("data-surface")));
    const before = await ids();
    const drafts = await panes.evaluateAll(nodes => nodes.map(el => (el as HTMLTextAreaElement).value));
    await panes.last().click();
    await page.getByRole("button",{name:"New tab",exact:true}).click();
    await field.waitFor();
    await seed(true);
    await chooseProject(page, "relocated");
    await page.locator(".fp-board:visible .fp-node").filter({hasText:second}).click();
    await panes.first().and(page.locator(focused)).waitFor();
    await pair.first().locator('.dt-directory[title="/relocated"]').waitFor({state:"attached"});
    capture.assert("split reselected", await all.count() === 2 && before.length === 2 &&
      before.every(Boolean) && JSON.stringify(before) === JSON.stringify(await ids()) &&
      await panes.first().inputValue() === drafts[0] && await panes.last().inputValue() === drafts[1] &&
      await scroll.evaluate(el => el.scrollTop) === 120);
    await panes.last().click();
    await other.activate();
    await page.locator('.dt-workspace[data-active=false]').waitFor();
    const beforeInactive = (await service.calls(interruptMethod)).length;
    await panes.last().dispatchEvent("keydown", { key: "Escape", bubbles: true });
    if (!(await capture.compositor.observe(other)).focused) throw new Error("Detached window is in background");
    await typeImmediately(other.page, capture, "native window");
    if ((await service.calls(interruptMethod)).length !== beforeInactive) throw Error("Inactive copy interrupted");
    await escape(other.page, capture, "window interrupt", first);
  },
};

export default focus;
