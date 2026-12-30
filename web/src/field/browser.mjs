// From repository root with web dependencies linked:
// scripts/in-devenv -c 'node web/src/field/browser.mjs /path/to/chromium'
import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { readFileSync } from "node:fs";
import { chromium } from "playwright-core";

// Serve only the real component and an in-memory caller, in a disposable
// two-window origin. No API transport or existing profile is involved.
const script = execFileSync("esbuild", ["--bundle", "--sourcefile=field-browser.js"], {
  cwd: "web", encoding: "utf8",
  input: `
    import { render, h } from "preact";
    import { Field, placeSession } from "./src/field";
    const project = { id: "project", name: "Field project" };
    window.claim = (sessionId, square) => placeSession("owner", project.id, { projectId: project.id, sessionId }, square);
    window.events = [];
    const chats = ["a","b"].map(id => ({ id, sessionId:id, title:"Same", preview:id }));
    chats.push({ id:"d", director:true, sessionId:"director", title:"Director", preview:"Question" });
    window.show = (changes = {}) => render(h(Field, {
      scope:"owner", project, projects:[project], chats,
      onNew:square => events.push(square), onOpen:chat => events.push(chat.sessionId),
      ...changes,
    }), document.body);
    show();
  `,
});
const css = readFileSync(new URL("./field.css", import.meta.url), "utf8");
const browser = await chromium.launch({ executablePath: process.argv[2] });
const errors = [];
try {
  console.log("Chromium", browser.version());
  const context = await browser.newContext({ viewport: { width: 1000, height: 800 }, hasTouch: true });
  await context.route("**/*", route => route.fulfill({
    contentType: "text/html",
    body: `<!doctype html><meta name="viewport" content="width=device-width,initial-scale=1">
      <style>*{box-sizing:border-box}body{margin:0;height:100dvh}${css}</style><body></body>`,
  }));
  const pages = await Promise.all([context.newPage(), context.newPage()]);
  for (const page of pages) {
    page.on("pageerror", e => errors.push(e.message));
    page.setDefaultTimeout(5000);
    await page.addInitScript({ content: "addEventListener('DOMContentLoaded',()=>{" + script + "})" });
    await page.goto("https://field.test");
    await page.locator(".fp-node").waitFor();
  }
  const [one, two] = pages;
  const events = () => one.evaluate(() => window.events);
  await one.mouse.move(170, 250);
  await one.mouse.down();
  await one.evaluate(() => window.show({ chats: [] }));
  await one.mouse.up();
  assert.deepEqual(await events(), [], "disappearing marker turned into a draft");
  await one.evaluate(() => window.show());
  await one.mouse.move(500, 400);
  await one.locator(".fp-hover").waitFor();
  await one.mouse.down();
  await one.mouse.move(620, 460);
  await one.mouse.up();
  assert.deepEqual(await events(), []);
  await one.mouse.click(680, 548);
  assert.deepEqual(await events(), [{ x: 60, y: 90 }]);
  assert.equal(await one.locator(".fp-node").count(), 1, "pending draft made a marker");

  const square = { x: 60, y: 90 };
  const ids = ["a", "b"];
  const results = await Promise.all(pages.map((page, i) => page.evaluate(
    ([id, p]) => window.claim(id, p), [ids[i], square],
  )));
  assert.deepEqual([...results].sort(), ["occupied", "placed"]);
  const winner = ids[results.indexOf("placed")];
  const loser = ids[results.indexOf("occupied")];
  for (const page of pages) {
    await page.locator('[data-entry="' + winner + '"]').waitFor();
    assert.equal(await page.locator(".fp-node").count(), 2);
  }
  assert.equal(await two.evaluate(([id, p]) => window.claim(id, p), [winner, square]), "placed");
  assert.equal(await two.evaluate(id => window.claim(id, { x: 0, y: 0 }), winner), "mismatch");
  assert.equal(await two.evaluate(id => window.claim(id, { x: -60, y: -90 }), loser), "placed");
  await two.evaluate(() => window.show({ scope: "other" }));
  assert.equal(await two.locator(".fp-node").count(), 1);
  await two.evaluate(() => window.show({ project: { id: "other", name: "Field project" } }));
  assert.equal(await two.locator(".fp-node").count(), 1);
  await two.evaluate(() => window.show());
  await two.locator('[data-entry="' + loser + '"]').waitFor();
  await one.reload();
  await one.locator('[data-entry="' + winner + '"]').waitFor();
  await one.mouse.click(680, 550);
  assert.deepEqual(await events(), [winner]);
  await one.evaluate(id => window.show({ highlight: id }), loser);
  await one.locator('[data-highlight=true]').waitFor();
  await one.mouse.click(405, 400);
  assert.deepEqual(await events(), [winner, loser]);

  await one.mouse.move(50, 300);
  await one.mouse.down();
  await one.setViewportSize({ width: 390, height: 844 });
  await one.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
  await one.mouse.up();
  await one.getByRole("button", { name: "Recenter Field" }).tap();
  await one.evaluate(() => window.show({ pick: { onChoose: p => events.push(p), onCancel: () => events.push("cancel") } }));
  const cdp = await context.newCDPSession(one);
  const touch = (type, touchPoints = []) => cdp.send("Input.dispatchTouchEvent", { type, touchPoints });
  await touch("touchStart", [{ x: 50, y: 200 }]);
  await touch("touchCancel");
  await touch("touchStart", [{ x: 50, y: 200 }]);
  await touch("touchMove", [{ x: 110, y: 230 }]);
  await touch("touchEnd");
  assert.deepEqual(await events(), [winner, loser]);
  // 390 x (844 - 55), translated by (60,30). No measurement from the implementation.
  await one.touchscreen.tap(60, 143);
  assert.deepEqual(await events(), [winner, loser, { x: -180, y: -330 }]);
  await one.getByRole("button", { name: "Cancel" }).tap();
  assert.equal((await events()).at(-1), "cancel");
  assert.deepEqual(errors, []);
  console.log("Mouse, touch, resize, cancellation, reload, concurrent placement, retry and highlight passed");
} finally {
  await browser.close();
}
