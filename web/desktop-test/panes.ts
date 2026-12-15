import { once } from "node:events";
import { createInterface } from "node:readline";
import { execFileSync, spawn } from "node:child_process";
import { randomUUID } from "node:crypto";
import { existsSync, readFileSync, writeFileSync } from "node:fs";
import { resolve } from "node:path";

import { chromium, type Page } from "playwright-core";
import { appId } from "../src/desktop/contracts";
import type { Capture, InstalledWindow, Scenario } from "./api";
import { study as loadStudy } from "./study";
import { ipc, until, windows } from "./compositor";

const revision = "9655ace6bffda46529b857782f2570c598de039f";
const visible = ".desktop-surface:visible";
const background = '[aria-label="Pane background"]';
const opacity = '[aria-label="Background opacity"]';
const divider = '[aria-label="Pane divider"]';

function verifyTarget(c: Capture, win: InstalledWindow) {
  const rule = readFileSync("web/desktop-test/niri.kdl", "utf8");
  const matched = windows().find(w => String(w.id) === win.id);
  const version = execFileSync(process.env.NIRI_BIN!, ["-V"], { encoding: "utf8" });
  c.assert("Pinned niri and matched rule", process.env.NIRI_REV === revision &&
    version.includes(revision.slice(0, 7)) && matched?.app_id === appId &&
    !!process.env.NIRI_SOCKET?.startsWith(process.env.XDG_RUNTIME_DIR + "/") &&
    /window-rule\s*\{[^}]*match app-id=r#"\^io\\\.github\\\.joshsymonds\\\.Orrery\$"#[^}]*clip-fullscreen-backdrop-to-window true/.test(rule));
  console.log("Matched", appId, "clip-fullscreen-backdrop-to-window true");
  c.trace("match", { matched: matched?.app_id === appId });
}

async function paint(page: Page) {
  await page.evaluate(async () => {
    await document.fonts.ready;
    await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)));
  });
}

type Move = (band: 0 | 1) => Promise<void>;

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
  await move(band);
  await paint(page);
  const { bounds, png } = await observe(c, win);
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
    const backdrop = Array.from(ctx.getImageData(bounds.x + 4, y + 8, 1, 1).data);
    return { bounds, foreground, backdrop, output: [bitmap.width, bitmap.height] };
  }, { box, bounds, bytes: Buffer.from(png).toString("base64") });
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

async function adapter(win: InstalledWindow) {
  const body = execFileSync("esbuild", ["web/desktop-test/field-provider.tsx", "--bundle", "--format=esm",
    "--jsx=automatic", "--jsx-import-source=preact"], { maxBuffer: 32 * 1024 * 1024 });
  await win.page.route("**/main.js", route => route.fulfill({ body, contentType: "text/javascript" }));
  await win.page.reload();
  await win.page.waitForFunction(() => typeof Reflect.get(window, "openStudy") === "function");
  await win.page.locator(".dt-workspace").waitFor();
}

const scenes = ["glass", "map", "mix", "solo", "field", "work"] as const;
async function compare(c: Capture, page: Page) {
  const browser = await chromium.launch({ executablePath: process.env.CHROMIUM });
  let tab = "";
  try {
    for (const scene of scenes) {
      const study = await browser.newPage();
      const screenshot = await loadStudy(study, scene);
      await study.locator(`nav [data-scene="${scene}"][aria-pressed=true]`).waitFor();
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
      if (reference.kind !== "field") await panes.locator(opacity).first().waitFor({state:"attached"});
      await paint(page);
      const actual = await panes.evaluateAll(nodes => nodes.map(el => ({
        source: el.getAttribute("data-source"),
        alpha: Number(getComputedStyle(el.querySelector(".desktop-tint")!).opacity),
        exposed: el.getAttribute("data-exposed"),
        field: !!el.querySelector("[data-map]"),
      })));
      const match = reference.kind === "field" ? actual.length === 1 && actual[0].field &&
        await panes.locator(".desktop-content [data-map]").isVisible() && await panes.locator(background).count() === 0 :
        actual.length === reference.sources.length && actual.every((p, i) =>
          p.exposed === (scene === "solo" ? "conv" : null) &&
          p.source === reference.sources[i] && p.alpha === reference.alpha && (p.source !== "field" || p.field));
      c.trace("comparison", { matched: match, count: actual.length });
      const dir = process.env.ARTIFACTS!;
      writeFileSync(resolve(dir, scene + "-study.png"), screenshot);
      await study.close();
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
      const neighbor = surfaces.nth(1 - i);
      const before = await neighbor.getAttribute("data-source");
      await surfaces.nth(i).getByLabel("Pane settings").click();
      await surfaces.nth(i).locator(background).selectOption(source);
      await surfaces.nth(i).locator(`:scope[data-source="${source}"] > .desktop-panel`).waitFor();
      await surfaces.nth(i).getByLabel("Dismiss background").click();
      if (await neighbor.getAttribute("data-source") !== before) throw Error("Pane source changed its neighbor");
    }
    const pair = await surfaces.evaluateAll(nodes => nodes.map(n => {
      const source = n.getAttribute("data-source");
      const field = n.querySelector(".desktop-panel > .desktop-field [data-map]");
      if (!!field !== (source === "field")) throw Error("Unexpected field layer");
      return source;
    }));
    if (pair.join("/") !== left + "/" + right) throw Error("Unexpected pane combination");
    combinations.add(pair.join("/"));
  }
  console.log("Adapter pane sources", [...combinations].join(", "));
  c.assert("Nine combinations", combinations.size === 9);
  await surfaces.first().getByLabel("Pane settings").click();
  await surfaces.locator(divider).fill("43");
  await surfaces.first().getByLabel("Dismiss background").click();
  const left = surfaces.first().locator(".desktop-content");
  await left.evaluate(node => { node.scrollTop = 60; });
  await paint(win.page);
  const offset = await left.evaluate(node => node.scrollTop);
  if (offset <= 0) throw Error("Timeline did not scroll");
  await win.page.waitForFunction(({ tab, offset }) => Reflect.get(window, "pairSaved")(tab, offset), { tab, offset });
  const identities = await surfaces.evaluateAll(nodes => nodes.map(node => node.getAttribute("data-surface")));
  const handle = win.page.locator(`.dt-tab[data-tab="${tab}"] [role=tab]`);
  await handle.scrollIntoViewIfNeeded();
  const name = (await handle.getAttribute("aria-label"))?.trim().replace(/\s+/g, " ");
  if (!name) throw Error("Tab has no accessible name");
  const gesture = await handle.evaluateHandle(button => {
    const stripTab = button.closest(".dt-tab")!;
    const state = { pressed: false, started: false, left: false, ended: false };
    button.addEventListener("pointerdown", e => { state.pressed = e.isTrusted; }, { once: true });
    stripTab.addEventListener("dragstart", e => { state.started = state.pressed && e.isTrusted; }, { once: true });
    const leave = (e: DragEvent) => {
      if (state.started && !e.relatedTarget) state.left = true;
    };
    document.addEventListener("dragleave", leave);
    stripTab.addEventListener("dragend", e => {
      document.removeEventListener("dragleave", leave);
      state.ended = state.started && e.isTrusted;
    }, { once: true });
    const { x, y, width, height } = button.getBoundingClientRect();
    const hit = document.elementFromPoint(Math.round(x + width / 2), Math.round(y + height / 2));
    if (!hit || !button.contains(hit)) throw Error("Pair tab center is obscured");
    return { x, y, width, height, state };
  });
  let dragged = false;
  const [destination] = await Promise.all([
    win.page.context().waitForEvent("page"), c.installed.drag(win, null, tab),
  ]).finally(async () => {
    const result = await gesture.jsonValue();
    await gesture.dispose();
    console.log("Pair gesture", result);
    dragged = result.state.ended;
  });
  await destination.locator(`.dt-tab[data-tab="${tab}"] [aria-selected=true]`).waitFor();
  const other = (await c.installed.windows()).find(w => w.page === destination);
  if (!other || other.id === win.id) throw Error("Pair destination missing");
  await adapter(other);
  const moved = other.page.locator(visible);
  await other.activate();
  await moved.locator("[data-design-sheets]").first().waitFor();
  await moved.last().locator(".reader").waitFor();
  await paint(destination);
  const restored = await moved.first().locator(".desktop-content").evaluate(node => node.scrollTop);
  const split = await moved.locator(divider).inputValue();
  const received = await moved.evaluateAll(nodes => nodes.map(node => node.getAttribute("data-surface")));
  console.log("Transferred divider and scroll", split, offset, restored);
  c.assert("Pair transfer", dragged && await moved.count() === 2 && split === "43" && restored === offset &&
    identities.every((id, i) => id && id === received[i]) &&
    await win.page.locator(`.dt-tab[data-tab="${tab}"]`).count() === 0);
  await moved.first().getByLabel("Pane settings").click();
  await moved.first().getByLabel("Close pane").click();
  await moved.locator("[data-design-sheets]").first().waitFor({ state: "hidden" });
  c.assert("Pane close", await moved.count() === 1 && await moved.getAttribute("data-surface") === identities[1] &&
    await moved.locator(".reader").isVisible() && await moved.locator(divider).count() === 0);
  const strip = other.page.locator(`.dt-tab[data-tab="${tab}"]`);
  await strip.getByLabel("Close tab").click();
  await strip.waitFor({ state: "detached" });
  // The closed study is gone and its window now displays the implicit Inbox.
  await moved.locator(".list:visible").waitFor();
  c.assert("Tab close", await other.page.locator("[data-tab]").count() === 0 &&
    await moved.count() === 1 && !identities.includes(await moved.getAttribute("data-surface")) &&
    await moved.locator(".reader, [data-design-sheets]").count() === 0);
}

export const panes: Scenario = {
  assertions: ["Pinned niri and matched rule", "Live conversation", "Absent providers", "windowed", "fullscreen",
    ...scenes, "Exposed input", "Nine combinations", "Pair transfer", "Pane close", "Tab close"],
  async run(c) {
    await c.service.seed([{ kind: "session", id: "sample", archiveId: "sample", key: "session:sample",
      archiveKind: "headless", label: "Sample", project: "/study", host: "local", state: "idle", summary: "",
      question: "", questionHash: "", tool: "", changed: 1, seen: 1, archived: false, putOff: false, unseen: false }]);
    const win = await c.installed.launch("panes");
    verifyTarget(c, win);
    const page = win.page;
    await page.getByRole("button", { name: "New tab", exact: true }).click();
    await page.getByRole("tab", { name: /Inbox/, selected:true }).waitFor();
    const sample = page.locator('.list:visible [data-key="session:sample"] .title');
    await sample.waitFor();
    const magnum = await page.getByRole("button", { name: /Magnum|Field|Timeline|Work|Blueprint/i }).count();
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
    c.assert("Absent providers", magnum === 0 && choices.join() === "Solid,Desktop");
    await movingSurface(async move => {
      await checkMode(c, win, "windowed", move);
      ipc("action", "fullscreen-window", "--id", win.id);
      await page.waitForFunction(() => innerHeight === screen.height && innerWidth === screen.width);
      await checkMode(c, win, "fullscreen", move);
      ipc("action", "fullscreen-window", "--id", win.id);
    });

    console.log("Live conversation, Desktop and Solid. No production Magnum choices. Adapter uses test field, Reader and DesignSheets.");
    await adapter(win);
    await exercisePair(c, win, await compare(c, page));
  },
};
