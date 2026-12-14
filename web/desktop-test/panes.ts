import { once } from "node:events";
import { createInterface } from "node:readline";
import { execFileSync, spawn } from "node:child_process";
import { readFileSync, writeFileSync } from "node:fs";
import { resolve } from "node:path";

import { chromium, type Page } from "playwright-core";
import { appId } from "../src/desktop/contracts";
import type { Capture, InstalledWindow, Scenario } from "./api";

const revision = "9655ace6bffda46529b857782f2570c598de039f";
const visible = ".desktop-surface:visible";
const background = '[aria-label="Pane background"]';
const opacity = '[aria-label="Background opacity"]';
const divider = '[aria-label="Pane divider"]';

function ipc(...args: string[]) {
  return JSON.parse(execFileSync(process.env.NIRI_BIN!, ["msg", "--json", ...args], { encoding: "utf8" }));
}

function verifyTarget(c: Capture, win: InstalledWindow) {
  const rule = readFileSync("web/desktop-test/niri.kdl", "utf8");
  const matched = ipc("windows").find((w: { id: number }) => String(w.id) === win.id);
  const version = execFileSync(process.env.NIRI_BIN!, ["-V"], { encoding: "utf8" });
  c.assert("Pinned niri and matched rule", process.env.NIRI_REV === revision &&
    version.includes(revision.slice(0, 7)) && matched?.app_id === appId &&
    !!process.env.NIRI_SOCKET?.startsWith(process.env.XDG_RUNTIME_DIR + "/") &&
    /window-rule\s*\{[^}]*match app-id=r#"\^io\\\.github\\\.joshsymonds\\\.Orrery\$"#[^}]*clip-fullscreen-backdrop-to-window true/.test(rule));
  c.trace("matched rule", { revision, appId: matched.app_id, clipFullscreenBackdropToWindow: true });
}

async function paint(page: Page) {
  await page.evaluate(async () => {
    await document.fonts.ready;
    await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)));
  });
}

type Move = (band: 0 | 1) => Promise<void>;

async function movingSurface(check: (move: Move) => Promise<void>) {
  const { width, height } = ipc("outputs").winit.logical;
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

async function sample(c: Capture, win: InstalledWindow, move: Move, band: 0 | 1) {
  const page = win.page;
  await move(band);
  await paint(page);
  const { bounds, png } = await c.compositor.observe(win);
  const box = await page.locator(visible).locator(background).boundingBox();
  if (!box) throw Error("Missing foreground control");
  // Decode only the compositor output. Sample an empty strip directly to the
  // left of the control and the interior including its rendered text.
  return page.evaluate(async ({ bounds, box, bytes }) => {
    const bitmap = await createImageBitmap(new Blob([Uint8Array.from(atob(bytes), c => c.charCodeAt(0))]));
    const ctx = new OffscreenCanvas(bitmap.width, bitmap.height).getContext("2d")!;
    ctx.drawImage(bitmap, 0, 0);
    const x = Math.round(bounds.x + box.x);
    const y = Math.round(bounds.y + box.y);
    if (box.x < 20 || x + box.width > bitmap.width || y + box.height > bitmap.height) throw Error("Invalid sample");
    const foreground = Array.from(ctx.getImageData(x + 4, y + 4, Math.floor(box.width - 8), Math.floor(box.height - 8)).data);
    const backdrop = Array.from(ctx.getImageData(x - 16, y + 8, 1, 1).data);
    return { bounds, foreground, backdrop, output: [bitmap.width, bitmap.height] };
  }, { box, bounds, bytes: Buffer.from(png).toString("base64") });
}

async function checkMode(c: Capture, win: InstalledWindow, mode: "windowed" | "fullscreen", move: Move) {
  const page = win.page;
  const pane = page.locator(visible);
  const results = [];
  for (const setting of [0, 50, 100, "solid"] as const) {
    await pane.locator(background).selectOption(setting === "solid" ? "solid" : "desktop");
    if (setting !== "solid") await pane.locator(opacity).fill(String(setting));
    await pane.locator(`.desktop-tint[style*="opacity: ${setting === "solid" ? 1 : setting / 100}"]`).waitFor();
    const a = await sample(c, win, move, 0);
    const b = await sample(c, win, move, 1);
    const full = a.bounds.width === a.output[0] && a.bounds.height === a.output[1];
    const fixed = JSON.stringify(a.bounds) === JSON.stringify(b.bounds);
    const sharp = a.foreground.every((v, i) => v === b.foreground[i]) && new Set(a.foreground).size > 8;
    const delta = a.backdrop[0] - b.backdrop[0];
    const expected = setting === "solid" ? 0 : (1 - setting / 100) * (0xed - 0x12);
    results.push({ setting, fixed, full, sharp, pixels: [a.backdrop, b.backdrop], delta, expected });
  }
  writeFileSync(resolve(process.env.ARTIFACTS!, mode + ".json"), JSON.stringify({ revision, appId,
    clipFullscreenBackdropToWindow: true, live: "conversation", results }));
  c.trace("comparison", { count: results.length, matched: results.every(r => r.sharp) });
  c.assert(mode, results.every(r => r.fixed && r.sharp && r.full === (mode === "fullscreen") &&
    Math.abs(r.delta - r.expected) <= 2 && (r.expected !== 0 || String(r.pixels[0]) === String(r.pixels[1]))));
}

async function adapter(win: InstalledWindow) {
  const body = execFileSync("esbuild", ["web/desktop-test/field-provider.tsx", "--bundle", "--format=esm",
    "--jsx=automatic", "--jsx-import-source=preact"], { maxBuffer: 32 * 1024 * 1024 });
  await win.page.route("**/main.js", route => route.fulfill({ body, contentType: "text/javascript" }));
  await win.page.reload();
  await win.page.locator(visible).first().waitFor();
}

const scenes = ["glass", "map", "mix", "solo", "field", "work"] as const;
async function compare(c: Capture, page: Page) {
  const browser = await chromium.launch({ executablePath: process.env.CHROMIUM });
  let tab = "";
  try {
    const study = await browser.newPage();
    // Load the committed study alone, with an entirely synthetic backdrop.
    await study.route("**/*", async route => {
      const url = new URL(route.request().url());
      if (url.origin !== "https://study.invalid" ||
          !/^\/(desktop|round11\/alchemy)\/[\w./-]+$/.test(url.pathname)) return route.abort();
      if (url.pathname.endsWith("wallpaper.jpg")) return route.fulfill({ contentType: "image/svg+xml",
        body: '<svg xmlns="http://www.w3.org/2000/svg" width="800" height="600"><rect fill="#342060" width="800" height="600"/><circle cx="400" cy="300" r="230" fill="#a34573"/></svg>' });
      const asset = "web/visual/wireframe" + url.pathname;
      const body = execFileSync("git", ["show", "HEAD:" + asset], { maxBuffer: 16 * 1024 * 1024 });
      return route.fulfill({ body, contentType: asset.endsWith(".js") ? "text/javascript" :
        asset.endsWith(".css") ? "text/css" : asset.endsWith(".html") ? "text/html" : "application/octet-stream" });
    });
    for (const scene of scenes) {
      await study.goto("https://study.invalid/desktop/index.html#" + scene);
      await study.waitForFunction(key => location.hash === "#" + key &&
        document.querySelector(".glass output")?.textContent, scene);
      const reference: { kind: string; hash: string; sources: string[]; alpha: number } = await study.evaluate(`(() => {
        const {p, timeline, conversation} = focused.active;
        const sources = p.kind === 'work' ? [timeline, conversation] : p.kind === 'field' ? [] : [conversation];
        return {kind:p.kind, hash:p.source, sources:sources.map(s => s.toLowerCase()), alpha:Number(document.querySelector('.glass input').value)/100};
      })()`);
      tab = await page.evaluate(r => Reflect.get(window, "openStudy")(r.hash, r.sources, r.alpha), reference);
      const panes = page.locator(visible);
      await page.locator(`.dt-tab[data-tab="${tab}"] [aria-selected="true"]`).waitFor();
      if (reference.kind === "work") await panes.locator("[data-design-sheets]").first().waitFor();
      if (reference.kind !== "field") await panes.locator(".reader").waitFor();
      if (reference.kind !== "field") await panes.locator(opacity).first().waitFor();
      await paint(page);
      const actual = await panes.evaluateAll(nodes => nodes.map(el => ({
        source: el.getAttribute("data-source"),
        alpha: Number(getComputedStyle(el.querySelector(".desktop-tint")!).opacity),
        exposed: el.getAttribute("data-exposed"),
        field: !!el.querySelector("[data-map]"),
      })));
      const match = reference.kind === "field" ? actual.length === 1 && actual[0].field :
        actual.length === reference.sources.length && actual.every((p, i) =>
          p.source === reference.sources[i] && p.alpha === reference.alpha && (p.source !== "field" || p.field));
      c.trace("comparison", { matched: match, count: actual.length });
      const dir = process.env.ARTIFACTS!;
      writeFileSync(resolve(dir, scene + "-study.png"), await study.screenshot());
      // Keep only synthetic pane content alongside the corresponding study.
      for (const [index, surface] of (await panes.all()).entries()) {
        writeFileSync(resolve(dir, scene + "-pane-" + index + ".png"), await surface.screenshot());
      }
      writeFileSync(resolve(dir, scene + "-adapter.json"), JSON.stringify({ scene, expected: reference.sources,
        alpha: reference.alpha, actual, coverage: "Adapter with test field, Reader and DesignSheets" }));
      c.assert(scene, match);
      if (scene === "solo") {
        const field = panes.locator(":scope > .desktop-field [data-map]");
        await field.click();
        c.assert("Exposed input", await field.getAttribute("data-hit") === "yes");
      }
    }
  } finally {
    await browser.close();
  }
  return tab;
}

async function exercisePair(c: Capture, win: InstalledWindow, tab: string) {
  const surfaces = win.page.locator(visible);
  const choices = ["desktop", "solid", "field"];
  const combinations = new Set<string>();
  for (const left of choices) for (const right of choices) {
    for (const [i, source] of [left, right].entries()) {
      await surfaces.nth(i).locator(background).selectOption(source);
      await surfaces.nth(i).locator(`:scope[data-source="${source}"] > .desktop-panel`).waitFor();
    }
    const pair = await surfaces.evaluateAll(nodes => nodes.map(n => n.getAttribute("data-source")));
    combinations.add(pair.join("/"));
  }
  c.assert("Nine combinations", combinations.size === 9);
  await surfaces.locator(divider).fill("43");
  const left = surfaces.first().locator(".desktop-content");
  await left.evaluate(node => { node.scrollTop = 60; });
  await paint(win.page);
  const offset = await left.evaluate(node => node.scrollTop);
  const handle = win.page.locator(`.dt-tab[data-tab="${tab}"] [role=tab]`);
  const name = await handle.getAttribute("aria-label");
  if (!name) throw Error("Tab has no accessible name");
  const [destination] = await Promise.all([
    win.page.context().waitForEvent("page"), c.installed.drag(win, null, name),
  ]);
  await destination.locator(`.dt-tab[data-tab="${tab}"]`).waitFor();
  const other = (await c.installed.windows()).find(w => w.page === destination);
  if (!other) throw Error("Pair destination missing");
  await adapter(other);
  const moved = other.page.locator(visible);
  await other.page.locator(`.dt-tab[data-tab="${tab}"] [role=tab]`).click();
  await moved.locator("[data-design-sheets]").first().waitFor();
  c.assert("Pair transfer", await moved.count() === 2 && await moved.locator(divider).inputValue() === "43" &&
    offset > 0 && await moved.first().locator(".desktop-content").evaluate(node => node.scrollTop) === offset &&
    await win.page.locator(`.dt-tab[data-tab="${tab}"]`).count() === 0);
  await moved.first().getByLabel("Close pane").click();
  await moved.locator("[data-design-sheets]").first().waitFor({ state: "hidden" });
  c.assert("Pane close", await moved.count() === 1 && await moved.locator(".reader").isVisible());
  const strip = other.page.locator(`.dt-tab[data-tab="${tab}"]`);
  await strip.getByLabel("Close tab").click();
  await strip.waitFor({ state: "detached" });
  c.assert("Tab close", await strip.count() === 0);
}

export const panes: Scenario = {
  assertions: ["Pinned niri and matched rule", "Live conversation", "Absent providers", "windowed", "fullscreen",
    ...scenes, "Exposed input", "Nine combinations", "Pair transfer", "Pane close", "Tab close"],
  async run(c) {
    await c.service.seed([{ kind: "session", id: "sample", archiveId: "sample", key: "session:sample",
      archiveKind: "session", label: "Sample", project: "study", host: "", state: "idle", summary: "",
      question: "", questionHash: "", tool: "", changed: 1, seen: 1, archived: false, putOff: false, unseen: false }]);
    const win = await c.installed.launch("panes");
    verifyTarget(c, win);
    const page = win.page;
    await page.locator("[data-row]:visible").filter({ hasText: "Sample" }).first().click();
    await c.service.stream("sample", "Synthetic conversation");
    const reader = page.locator(visible).locator(".reader");
    await reader.getByText("Synthetic conversation").first().waitFor();
    c.assert("Live conversation", await reader.isVisible());
    const choices = await page.locator(visible).locator(background).locator("option").allTextContents();
    c.assert("Absent providers", choices.join() === "Solid,Desktop");
    await movingSurface(async move => {
      await checkMode(c, win, "windowed", move);
      ipc("action", "fullscreen-window", "--id", win.id);
      await page.waitForFunction(() => innerHeight === screen.height && innerWidth === screen.width);
      await checkMode(c, win, "fullscreen", move);
      ipc("action", "fullscreen-window", "--id", win.id);
    });
    c.trace("coverage", { live: ["conversation", "Desktop", "Solid"], adapter: ["test field", "Reader", "DesignSheets"] });
    await adapter(win);
    await exercisePair(c, win, await compare(c, page));
  },
};
