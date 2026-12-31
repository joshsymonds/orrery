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

export const panes: Scenario = {
  assertions: ["Pinned niri and matched rule", "Live conversation", "Background choices", "windowed", "fullscreen"],
  async run(c) {
    await c.service.seed([{ kind: "session", id: "sample", archiveId: "sample", key: "session:sample",
      archiveKind: "headless", label: "Sample", project: "/study", host: "local", state: "idle", summary: "",
      question: "", questionHash: "", tool: "", changed: 1, seen: 1, archived: false, putOff: false, unseen: false }]);
    const win = await c.installed.launch("panes");
    verifyTarget(c, win);
    await win.page.getByRole("tab", {name:/Field · /, selected:true}).waitFor();
    await win.page.locator(".fp-viewport:visible .fp-name").waitFor();
    const page = win.page;
    await page.getByRole("button", { name: "New tab", exact: true }).click();
    await page.getByRole("tab", { name: /Inbox/, selected:true }).waitFor();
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
    await movingSurface(async move => {
      await checkMode(c, win, "windowed", move);
      ipc("action", "fullscreen-window", "--id", win.id);
      await page.waitForFunction(() => innerHeight === screen.height && innerWidth === screen.width);
      await checkMode(c, win, "fullscreen", move);
      ipc("action", "fullscreen-window", "--id", win.id);
    });
  },
};
