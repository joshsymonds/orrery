import { createHash } from "node:crypto";
import { mkdirSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import type { Page, Request, Route } from "playwright-core";
import type { Tab } from "../src/desktop/contracts";
import type { Row } from "../src/rows";
import type { Capture, Scenario } from "./api";

// Freeze the on-disk v1 shape independently of today's constructors and
// guards. Use the same isolated XDG_CONFIG_HOME as driver.launch("restore").
function priorWindow(service: string, entry: string) {
  const profile = "restore";
  const appId = "io.github.joshsymonds.Vada";
  const hash = (value: string) => createHash("sha256").update(value).digest("hex");
  const dir = join(process.env.HOME!, "profiles", hash(profile), appId,
    hash(JSON.stringify({ service, profile })), "workspaces");
  mkdirSync(dir, { recursive: true, mode: 0o700 });
  const state = {
    version: 1, appId, service, profile, revision: 9,
    windows: [{ id: "prior", selected: "reading", pins: [], recent: [], tabs: [
      { id: "home", copy: "1:home", label: null, accent: null, selectedPane: "list", divider: 0.5,
        panes: [{ id: "list", target: { kind: "inbox" }, availability: "ready", source: "solid",
          opacity: 1, draft: "", anchor: null }] },
      { id: "reading", copy: "1:reading", label: "Earlier", accent: null, selectedPane: "book", divider: 0.5,
        panes: [{ id: "book", target: { kind: "session", session: "restore" }, availability: "ready",
          source: "desktop", opacity: 0.37, draft: "prior draft", anchor: { entry, offset: -210 } }] },
    ] }],
  };
  writeFileSync(join(dir, hash(JSON.stringify([service, profile])) + ".json"), JSON.stringify(state),
    { flag: "wx", mode: 0o600 });
}

const target: Row = {
  key: "session:restore", kind: "session", id: "restore", archiveId: "restore", archiveKind: "headless",
  project: "/restore", label: "Reading", state: "idle", host: "local", summary: "", question: "",
  questionHash: "", tool: "", changed: 1, seen: 1, unseen: false, archived: false, putOff: false,
};
const other = { ...target, label: "Other", key: "session:other", id: "other", archiveId: "other", project: "/other" };
const reader = (page: Page) => page.locator(".reader:visible");
const box = (page: Page) => page.locator(".dock-input textarea:visible");
const current = (page: Page) => page.getByRole("tab", { selected: true });

async function duplicate(page: Page) {
  const count = await page.getByRole("tab").count();
  await current(page).click({ button: "right" });
  await page.getByText("Duplicate tab", { exact: true }).click();
  await page.getByRole("tab").nth(count).waitFor();
}

async function snapshot(page: Page) {
  return page.locator("[data-tab]").evaluateAll(tabs => tabs.map(tab => ({
    id: tab.getAttribute("data-tab"), pinned: tab.hasAttribute("data-pinned"),
    selected: tab.querySelector('[role="tab"]')?.getAttribute("aria-selected"),
    label: tab.getAttribute("title"), style: tab.getAttribute("style"),
  })));
}

async function observe(capture: Capture, page: Page, mode: "browser" | "launch") {
  const metrics = await reader(page).evaluate(async el => {
    const navigation = performance.getEntriesByType("navigation")[0] as PerformanceNavigationTiming;
    const before = el.scrollTop;
    el.scrollTop = Math.floor((el.scrollHeight - el.clientHeight) / 2);
    await new Promise(requestAnimationFrame);
    return { before, after: el.scrollTop, height: el.scrollHeight, count: document.querySelectorAll("*").length,
      launch: navigation.domContentLoadedEventEnd };
  });
  capture.trace(mode, { before: 0, after: metrics.launch });
  capture.trace("comparison", metrics);
  console.log(mode, "DOM nodes, reader height, scroll before and after", metrics.count, metrics.height, metrics.before, metrics.after);
  return metrics.after;
}

// Service controls snapshot a list before holding it. Wait for that request
// to arrive before replacing its rows. The capture runner owns the deadline.
async function received(capture: Capture, method: string, before: number) {
  while ((await capture.service.calls(method)).length <= before) {
    if (!(await capture.installed.windows()).length) throw new Error("Application closed before request");
  }
}

const assertions = [
  "ordered views and selected copy after restart", "missing conversation and stale list", "draft and reading recovery",
  "warm paint without response", "one delivery across reconnect", "interrupt intended turn", "released views and streams",
  "send follows latest only in the sending pane", "prior reader and Inbox restore",
] as const;

async function checkPaging(page: Page) {
  const input = box(page);
  const jump = page.getByRole("button", { name: "Jump to latest" });
  const gap = () => reader(page).evaluate(el => el.scrollHeight - el.scrollTop - el.clientHeight);
  await input.fill("a draft");
  await input.evaluate(el => (el as HTMLTextAreaElement).setSelectionRange(2, 2));
  await page.keyboard.press("PageUp");
  await jump.waitFor();
  const distance = await gap();
  if (distance <= 0) throw Error("Page Up left the transcript at the end");
  await page.keyboard.press("PageDown");
  await jump.waitFor({ state: "hidden" });
  if (Math.abs(await gap()) > 1) throw Error("Page Down did not return to the end");
  await page.keyboard.press("PageUp");
  await jump.click();
  if (Math.abs(await gap()) > 1) throw Error("Jump did not reach the end");
  await page.keyboard.press("PageUp");
  await jump.waitFor();
  await page.keyboard.press("End");
  await jump.waitFor({ state: "hidden" });
  if (Math.abs(await gap()) > 1 || await input.inputValue() !== "a draft" ||
      !await input.evaluate(el => document.activeElement === el && (el as HTMLTextAreaElement).selectionStart === 2)) {
    throw Error("End did not follow the transcript with the draft and caret intact");
  }
  // Grow a reply between the jump and delivery of its scroll event.
  await page.keyboard.press("PageUp");
  await jump.evaluate(button => {
    const row = button.closest(".read")!.querySelector<HTMLElement>(".reader .t:last-child")!;
    (button as HTMLButtonElement).click();
    row.style.paddingBottom = "170px";
  });
  await paint(page);
  if (Math.abs(await gap()) > 1 || await jump.isVisible()) throw Error("Late layout broke follow after jumping");
  await reader(page).evaluate(el => el.querySelector<HTMLElement>(".t:last-child")!.style.removeProperty("padding-bottom"));
  await paint(page);
  await input.fill("");
}

async function run(capture: Capture) {
  const { service, installed } = capture;
  await service.seed([target]);
  const transcript = Array.from({ length: 150 }, (_, i) => "Reading position " + i).join("\n\n");
  await service.stream(target.id, transcript);
  const browser = await capture.browser(service.origin);
  await browser.goto(service.origin + "/#/inbox/session/restore");
  await reader(browser).getByText(/Reading position 149/).waitFor();
  await box(browser).waitFor();
  await checkPaging(browser);
  if (await observe(capture, browser, "browser") <= 0) throw Error("Browser reader did not scroll");
  // v1 keyed a reply by the content and default protobuf fields, in this order.
  const entry = JSON.stringify(["reply", "0", transcript, "", "", "", false, "", "", "0"]);
  priorWindow(service.origin, entry);
  await browser.close();

  await service.seed([target, other]);
  const first = (await installed.launch("restore")).page;
  await reader(first).getByText(/Reading position 149/).waitFor();
  await paint(first);
  const offset = await reader(first).locator(":scope > [data-entry]").filter({hasText:"Reading position 149"})
    .evaluate(el => el.getBoundingClientRect().top - el.parentElement!.getBoundingClientRect().top);
  const selected = first.locator('[data-tab="reading"] [aria-selected=true]');
  const restored = await first.getByRole("tab").count() === 2 && await selected.locator("b").innerText() === "Earlier" &&
    await box(first).inputValue() === "prior draft" && Math.abs(offset + 210) <= 1 &&
    await first.locator('[data-surface="book"][data-source="desktop"] .desktop-tint').evaluate(el =>
      getComputedStyle(el).opacity === "0.37");
  const home = first.locator('[data-tab="home"] [role=tab]');
  await home.click();
  await first.locator('[data-surface="list"][data-source="solid"] .fp-board:visible').waitFor();
  capture.assert(assertions[8], restored && (await home.innerText()).includes("Field"));
  // Leave the two-copy resource and stale-response checks isolated from Field polling.
  await home.click({ button: "middle" });
  await home.waitFor({state:"detached"});
  await selected.waitFor();
  if (await first.getByRole("tab").count() !== 1) throw Error("Unexpected startup tab");
  // The driver kills the process on restart. Wait for the main process
  // to publish each durable edit, including the scroll event after input.
  const state = await first.evaluateHandle(() => {
    const bridge = window.vadaDesktop!;
    const saved: { tabs: Tab[] } = { tabs: [] };
    bridge.subscribe(event => {
      if (event.kind === "snapshot") {
        saved.tabs = event.state.windows.find(w => w.id === bridge.scope.window)!.tabs;
      }
    });
    return saved;
  });
  // Page Up/Down checks start at the live end, after verifying the restored anchor.
  await box(first).press("End");
  await first.getByRole("button",{name:"Jump to latest"}).waitFor({state:"hidden"});
  await checkPaging(first);
  await box(first).fill("first copy");
  const position = await observe(capture, first, "launch");
  await first.waitForFunction(s => s.tabs[0]?.panes[0].draft === "first copy" && s.tabs[0].panes[0].anchor, state);
  await duplicate(first);
  await reader(first).getByText(/Reading position 149/).waitFor();
  // Leave one copy reading history and the other at the live end while hidden.
  await first.keyboard.press("End");
  await paint(first);
  await first.getByRole("tab").nth(0).click();
  await service.stream(target.id, Array.from({ length: 30 }, (_, i) => "While away " + i).join("\n\n"));
  await reader(first).getByText(/While away 29/).waitFor();
  await paint(first);
  if (await reader(first).evaluate(el => el.scrollTop) !== position) throw Error("Live replies moved backscroll");
  // Background tabs buffer updates until selection.
  await first.getByRole("tab").nth(1).click();
  await reader(first).getByText(/While away 29/).waitFor();
  await paint(first);
  const gap = () => reader(first).evaluate(el => el.scrollHeight - el.scrollTop - el.clientHeight);
  if (Math.abs(await gap()) > 1) throw Error("Revealed tab lost the live end");
  await service.stream(target.id, "After switching back");
  await reader(first).getByText("After switching back", { exact: true }).waitFor();
  await paint(first);
  if (Math.abs(await gap()) > 1) throw Error("Revealed tab stopped following updates");
  await box(first).fill("second copy");
  const second = await reader(first).evaluate(el => el.scrollTop = 360);
  await first.waitForFunction(s => {
    const pane = s.tabs[1]?.panes[0];
    return pane?.draft === "second copy" && pane.anchor && pane.anchor.offset !== s.tabs[0].panes[0].anchor?.offset;
  }, state);
  const saved = await snapshot(first);
  const ids = await state.evaluate(s => s.tabs.map(t => ({ tab: t.id, pane: t.selectedPane })));
  console.log("Committed both drafts and anchors", position, second);

  await service.seed([other]);
  const prior = (await service.calls("Sessions.WatchConversation")).length;
  const windows = await installed.restart();
  const page = windows[0].page;
  const pane = (i: number) => page.locator('[data-retained="' + ids[i].pane + '"]');
  const tab = (i: number) => page.locator('[data-tab="' + ids[i].tab + '"] [role=tab]');
  const retry = pane(1).getByRole("button", { name: "Try again" });
  await pane(1).getByText("Conversation unavailable").waitFor();
  const missing = !await box(page).count() && await pane(1).getByLabel("Saved draft").inputValue() === "second copy";
  console.log("Missing target", missing);

  const streams = new Set<Request>();
  page.on("request", request => {
    if (request.url().endsWith("/WatchConversation")) streams.add(request);
  });
  const end = (request: Request) => { streams.delete(request); };
  page.on("requestfailed", end);
  page.on("requestfinished", end);

  // Let a poll snapshot the missing target. Explicit retry can overtake
  // that poll. Match its eventual response by request identity.
  const list = "Sessions.ListHeadless";
  const poll = Promise.withResolvers<Route>();
  await page.route("**/vada.v1.Sessions/ListHeadless", route => poll.resolve(route), { times: 1 });
  const route = await poll.promise;
  const before = (await service.calls(list)).length;
  const release = await service.hold(list);
  const stale = route.request();
  await route.continue();
  await received(capture, list, before);
  try {
    await service.seed([other, target]);
    await retry.click();
    await reader(page).getByText(/Reading position 149/).waitFor();
    await pane(0).getByText(/Reading position 149/).waitFor({ state: "attached" });
  } finally {
    await release();
  }
  const response = await stale.response();
  if (!response?.ok() || await response.finished()) throw Error("Missing delayed response");
  await paint(page);
  const watches = (await service.calls("Sessions.WatchConversation")).slice(prior) as { id: string }[];
  capture.assert(assertions[1], missing && await pane(1).getByText(/Reading position 149/).isVisible() &&
    watches.length >= 2 && watches.every(w => w.id === target.id));
  capture.assert(assertions[0], windows.length === 1 && saved.length === 2 && saved[1].selected === "true" &&
    JSON.stringify(saved) === JSON.stringify(await snapshot(page)) && await box(page).inputValue() === "second copy");
  const restoredSecond = await reader(page).evaluate(el => el.scrollTop);

  const retained = await pane(0).locator(".reader").elementHandle();
  const stalled = Promise.withResolvers<void>();
  const blocked = Promise.withResolvers<void>();
  await page.route("**/*", async route => {
    if (route.request().url().endsWith("/ListHeadless")) blocked.resolve();
    await stalled.promise;
    await route.continue();
  });
  let responses = 0;
  const count = () => { responses++; };
  try {
    await blocked.promise;
    page.on("response", count);
    await tab(0).click();
    await paint(page);
    const png = (await capture.compositor.observe(windows[0])).png;
    capture.assert(assertions[3], responses === 0 && png.length > 0 && await retained.isVisible() &&
      await pane(0).getByText(/Reading position 149/).isVisible());
    const restored = await reader(page).evaluate(el => el.scrollTop);
    console.log("Reading positions", position, restored, second, restoredSecond);
    capture.trace("comparison", { before: position, after: restored });
    capture.trace("comparison", { before: second, after: restoredSecond });
    capture.assert(assertions[2], position > 0 && second > 0 && position !== second && restored === position &&
      restoredSecond === second && await box(page).inputValue() === "first copy" &&
      !(await service.calls("Inbox.Send")).length && !(await service.calls("Inbox.Delivery")).length &&
      !(await service.calls("Control.Say")).length);
  } finally {
    page.off("response", count);
    stalled.resolve();
    await page.unrouteAll({ behavior: "wait" });
  }

  const receipt = await service.hold("Inbox.Receipt");
  const accepted = page.waitForResponse("**/vada.v1.Inbox/Send");
  await box(page).press("Enter");
  await received(capture, "Inbox.Receipt", 0);
  await paint(page);
  const distance = () => reader(page).evaluate(el => el.scrollHeight - el.scrollTop - el.clientHeight);
  const sentGap = await distance();
  const connected = [...streams];
  if (connected.length !== 2) throw Error("Missing live copies");
  await service.online(false);
  while (connected.some(request => streams.has(request))) await paint(page);
  await tab(1).click();
  await paint(page);
  const otherPosition = await reader(page).evaluate(el => el.scrollTop);
  await tab(0).click();
  await service.online(true);
  await service.stream(target.id, "Reconnected");
  await reader(page).getByText("Reconnected", { exact: true }).waitFor();
  await pane(1).getByText("Reconnected", { exact: true }).waitFor({ state: "attached" });
  await paint(page);
  const replyGap = await distance();
  console.log("Pixels from end after send and reconnect", sentGap, replyGap, "other copy", otherPosition);
  capture.assert(assertions[7], Math.abs(sentGap) <= 1 && Math.abs(replyGap) <= 1 && otherPosition === second);
  await receipt();
  if (!(await accepted).ok()) throw Error("Send failed");
  await page.waitForFunction(() => document.querySelector<HTMLTextAreaElement>(".dt-view:not([hidden]) .dock-input textarea")?.value === "");
  await service.seed([other, { ...target, state: "working" }]);
  await page.getByRole("button", { name: "Interrupt", exact: true }).waitFor();
  const interrupted = page.waitForResponse("**/vada.v1.Control/Interrupt");
  await box(page).press("Escape");
  if (!(await interrupted).ok()) throw Error("Interrupt failed");

  const baseline = await page.locator("[data-retained]").count();
  const originals = [...streams];
  const live = originals.length;
  console.log("Baseline views and streams", baseline, live);
  for (let i = 0; i < 4; i++) {
    await duplicate(page);
    await reader(page).getByText("Reconnected", { exact: true }).waitFor();
    if (streams.size !== live + 1) throw Error("Duplicate did not open a live stream");
    await current(page).click({ button: "middle" });
    await page.locator("[data-retained]").nth(baseline).waitFor({ state: "detached" });
    while (streams.size > live) await paint(page);
    const after = await page.locator("[data-retained]").count();
    capture.trace("comparison", { before: baseline, after, calls: streams.size });
    if (baseline !== after || streams.size !== live || !originals.every(request => streams.has(request)) ||
      (await installed.windows()).length !== windows.length) throw Error("Resource leak");
  }
  capture.assert(assertions[6], baseline === 2 && live === 2);
  const turns = await service.calls("Control.Interrupt") as { id: string }[];
  capture.assert(assertions[5], turns.length === 1 && turns[0].id === target.id);
  const deliveries = await service.calls("Inbox.Delivery") as { id: string; Body: { Say: { id: string; text: string } } }[];
  const attempts = await service.calls("Inbox.Send") as { message: { id: string } }[];
  const receipts = await service.calls("Inbox.Receipt");
  console.log("Transport attempts, deliveries and receipts", attempts.length, deliveries.length, receipts.length);
  capture.assert(assertions[4], deliveries.length === 1 && deliveries[0].Body.Say.id === target.id &&
    deliveries[0].Body.Say.text === "first copy" && attempts.length > 0 &&
    attempts.every(a => a.message.id === deliveries[0].id) && receipts.includes(deliveries[0].id));
}

async function paint(page: Page) {
  await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
}

const restore: Scenario = { assertions, run };
export default restore;
