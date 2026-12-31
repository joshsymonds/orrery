import { chooseProject, conversations } from "./tabs";
import type { Locator, Page } from "playwright-core";
import type { Row } from "../src/rows";
import type { Capture, InstalledWindow, Scenario } from "./api";
import { app, windows, until, ipc } from "./compositor";

const primary: Row = {
  key: "session:atlas", kind: "session", id: "atlas", archiveId: "atlas", archiveKind: "headless",
  project: "/atlas", label: "Atlas", state: "idle", host: "local", summary: "", question: "",
  questionHash: "", tool: "", changed: 1, seen: 1, unseen: false, archived: false, putOff: false,
};
const other = { ...primary, key: "session:other", id: "other", archiveId: "other", label: "Other", project: "/other" };
const assertions = ["DesktopCombined transferred pair", "DesktopCombined restored copies",
  "DesktopCombined active delivery", "DesktopCombined compositor controls", "DesktopCombined surviving session"] as const;

const selected = (p: Page) => p.getByRole("tab", { selected: true });
const panes = (p: Page) => p.locator(".desktop-surface:visible");
const box = (pane: Locator) => pane.locator(".dock-input textarea:visible");
async function atlasFieldId(p: Page, selected: boolean) {
  const tab = p.locator("[data-home]").getByRole("tab", { name: /^Field · atlas — /, selected });
  if (!await tab.isVisible()) return;
  return tab.evaluate(el => el.closest("[data-tab]")?.getAttribute("data-tab"));
}

async function menu(p: Page, name: string) {
  await selected(p).click({ button: "right" });
  await p.getByRole("button", { name, exact: true }).click();
}

async function run(c: Capture) {
  const { service, installed } = c;
  await service.discovery("a".repeat(64), [{dir:primary.project, repositoryId:"atlas"}]);
  await service.seed([primary, other]);
  for (let i = 0; i < 48; i++) await service.stream(primary.id, "Entry " + i);
  const first = await installed.launch("combined");
  const p = first.page;
  if(p.url().startsWith("data:")) throw Error("offline");
  await chooseProject(p, "atlas");
  const fieldId = await atlasFieldId(p, true);
  if (!fieldId) throw Error("Missing Atlas Field identity");
  await conversations(p);
  await p.locator('[data-row][data-key="session:atlas"] .title').click();
  await panes(p).getByText("Entry 47", { exact: true }).waitFor();
  if (await p.getByRole("tab").count() !== 2 || await atlasFieldId(p, false) !== fieldId) throw Error("Unexpected startup tabs");
  await menu(p, "Duplicate tab");
  await p.getByRole("tab").nth(2).waitFor();
  await menu(p, "Split conversation");
  await panes(p).nth(1).getByText("Entry 47", { exact: true }).waitFor();
  await menu(p, "Mint");
  await p.getByRole("button", { name: "Mint", pressed: true }).waitFor();
  await p.getByRole("button", { name: "Label this tab only" }).click();
  const label = p.getByRole("textbox", { name: "Tab name" });
  await label.fill("Review");
  await label.press("Enter");
  await selected(p).filter({ hasText: "Review" }).waitFor();
  await menu(p, "Rename conversation");
  const rename = p.getByRole("dialog", { name: "Rename" }).getByRole("textbox");
  await rename.fill("Revised");
  await rename.press("Enter");
  await p.getByRole("tab", { name: /Revised/ }).waitFor();
  await menu(p, "Pin tab");
  const pinned = p.locator("[data-pinned]");
  await pinned.waitFor();
  const left = panes(p).first();
  const right = panes(p).last();
  await right.locator(".dt-head button.more").click();
  await p.getByRole("menuitem",{name:"Background"}).click();
  await right.getByLabel("Pane background").selectOption("solid");
  await right.locator(':scope[data-source="solid"] .desktop-panel').waitFor();
  await p.getByRole("button",{name:"Dismiss background"}).click();
  await left.locator(".dt-head button.more").click();
  await p.getByRole("menuitem",{name:"Background"}).click();
  await left.getByLabel("Pane background").selectOption("desktop");
  await left.getByLabel("Background opacity").fill("0");
  await left.getByLabel("Pane divider").fill("43");
  await left.locator('.desktop-tint[style*="opacity: 0"]').waitFor();
  await p.getByRole("button",{name:"Dismiss background"}).click();
  await box(left).fill("Left");
  await box(panes(p).last()).fill("Right");
  await box(panes(p).last()).click();
  await position(left, 120);
  await position(panes(p).last(), 360);
  const pair = await identity(p);
  const [destination] = await Promise.all([
    p.context().waitForEvent("page"), menu(p, "Move to new window"),
  ]);
  await destination.locator("[data-pinned]").waitFor();
  await pinned.waitFor({ state: "detached" });
  const moved = (await installed.windows()).find(w => w.page === destination);
  if (!moved) throw Error("Missing destination");
  await first.activate();
  await p.getByRole("tab", { name: /Revised/ }).click();
  await box(panes(p)).fill("Original");
  const original = await identity(p);

  await position(panes(p), 240);
  await moved.activate();
  c.trace("pointer", { matched: native(moved, "Review") });
  c.assert(assertions[0], await intact(moved, pair) && await single(first, original, fieldId) &&
    (await service.calls("Control.Rename")).length === 1);

  console.log("Restart with reordered sessions and held list");
  const revised = { ...primary, label: "Revised" };
  await service.seed([other, revised]);
  const list = "Sessions.ListHeadless";
  const before = (await service.calls(list)).length;
  const release = await service.hold(list);
  let restored: InstalledWindow[];
  try {
    restored = await installed.restart();
    while ((await service.calls(list)).length === before) await restored[0].page.evaluate(() => new Promise(requestAnimationFrame));
  } finally {
    await release();
  }
  await until(() => windows().filter(w => w.app_id === app).length === 2 || undefined);
  restored = await installed.windows();
  for (const w of restored) await selected(w.page).waitFor();
  const review = (await Promise.all(restored.map(async w => await w.page.locator("[data-pinned]").count() ? w : undefined))).find(Boolean);
  const source = restored.find(w => w !== review);
  if (!review || !source) throw Error("Window ownership");
  const page = review.page;
  await review.activate();
  await service.stream(primary.id, "Live update");
  for (const pane of [panes(source.page), panes(page).first(), panes(page).last()]) {
    await pane.getByText("Live update", { exact: true }).waitFor();
  }
  c.assert(assertions[1], restored.length === 2 && await intact(review, pair) && await single(source, original, fieldId) &&
    !(await service.calls("Inbox.Send")).length && !(await service.calls("Control.Say")).length);

  console.log("Type, deliver and interrupt in restored right pane");
  const active = box(panes(page).last());
  await panes(page).last().locator(".dock-input textarea:focus").waitFor();
  await page.keyboard.press("End");
  await page.keyboard.type("jk1");
  if (!checked({ typed: await active.inputValue() === "Rightjk1", focused: await page.evaluate(() => document.hasFocus()),
    activeWindow: await page.locator(".dt-workspace[data-active=true]").count() === 1 })) throw Error("Inactive composer");
  const sent = page.waitForResponse(r => r.url().endsWith("/vada.v1.Inbox/Send"));
  await page.keyboard.press("Enter");
  const accepted = (await sent).ok();
  console.log("Send accepted", accepted);
  await service.seed([other, { ...revised, state: "working" }]);
  await panes(page).last().getByRole("button", { name: "Interrupt", exact: true }).waitFor();
  const interrupted = page.waitForResponse(r => r.url().endsWith("/vada.v1.Control/Interrupt"));
  await page.keyboard.press("Escape");
  const stopped = (await interrupted).ok();
  console.log("Interrupt accepted", stopped);
  c.trace("keyboard", { ok: accepted && stopped });
  const browser = await c.browser(service.origin);
  await browser.goto(service.origin + "/#/inbox/session/atlas");
  await browser.getByText("Live update", { exact: true }).waitFor();
  const webInput = box(browser.locator("body"));
  await webInput.fill("Browser");
  const deliveries = await service.calls("Inbox.Delivery") as { Body: { Say: { id: string; text: string } } }[];
  const turns = await service.calls("Control.Interrupt") as { id: string }[];
  c.assert(assertions[2], accepted && stopped && deliveries.length === 1 &&
    deliveries[0].Body.Say.id === primary.id && deliveries[0].Body.Say.text === "Rightjk1" &&
    (await service.calls("Inbox.Send")).length === 1 && turns.length === 1 && turns[0].id === primary.id &&
    await active.inputValue() === "" && await box(panes(page).first()).inputValue() === "Left" &&
    await single(source, original, fieldId) && await webInput.inputValue() === "Browser" && !await browser.locator(".dt-workspace").count());

  await source.close();
  ipc("action", "close-window", "--id", review.id);
  await page.getByText("Unpin tabs before closing this window.").click();
  console.log("Compare Desktop and Solid against two compositor backgrounds");
  const dark = await sample(c, review, "#121212");
  const light = await sample(c, review, "#ededed");
  c.trace("comparison", { before: dark[0], after: light[0] });
  console.log("Compositor samples", dark, light);
  c.assert(assertions[3], dark[0] === 18 && light[0] === 237 && dark[1] === light[1] &&
    !await page.locator("[data-placeholder]").count());

  await menu(page, "Unpin tab");
  await page.locator("[data-pinned]").waitFor({ state: "detached" });
  await review.close();
  console.log("Verify native shutdown and live browser session");
  await until(() => !windows().some(w => w.app_id === app) || undefined);
  await service.stream(primary.id, "Still available");
  await browser.getByText("Still available", { exact: true }).waitFor();
  c.assert(assertions[4], !(await installed.windows()).length && await webInput.inputValue() === "Browser" &&
    (await service.calls("Inbox.Delivery")).length === 1 && (await service.calls("Control.Interrupt")).length === 1);
}

function checked(fields: Record<string, boolean>) {
  const failed = Object.keys(fields).filter(name => !fields[name]);
  if (failed.length) console.error("Workspace mismatch", ...failed);
  return !failed.length;
}

function native(win: InstalledWindow, title: string) {
  return windows().some(w => w.app_id === app && String(w.id) === win.id && w.title === title + " · Vada");
}

async function position(pane: Locator, value?: number) {
  return pane.locator(".reader:visible").evaluate(async (el, top) => {
    if (top !== undefined) el.scrollTop = top;
    await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)));
    return el.scrollTop;
  }, value);
}

async function single(win: InstalledWindow, original: string, fieldId: string) {
  const p = win.page;
  return checked({
    sourceTitle: native(win, "Revised"),
    sourceIdentity: await identity(p) === original,
    sourceTabs: await p.getByRole("tab").count() === 2,
    sourceField: await atlasFieldId(p, false) === fieldId,
    sourcePin: !await p.locator("[data-pinned]").count(),
    sourceDraft: await box(panes(p)).inputValue() === "Original",
    sourceReading: await position(panes(p)) === 240,
  });
}

async function sample(c: Capture, win: InstalledWindow, color: string) {
  await c.compositor.background(color);
  const page = win.page;
  await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
  const { bounds, png } = await c.compositor.observe(win);
  return page.evaluate(async ({ bounds, bytes }) => {
    const bitmap = await createImageBitmap(new Blob([Uint8Array.from(atob(bytes), c => c.charCodeAt(0))]));
    const ctx = new OffscreenCanvas(bitmap.width, bitmap.height).getContext("2d")!;
    ctx.drawImage(bitmap, 0, 0);
    return Array.from(document.querySelectorAll(".dt-view:not([hidden]) .desktop-panel"), el => {
      const rect = el.getBoundingClientRect();
      return ctx.getImageData(bounds.x + rect.left + 3, bounds.y + rect.top + 3, 1, 1).data[0];
    });
  }, { bounds, bytes: Buffer.from(png).toString("base64") });
}

async function identity(p: Page) {
  const tab = await p.locator("[data-tab]:has([aria-selected=true])").getAttribute("data-tab");
  const ids = await p.locator(".dt-view:not([hidden]) [data-pane]").evaluateAll(nodes => nodes.map(n => n.getAttribute("data-pane")));
  if (!tab || ids.some(id => !id) || new Set(ids).size !== ids.length) throw Error("Invalid identities");
  return JSON.stringify([tab, ...ids]);
}

async function intact(win: InstalledWindow, pair: string) {
  const page = win.page;
  const both = panes(page);
  await both.last().getByText("Entry 47", { exact: true }).waitFor();
  await both.first().getByText("Entry 47", { exact: true }).waitFor();
  return checked({
    title: native(win, "Review"),
    identity: await identity(page) === pair,
    tabs: await page.getByRole("tab").count() === 1,
    accent: await page.locator("[data-pinned]").evaluate(el => getComputedStyle(el).outlineColor === "rgb(100, 220, 182)"),
    panes: await both.count() === 2,
    divider: await both.getByLabel("Pane divider").inputValue() === "43",
    desktop: await both.first().getByLabel("Pane background").inputValue() === "desktop",
    solid: await both.last().getByLabel("Pane background").inputValue() === "solid",
    opacity: await both.first().getByLabel("Background opacity").inputValue() === "0",
    leftDraft: await box(both.first()).inputValue() === "Left",
    rightDraft: await box(both.last()).inputValue() === "Right",
    leftReading: await position(both.first()) === 120,
    rightReading: await position(both.last()) === 360,
  });
}
export default { assertions, run } satisfies Scenario;
