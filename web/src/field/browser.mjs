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
    import { Field, placeSession, useFieldPlaces } from "./src/field";
    const project = { id: "project", name: "Field project" };
    window.claim = (sessionId, square, scope = "owner", projectId = project.id) =>
      placeSession(scope, projectId, { projectId, sessionId }, square);
    window.events = [];
    const chats = ["a", "b", "account", "project"].map(id => ({ id, sessionId:id, title:"Same", preview:id }));
    chats.push({ id:"d", director:true, sessionId:"director", title:"Director", preview:"Question" });
    function Workspace(props) {
      const places = useFieldPlaces(props.scope, props.project.id);
      window.saved = Array.from(places.keys());
      return h(Field, props);
    }
    window.show = (changes = {}) => render(h(Workspace, {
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
  assert.equal(await two.evaluate(() => window.claim("account", { x: 0, y: 90 }, "other")), "placed");
  assert.equal(await two.evaluate(() => window.claim("project", { x: 0, y: -90 }, "owner", "other")), "placed");
  async function checkBoard(changes, expected, ...others) {
    await two.evaluate(changes => window.show(changes), changes);
    // The Director alone renders before IndexedDB returns the board's placements.
    await two.locator('[data-entry="' + expected + '"]').waitFor();
    const entries = await two.locator(".fp-node").evaluateAll(nodes => nodes.map(node => node.dataset.entry));
    assert.deepEqual(entries.sort(), ["d", expected, ...others].sort());
  }
  await checkBoard({ scope: "other" }, "account");
  await checkBoard({ project: { id: "other", name: "Field project" } }, "project");
  await checkBoard({}, loser, winner);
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

  // Both the workspace and the board are subscribed. Count actual project
  // reads through a local commit and the peer's receipt of the broadcast.
  await two.waitForFunction(() => window.saved.length === 2);
  await two.evaluate(() => {
    window.reads = 0;
    const read = IDBIndex.prototype.getAll;
    IDBIndex.prototype.getAll = function(...args) {
      window.reads++;
      return read.apply(this, args);
    };
  });
  assert.equal(await two.evaluate(() => window.claim("account", { x: 0, y: 0 })), "placed");
  for (const page of pages) await page.waitForFunction(() => window.saved.includes("account"));
  const reads = await two.evaluate(() => window.reads);
  const origin = two.locator('[data-entry="account"]');
  await origin.waitFor();
  await two.getByRole("button", { name: "Recenter Field" }).click();
  await two.mouse.click(710, 400); // Blank beyond the short label.
  await two.evaluate(() => window.show({ pick: { onChoose: p => events.push(p) } }));
  await two.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
  await two.touchscreen.tap(500, 370); // Within the button, above the seal.
  await two.touchscreen.tap(560, 400); // The square under the visible caption is free too.
  await two.touchscreen.tap(500, 400);
  await two.getByRole("status").waitFor();
  await two.evaluate(() => window.show({ chats: [] })); // The chat was archived.
  await two.mouse.click(500, 400);
  await two.getByText("Square occupied. Pick another square.").waitFor();
  const taps = await two.evaluate(() => window.events);

  await two.evaluate(() => window.show({ highlight: "account" }));
  const position = node => [node.parentElement.style.left, node.parentElement.style.top];
  const director = two.locator('[data-entry="d"]');
  const before = await director.evaluate(position);
  await two.mouse.move(800, 650);
  await two.mouse.down();
  await two.mouse.move(500, 650);
  await two.mouse.up();

  const resize = async (width, height) => {
    await two.setViewportSize({ width, height });
    await two.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
  };
  await resize(1300, 800);
  const sealX = await origin.locator("svg").evaluate(node => node.getBoundingClientRect().x + 23);
  await two.getByRole("button", { name: "Recenter Field" }).click();
  await resize(390, 600);
  const after = await director.evaluate(position);
  const populate = count => two.evaluate(n => window.show({ chats: Array.from({ length: n }, (_, i) =>
    ({ id: "d"+i, director: true, sessionId: "s"+i, title: "Title", preview: "Preview" })) }), count);
  await populate(6);
  const nearby = await two.locator(".fp-node").count();
  await populate(100);
  await two.mouse.move(350, 500);
  await two.mouse.down();
  await two.mouse.move(320, 500);
  await two.mouse.up();
  const mounted = await two.locator(".fp-node").count();
  assert.equal(reads, 1, "share one placement refresh in the writing window");
  assert.deepEqual(taps, [{ x: 210, y: 0 }, { x: 0, y: -30 }, { x: 60, y: 0 }]);
  assert.equal(sealX, 650 - 95 - 300, "resize preserves the pan after Show on Field");
  assert.deepEqual(after, before, "resize keeps Director world coordinates");
  assert.ok(nearby > 0);
  assert.equal(mounted, nearby, "distant markers stay unmounted during a pan");

  // A saved Director can be outside the initially mounted tiles. Show must
  // wait for its real position instead of centering the temporary layout slot.
  assert.equal(await two.evaluate(() => window.claim("far", { x: 9000, y: 3000 }, "far-owner")), "placed");
  await two.evaluate(() => window.show({
    scope: "far-owner", highlight: "far-design",
    chats: [{ id: "far-design", sessionId: "far", director: true, title: "Far", preview: "Answer" }],
  }));
  await two.waitForFunction(() => window.saved.includes("far"));
  const far = two.locator('[data-entry="far-design"][data-highlight=true]');
  await far.waitFor();
  assert.deepEqual(await far.evaluate(position), ["9000px", "3000px"]);
  assert.equal(await far.evaluate(node => document.activeElement === node), true);
  // Listing can precede the start receipt in both native Fields. Only the
  // receipt writes a position. Polling and activity cost no storage reads.
  await resize(1000, 800);
  for (const [i, page] of pages.entries()) {
    await page.setViewportSize({ width: 1000, height: 800 });
    await page.evaluate(i => {
      window.inventory = Array.from({ length: 100 }, (_, n) => ({
        id: String(n).padStart(3, "0"), sessionId: "id" + n, title: "Conversation " + n, preview: "",
      }));
      window.board = (active = true) => window.show({
        scope: "desktop", desktop: { cameraKey: "pane" + i, active }, chats: window.inventory.slice(),
      });
      window.board();
    }, i);
    await page.locator('.fp-board[data-desktop] .fp-node[data-title="Conversation 0"]').waitFor();
    await page.waitForFunction(() => !window.saved.length);
  }
  const picked = { x: 60, y: 30 };
  assert.equal(await one.evaluate(p => window.claim("id0", p, "desktop"), picked), "placed");
  for (const page of pages) {
    await page.waitForFunction(() => window.saved.includes("id0"));
    assert.deepEqual(await page.locator('[data-entry="000"]').evaluate(position), ["60px", "30px"]);
  }
  const distant = two.locator('.fp-node[data-title="Conversation 99"]');
  assert.equal(await distant.count(), 0);
  await two.getByRole("button", { name: "Find" }).click();
  const search = two.getByRole("searchbox");
  await search.fill("Conversation 99");
  await search.press("Enter");
  await distant.waitFor();
  assert.ok(await distant.evaluate(node => node === document.activeElement));
  const initial = await distant.boundingBox();
  const viewport = two.viewportSize();
  assert.ok(initial.x >= 0 && initial.y >= 0 &&
    initial.x + initial.width <= viewport.width && initial.y + initial.height <= viewport.height);
  const location = await distant.evaluate(position);
  await two.evaluate(() => {
    window.reads = 0;
    const get = Storage.prototype.getItem;
    Storage.prototype.getItem = function(...args) {
      window.reads++;
      return get.apply(this, args);
    };
    window.board();
    window.inventory.reverse();
    window.inventory[0] = { ...window.inventory[0], activity: "Waiting", unread: true };
    window.board();
  });
  assert.deepEqual(await distant.evaluate(position), location);
  assert.match(await distant.textContent(), /Unread.*Waiting/);
  assert.equal(await two.evaluate(() => window.reads), 0);
  await distant.locator("svg").click();
  assert.equal(await two.evaluate(() => window.events.at(-1)), "id99");
  await two.getByRole("button", { name: "Find" }).click();
  await two.evaluate(() => window.board(false));
  assert.equal(await search.count(), 0);
  assert.equal(await one.locator('[data-entry="099"]').count(), 0);
  await two.evaluate(() => window.board());
  const start = { x: 500, y: 470 };
  const end = { x: 560, y: 510 };
  await two.mouse.move(start.x, start.y);
  await two.mouse.down();
  await two.mouse.move(end.x, end.y);
  await two.mouse.up();
  const screenPosition = () => distant.evaluate(node => {
    const { x, y } = node.getBoundingClientRect();
    return { x, y };
  });
  const panned = await screenPosition();
  assert.deepEqual(panned, { x: initial.x + (end.x - start.x), y: initial.y + (end.y - start.y) });
  const chats = await two.evaluate(() => window.inventory);
  await two.reload();
  await two.evaluate(chats => window.show({
    scope: "desktop", desktop: { cameraKey: "pane1", active: true }, chats,
  }), chats);
  await two.waitForFunction(() => window.saved.includes("id0"));
  assert.deepEqual(await screenPosition(), panned);
  assert.deepEqual(errors, []);
  console.log("Mouse, touch, resize, cancellation, reload, concurrent placement, retry and highlight passed");
} finally {
  await browser.close();
}
