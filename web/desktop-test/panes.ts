import { isDeepStrictEqual } from "node:util";
import { once } from "node:events";
import { createInterface } from "node:readline";
import { execFileSync, spawn } from "node:child_process";
import { randomUUID } from "node:crypto";
import { existsSync, readFileSync, writeFileSync } from "node:fs";
import { resolve } from "node:path";

import type { Page } from "playwright-core";
import { appId } from "../src/desktop/contracts";
import type { Capture, InstalledWindow, Scenario } from "./api";
import { ipc, until, windows } from "./compositor";

const revision = "9655ace6bffda46529b857782f2570c598de039f";
const visible = ".desktop-surface:visible";
const background = '[aria-label="Pane background"]';
const opacity = '[aria-label="Background opacity"]';

function verifyTarget(c: Capture, win: InstalledWindow) {
  const rule = readFileSync("web/desktop-test/niri.kdl", "utf8");
  const matched = windows().find(w => String(w.id) === win.id);
  const version = execFileSync(process.env.NIRI_BIN!, ["-V"], { encoding: "utf8" });
  c.assert("Pinned niri and matched rule", process.env.NIRI_REV === revision &&
    version.includes(revision.slice(0, 7)) && matched?.app_id === appId &&
    !!process.env.NIRI_SOCKET?.startsWith(process.env.XDG_RUNTIME_DIR + "/") &&
    /window-rule\s*\{[^}]*match app-id=r#"\^io\\\.github\\\.joshsymonds\\\.Vada\$"#[^}]*clip-fullscreen-backdrop-to-window true/.test(rule));
  console.log("Matched", appId, "clip-fullscreen-backdrop-to-window true");
  c.trace("match", { matched: matched?.app_id === appId });
}

async function paint(page: Page) {
  await page.evaluate(async () => {
    await document.fonts.ready;
    await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)));
  });
}

type Move = (band: 0 | 1 | 2) => Promise<void>;

async function movingSurface(check: (move: Move) => Promise<void>) {
  const { width, height } = JSON.parse(ipc("outputs")).winit.logical;
  const layer = spawn("python3", ["web/desktop-test/backdrop.py", String(width), String(height)],
    { stdio: ["pipe", "pipe", "inherit"] });
  const closed = once(layer, "close");
  const lines = createInterface({ input: layer.stdout })[Symbol.asyncIterator]();
  try {
    await check(async band => {
      layer.stdin.write(String(band) + "\n");
      if ((await lines.next()).value !== String(band)) throw Error("Background movement failed");
    });
  } finally {
    layer.stdin.end();
    if ((await closed)[0] !== 0) throw Error("Background layer failed");
  }
}

async function observe(c: Capture, win: InstalledWindow) {
  const target = windows().find(w => String(w.id) === win.id && w.app_id === appId);
  if (!target) throw Error("Missing compositor window");
  if (target.layout.tile_pos_in_workspace_view) return c.compositor.observe(win);
  // Fullscreen windows have no workspace tile position on pinned niri.
  const [width, height] = target.layout.window_size;
  const { logical } = JSON.parse(ipc("outputs")).winit;
  if (!target.is_focused || width !== logical.width || height !== logical.height) throw Error("Unexpected bounds");
  const file = resolve(process.env.XDG_RUNTIME_DIR!, randomUUID() + ".png");
  ipc("action", "screenshot-screen", "--path", file, "--show-pointer=false");
  const png = await until(() => {
    if (!existsSync(file)) return;
    const data = readFileSync(file);
    if (data.subarray(-8, -4).toString() === "IEND") return data;
  });
  return { bounds: { x: 0, y: 0, width, height }, png };
}

async function sample(c: Capture, win: InstalledWindow, move: Move, band: 0 | 1) {
  const page = win.page;
  if (await page.locator(".dt-workspace > [role=alert]").count()) throw Error("Workspace warning");
  await move(band);
  await paint(page);
  const { bounds, png } = await observe(c, win);
  const box = await page.locator(visible).locator(background).boundingBox();
  if (!box) throw Error("Missing foreground control");
  const reader = await page.locator(".reader:visible").boundingBox();
  if (!reader) throw Error("Missing visible reader");
  // Decode only the compositor output. Sample an empty strip directly to the
  // inside the reader, below the opaque header, and the interior including its rendered text.
  return page.evaluate(async ({ bounds, box, reader, bytes }) => {
    const bitmap = await createImageBitmap(new Blob([Uint8Array.from(atob(bytes), c => c.charCodeAt(0))]));
    const ctx = new OffscreenCanvas(bitmap.width, bitmap.height).getContext("2d")!;
    ctx.drawImage(bitmap, 0, 0);
    const x = Math.round(bounds.x + box.x);
    const y = Math.round(bounds.y + box.y);
    if (box.x < 20 || x + box.width > bitmap.width || y + box.height > bitmap.height) throw Error("Invalid sample");
    const foreground = Array.from(ctx.getImageData(x + 4, y + 4, Math.floor(box.width - 8), Math.floor(box.height - 8)).data);
    const backdrop = Array.from(ctx.getImageData(Math.round(bounds.x + reader.x) + 4, Math.round(bounds.y + reader.y + reader.height / 2), 1, 1).data);
    return { bounds, foreground, backdrop, output: [bitmap.width, bitmap.height] };
  }, { box, bounds, reader, bytes: Buffer.from(png).toString("base64") });
}

async function checkMode(c: Capture, win: InstalledWindow, mode: "windowed" | "fullscreen", move: Move) {
  const page = win.page;
  const pane = page.locator(visible);
  const results = [];
  await page.getByRole("button",{name:"Window menu"}).click();
  await page.getByRole("button",{name:"Background",exact:true}).click();
  for (const setting of [0, 50, 100, "solid"] as const) {
    await pane.locator(background).selectOption(setting === "solid" ? "solid" : "desktop");
    if (setting !== "solid") await pane.locator(opacity).fill(String(setting));
    await page.waitForFunction(expected => {
      const tint = document.querySelector(".dt-view:not([hidden]) .desktop-tint");
      return tint && Number(getComputedStyle(tint).opacity) === expected;
    }, setting === "solid" ? 1 : setting / 100);
    const a = await sample(c, win, move, 0);
    const b = await sample(c, win, move, 1);
    const full = a.bounds.width === a.output[0] && a.bounds.height === a.output[1];
    const fixed = JSON.stringify(a.bounds) === JSON.stringify(b.bounds);
    const sharp = a.foreground.every((v, i) => v === b.foreground[i]) && new Set(a.foreground).size > 8;
    const delta = a.backdrop[0] - b.backdrop[0];
    const expected = setting === "solid" ? 0 : (1 - setting / 100) * (0xed - 0x12);
    results.push({ setting, bounds: a.bounds, fixed, full, sharp, pixels: [a.backdrop, b.backdrop], delta, expected });
  }
  await page.getByRole("button",{name:"Dismiss background"}).click();
  writeFileSync(resolve(process.env.ARTIFACTS!, mode + ".json"), JSON.stringify({ revision, appId,
    clipFullscreenBackdropToWindow: true, live: "conversation", results }));
  c.trace("comparison", { count: results.length, matched: results.every(r => r.sharp) });
  console.log(mode, JSON.stringify(results));
  c.assert(mode, String(results[2].pixels) === String(results[3].pixels) && results.every(r => r.fixed && r.sharp && r.full === (mode === "fullscreen") &&
    Math.abs(r.delta - r.expected) <= 2 && (r.expected !== 0 || String(r.pixels[0]) === String(r.pixels[1]))));
}

const field = (page: Page) => page.getByRole("tab", {name:/^Field · /});
const marker = (page: Page) => page.locator(".fp-viewport:visible .fp-name > span");
const button = (page: Page, name: string) => page.getByRole("button", {name, exact:true});

async function checkBackground(page: Page, color: string, alpha: number, source = "desktop") {
  await page.waitForFunction(({color, alpha, source}) => {
    const surface = document.querySelector(".dt-view:not([hidden]) .desktop-surface");
    const tint = surface?.querySelector(".desktop-tint");
    return surface?.getAttribute("data-source") === source && tint &&
      getComputedStyle(tint).backgroundColor === color && Number(getComputedStyle(tint).opacity) === alpha;
  }, {color, alpha, source});
}

const owner = "a".repeat(64);

async function pan(page: Page, dx: number) {
  const rect = await page.locator(".fp-viewport:visible").boundingBox();
  if (!rect) throw Error("Missing Field viewport");
  const x = rect.x + 135, y = rect.y + rect.height/2;
  await page.mouse.move(x,y);
  await page.mouse.down();
  await page.mouse.move(x+dx,y,{steps:4});
  await page.mouse.up();
  await button(page,"Recenter Field").waitFor();
}

async function checkLocation(page: Page, dir: string, dx: number) {
  await page.locator('.dt-view:not([hidden]) [aria-label="Active checkout"] option:checked')
    .filter({hasText:dir}).waitFor({state:"attached"});
  await marker(page).waitFor();
  await page.waitForFunction(dx => {
    const world = document.querySelector<HTMLElement>(".dt-view:not([hidden]) .fp-world");
    const point = world?.querySelector<HTMLElement>(".fp-point");
    return world && point?.style.left === "60px" && point.style.top === "60px" &&
      new DOMMatrix(getComputedStyle(world).transform).m41 - world.parentElement!.clientWidth/2 === dx;
  },dx);
  if (await page.getByRole("tab").count() !== 1) throw Error("Extra tab in Field window");
}

async function prepareField(page: Page) {
  await marker(page).waitFor();
  // A saved square from the former Field, shared by both checkouts.
  await page.evaluate(owner => {
    const scope = JSON.stringify([owner,window.vadaDesktop!.scope.profile]);
    localStorage.setItem("vada.field.home."+JSON.stringify([scope,"sample"]),
      JSON.stringify({host:"local",dir:"/study",repositoryId:"study",square:{x:60,y:60}}));
  },owner);
  await page.reload();
  // Simulate losing Chromium's pending preference writes on abrupt restart.
  // Leave placements, drafts, the native store and the move itself untouched.
  await page.evaluate(() => {
    const write = Storage.prototype.setItem;
    Storage.prototype.setItem = function(key, value) {
      if (this === localStorage && (key.startsWith("vada.desktop.background") ||
          key.startsWith('["vada.desktop.field",') || key.startsWith('["vada.field.camera",'))) return;
      write.call(this,key,value);
    };
  });
  await page.getByRole("tab", {name:/^Field · /, selected:true}).waitFor();
  await page.locator(".fp-project:visible").click();
  await page.locator('.fp-panel[data-menu="projects"] .fp-row').filter({hasText:/study/i}).click();
  await page.getByRole("tab", {name:/^Field · .*study/i, selected:true}).waitFor();
  await marker(page).waitFor();
  await button(page, "Background").click();
  const pane = page.locator(visible);
  await pane.locator(background).selectOption("desktop");
  await pane.locator(opacity).fill("50");
  const hex = pane.getByLabel("Tint hex");
  await hex.fill("#243148");
  await checkBackground(page, "rgb(36, 49, 72)", 0.5);
  await button(page, "Set as default for new tabs").click();
  await pane.getByText("Saved for new tabs").waitFor();
  await hex.fill("#583044");
  await button(page, "Dismiss background").click();
  await pan(page,-52);
  await button(page, "New tab").click();
  await field(page).nth(1).waitFor();
  await checkBackground(page, "rgb(36, 49, 72)", 0.5);
  const checkout = page.locator(".dt-view:not([hidden])").getByLabel("Active checkout",{exact:true});
  await checkout.selectOption("1");
  await checkout.locator("option:checked").filter({hasText:"/other"}).waitFor({state:"attached"});
  await pan(page,64);
  const id = await page.locator(".dt-tab:has([aria-selected=true])").getAttribute("data-tab");
  await page.getByRole("tab", {selected:true}).click({button:"right"});
  const [destination] = await Promise.all([page.context().waitForEvent("page"),button(page,"Move to new window").click()]);
  await destination.locator(`[data-tab="${id}"] [aria-selected=true]`).waitFor();
  await checkLocation(destination,"/other",64);
  await field(page).nth(1).waitFor({state:"detached"});
  await checkBackground(page, "rgb(88, 48, 68)", 0.5);
  await checkLocation(page,"/study",-52);
  return id;
}

// Measure the interior, ignoring the pane border and toolbar. The median
// rejects grid lines, glyphs and other sparse foreground pixels.
async function interior(c: Capture, win: InstalledWindow, move: Move, name: string, band: 0 | 1 | 2) {
  const page = win.page;
  if (await page.locator(".dt-workspace > [role=alert]").count()) throw Error("Workspace warning");
  await page.mouse.move(1, 1);
  await page.locator(".desktop-options:visible, .dt-popup:visible, .dt-undo:visible, .list:visible").first().waitFor({state:"hidden"});
  await move(band);
  await paint(page);
  const area = await page.locator(".fp-viewport:visible, .reader:visible").boundingBox();
  const label = await page.locator(".fp-viewport:visible .fp-name > span, .reader:visible .t > .body:has-text('Synthetic conversation')").boundingBox();
  if (!area || !label || area.height < 80 || area.width < 120) throw Error("Missing visible content");
  const {bounds, png} = await observe(c, win);
  writeFileSync(resolve(process.env.ARTIFACTS!, name + ".png"), png);
  const stats = await page.evaluate(async ({area, label, bounds, bytes}) => {
    const bitmap = await createImageBitmap(new Blob([Uint8Array.from(atob(bytes), c => c.charCodeAt(0))]));
    const ctx = new OffscreenCanvas(bitmap.width, bitmap.height).getContext("2d")!;
    ctx.drawImage(bitmap, 0, 0);
    const crop = (rect: typeof area, inset: number) => ctx.getImageData(
      Math.round(bounds.x + rect.x + rect.width * inset), Math.round(bounds.y + rect.y + rect.height * inset),
      Math.floor(rect.width * (1 - 2 * inset)), Math.floor(rect.height * (1 - 2 * inset)));
    const {data, width} = crop(area, 0.2);
    const red: number[] = [], contrast: number[] = [];
    for (let i = 0; i < data.length; i += 4) {
      red.push(data[i]);
      if ((i / 4) % width >= 4) contrast.push(Math.abs(data[i] - data[i - 16]));
    }
    const median = (values: number[]) => values.sort((a,b) => a-b)[Math.floor(values.length / 2)];
    // Count sharp one-pixel transitions in the actual text, even on glass.
    const glyphs = crop(label, 0);
    let edges = 0;
    for (let i = 4; i < glyphs.data.length; i += 4) {
      if ((i / 4) % glyphs.width && Math.abs(glyphs.data[i] - glyphs.data[i-4]) > 65) edges++;
    }
    return {red:median(red), contrast:median(contrast), edges};
  }, {area, label, bounds, bytes:Buffer.from(png).toString("base64")});
  console.log(name, stats);
  return stats;
}

function frost(enabled: boolean) {
  const path = resolve(process.env.XDG_RUNTIME_DIR!, "panes.kdl");
  const base = readFileSync("web/desktop-test/niri.kdl", "utf8");
  writeFileSync(path, enabled ? base.replace("window-rule {", "window-rule {\n    background-effect { blur true; }") +
    "\nblur { noise 0; saturation 1; }\n" : base);
  ipc("action", "load-config-file", "--path", path);
}

async function readerLayout(page: Page) {
  if (!await page.evaluate(() => innerWidth === 720 && innerHeight === 480)) throw Error("Unexpected reader viewport");
  await page.locator(".reader:visible").getByText("Synthetic conversation").first().waitFor();
  await checkBackground(page, "rgb(36, 49, 72)", 0.5);
  await paint(page);
  return page.locator(visible).evaluate(pane =>
    [".dt-head", ".dt-name", ".reader", ".t > .body", ".dock-input", ".dock-input textarea"].map(selector => {
      const node = selector === ".t > .body" ?
        [...pane.querySelectorAll(selector)].find(el => el.textContent?.includes("Synthetic conversation"))! :
        pane.querySelector(selector)!;
      const {font, color, padding, margin, lineHeight} = getComputedStyle(node);
      const {x, y, width, height} = node.getBoundingClientRect();
      return {selector, font, color, padding, margin, lineHeight, box:[x, y, width, height]};
    }));
}

async function compare(c: Capture, win: InstalledWindow, move: Move) {
  const page = win.page;
  const capture = (name: string, band: 0 | 1 | 2) => interior(c, win, move, name, band);
  await page.emulateMedia({reducedMotion:"reduce"});
  const before = await readerLayout(page);
  const rawReader = await capture("reader-stripes", 2);
  frost(true);
  const reader = await capture("reader-before", 2);
  await field(page).click();
  await field(page).and(page.getByRole("tab",{selected:true})).waitFor();
  await button(page,"Open Field").or(marker(page)).first().waitFor();
  if (await button(page,"Open Field").isVisible()) await button(page,"Open Field").click();
  await marker(page).waitFor();
  await checkBackground(page, "rgb(88, 48, 68)", 0.5);
  const glass = await capture("field-frost", 2);
  frost(false);
  const raw = await capture("field-stripes", 2);
  const red = await capture("field-red", 0);
  const blue = await capture("field-blue", 1);
  await button(page, "Background").click();
  const pane = page.locator(visible);
  await pane.locator(background).selectOption("solid");
  await checkBackground(page, "rgb(88, 48, 68)", 1, "solid");
  await button(page, "Dismiss background").click();
  const solid = await capture("field-solid", 0);
  const moved = await capture("field-solid-moved", 1);
  c.assert("Field interior", Math.abs(red.red - (237+88)/2) <= 2 && Math.abs(blue.red - (18+88)/2) <= 2 &&
    solid.red === 88 && moved.red === solid.red && solid.edges > 10 && moved.edges === solid.edges);
  await button(page, "Background").click();
  await button(page, "Use default").click();
  await checkBackground(page, "rgb(36, 49, 72)", 0.5);
  await button(page, "Dismiss background").click();
  frost(true);
  const matched = await capture("field-default", 2);
  c.assert("Frost", [rawReader, raw].every(s => Math.abs(s.contrast - 109.5) <= 3) &&
    [reader, glass, matched].every(s => s.contrast < 10 && s.edges > 10) &&
    Math.abs(reader.red - matched.red) <= 3 && Math.abs(glass.red - (127.5+88)/2) <= 5);
  // Reopen with a different Field tint so copying its appearance would be visible.
  await button(page, "Background").click();
  await pane.getByLabel("Tint hex").fill("#583044");
  await button(page, "Dismiss background").click();
  await checkBackground(page, "rgb(88, 48, 68)", 0.5);
  await marker(page).click();
  const after = await readerLayout(page);
  const reopened = await capture("reader-after", 2);
  c.assert("Matched reader", JSON.stringify(before) === JSON.stringify(after) &&
    JSON.stringify(reader) === JSON.stringify(reopened) && await page.getByRole("tab").count() === 2);
  checkReference(c, after, rawReader, reopened);
  frost(false);
  await page.emulateMedia({reducedMotion:"no-preference"});
}

async function seedSample(c: Capture) {
  await c.service.seed([{ kind: "session", repositoryId:"study", id: "sample", archiveId: "sample", key: "session:sample",
    archiveKind: "headless", label: "Sample", project: "/study", host: "local", state: "idle", summary: "",
    question: "", questionHash: "", tool: "", changed: 1, seen: 1, archived: false, putOff: false, unseen: false }]);
}

async function openSample(c: Capture, page: Page) {
  const sample = page.locator('.list:visible [data-key="session:sample"] .title');
  await sample.waitFor();
  await Promise.all([
    page.waitForRequest(request => request.url().endsWith("/WatchConversation")),
    sample.click(),
  ]);
  await page.locator(visible).locator(".dock-input textarea:enabled").waitFor();
  await c.service.stream("sample", "Synthetic conversation");
  const reader = page.locator(visible).locator(".reader");
  await reader.getByText("Synthetic conversation").first().waitFor();
  c.assert("Live conversation", await reader.isVisible());
  const choices = await page.locator(visible).locator(background).locator("option").allTextContents();
  c.assert("Background choices", choices.join() === "Solid,Desktop");
}

type Interior = Awaited<ReturnType<typeof interior>>;

function checkReference(c: Capture, layout: Awaited<ReturnType<typeof readerLayout>>, raw: Interior, glass: Interior) {
  const measurement = JSON.stringify({layout, raw, glass});
  writeFileSync(resolve(process.env.ARTIFACTS!, "reader.json"), measurement);
  console.log("Reader", measurement);
  // Measured on inboxBase. Keep these independent of the live Candidate styles.
  const body = {font:"18px / 26px Inter, system-ui, sans-serif", color:"rgb(250, 248, 239)",
    margin:"0px", lineHeight:"26px"};
  const expected = [
    {...body, selector:".dt-head", padding:"0px", box:[0, 98.140625, 720, 69.375]},
    {selector:".dt-name", font:'900 18px / 25.2px "DM Sans", Inter, system-ui, sans-serif',
      color:"rgb(251, 140, 170)", padding:"0px 38px 0px 0px", margin:"0px", lineHeight:"25.2px",
      box:[12, 106.140625, 696, 25.1875]},
    {...body, selector:".reader", padding:"20px 21.6px", box:[0, 175.515625, 720, 130.484375]},
    {...body, selector:".t > .body", padding:"0px 0px 12px", box:[21.59375, 195.515625, 676.8125, 60]},
    {...body, selector:".dock-input", padding:"9px 12px", box:[21.59375, 324, 676.8125, 70]},
    {...body, selector:".dock-input textarea", padding:"12px 0px", box:[34.59375, 334, 610.8125, 50]},
  ];
  c.assert("Inbox reference", isDeepStrictEqual(layout, expected) &&
    isDeepStrictEqual(raw, {red:136, contrast:109, edges:10490}) &&
    isDeepStrictEqual(glass, {red:81, contrast:0, edges:753}));
}

// Run this same probe and backdrop.py against the pre-Field Inbox checkout.
const inboxBase = "130480accc3dd44cf3a0726a65d7e8ad2691ab55";
const baseline: Scenario = {
  assertions: ["Pinned niri and matched rule", "Live conversation", "Background choices", "Inbox reference", "Inbox reader"],
  async run(c) {
    await seedSample(c);
    const win = await c.installed.launch("panes");
    verifyTarget(c, win);
    const page = win.page;
    await button(page, "New tab").click();
    await page.getByRole("tab", {name:/Inbox/, selected:true}).waitFor();
    await openSample(c, page);
    await button(page, "Window menu").click();
    await button(page, "Background").click();
    const pane = page.locator(visible);
    await pane.locator(background).selectOption("desktop");
    await pane.locator(opacity).fill("50");
    await pane.getByLabel("Tint hex").fill("#243148");
    await button(page, "Dismiss background").click();
    await pane.locator(".dock-input textarea").focus();
    await page.emulateMedia({reducedMotion:"reduce"});
    await movingSurface(async move => {
      const layout = await readerLayout(page);
      const raw = await interior(c, win, move, "reader-stripes", 2);
      frost(true);
      const glass = await interior(c, win, move, "reader-inbox", 2);
      checkReference(c, layout, raw, glass);
      c.assert("Inbox reader", raw.contrast > 100 && glass.contrast < 10 && glass.edges > 10);
    });
  },
};

export const panes: Scenario = process.env.REVISION === inboxBase ? baseline : {
  assertions: ["Pinned niri and matched rule", "Field restored", "Independent locations", "Live conversation", "Background choices", "Field interior", "Frost", "Matched reader", "Inbox reference", "windowed", "fullscreen"],
  async run(c) {
    await c.service.discovery(owner,["/study","/other"].map(dir => ({dir,repositoryId:"study"})));
    await seedSample(c);
    const initial = await c.installed.launch("panes");
    verifyTarget(c, initial);
    const moved = await prepareField(initial.page);
    const restored = await c.installed.restart();
    for (const w of restored) await marker(w.page).waitFor();
    const [a,b] = restored;
    const [win,other] = await a.page.locator(`[data-tab="${moved}"]`).count() ? [b,a] : [a,b];
    await checkLocation(win.page,"/study",-52);
    await checkLocation(other.page,"/other",64);
    await checkBackground(other.page,"rgb(36, 49, 72)",0.5);
    c.assert("Independent locations",restored.length === 2 && !!await other.page.locator(`[data-tab="${moved}"]`).count());
    await other.close();
    await win.activate();
    await button(win.page,"Recenter Field").click();
    const page = win.page;
    await page.getByRole("tab", {name:/^Field · .*study/i, selected:true}).waitFor();
    await marker(page).waitFor();
    if (await page.locator(".dt-workspace > [role=alert]").count()) throw Error("Workspace warning after restart");
    await checkBackground(page, "rgb(88, 48, 68)", 0.5);
    c.assert("Field restored", await page.getByRole("tab").count() === 1);
    await button(page, "Conversations").click();
    await openSample(c, page);
    await movingSurface(async move => {
      await compare(c, win, move);
      await checkMode(c, win, "windowed", move);
      ipc("action", "fullscreen-window", "--id", win.id);
      await page.waitForFunction(() => innerHeight === screen.height && innerWidth === screen.width);
      await checkMode(c, win, "fullscreen", move);
      ipc("action", "fullscreen-window", "--id", win.id);
    });
  },
};
