import type { Page, Request } from "playwright-core";
import type { Row } from "../src/rows";
import type { Capture, Scenario } from "./api";

const target: Row = {
  key: "session:restore", kind: "session", id: "restore", archiveId: "restore", archiveKind: "headless",
  project: "/restore", label: "Reading", state: "idle", host: "local", summary: "", question: "",
  questionHash: "", tool: "", changed: 1, seen: 1, unseen: false, archived: false, putOff: false,
};
const other = { ...target, key: "session:other", id: "other", archiveId: "other", project: "/other" };
const reader = (page: Page) => page.locator(".reader:visible").first();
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
] as const;

async function run(capture: Capture) {
  const { service, installed } = capture;
  await service.seed([target, other]);
  for (let i = 0; i < 48; i++) await service.stream(target.id, "Reading position " + i);
  const browser = await capture.browser(service.origin);
  await browser.locator('[data-key="session:restore"]').click();
  await reader(browser).getByText("Reading position 47", { exact: true }).waitFor();
  await observe(capture, browser, "browser");
  await browser.close();

  const first = (await installed.launch("restore")).page;
  await first.getByRole("button", { name: "New tab", exact: true }).click();
  await first.getByRole("dialog").getByRole("button", { name: /Reading.*restore/ }).click();
  await reader(first).getByText("Reading position 47", { exact: true }).waitFor();
  await box(first).fill("first copy");
  const position = await observe(capture, first, "launch");
  await duplicate(first);
  await box(first).fill("second copy");
  const saved = await snapshot(first);
  const count = (await service.calls("Inbox.Send")).length;
  const lists = (await service.calls("Sessions.ListHeadless")).length;
  const release = await service.hold("Sessions.ListHeadless");
  const windows = await installed.restart();
  const page = windows[0].page;
  try {
    await received(capture, "Sessions.ListHeadless", lists);
    await service.seed([other]);
    await page.getByText("Conversation unavailable", { exact: false }).first().waitFor();
  } finally {
    await release();
  }
  await received(capture, "Sessions.ListHeadless", lists + 2);
  capture.assert(assertions[1], await box(page).count() === 0 &&
    await page.getByText("Conversation unavailable").first().isVisible());
  await service.seed([other, target]);
  await page.getByRole("button", { name: /Retry|Try again/ }).first().click();
  await reader(page).getByText("Reading position 47", { exact: true }).waitFor();
  capture.assert(assertions[0], windows.length === 1 && JSON.stringify(saved) === JSON.stringify(await snapshot(page)) &&
    await box(page).inputValue() === "second copy");

  const copies = page.getByRole("tab", { name: /Reading/ });
  const listCount = (await service.calls("Sessions.ListHeadless")).length;
  const resume = await service.hold("Sessions.ListHeadless");
  try {
    await received(capture, "Sessions.ListHeadless", listCount);
    await service.online(false);
    await copies.first().click();
    await page.evaluate(() => new Promise(requestAnimationFrame));
    const visible = reader(page);
    capture.assert(assertions[3], await visible.getByText("Reading position 47", { exact: true }).isVisible() &&
      (await capture.compositor.observe(windows[0])).png.length > 0);
    const restored = await visible.evaluate(el => el.scrollTop);
    capture.trace("comparison", { before: position, after: restored });
    capture.assert(assertions[2], position > 0 && restored === position && await box(page).inputValue() === "first copy");
  } finally {
    await resume();
    await service.online(true);
  }
  await service.stream(target.id, "Reconnected");
  await reader(page).getByText("Reconnected", { exact: true }).waitFor();
  const sent = await service.hold("Inbox.Send");
  try {
    await box(page).press("Enter");
    await received(capture, "Inbox.Send", count);
    await copies.last().click();
    await copies.first().click();
  } finally {
    await sent();
  }
  await page.waitForFunction(() => Array.from(document.querySelectorAll<HTMLTextAreaElement>(".dock-input textarea"))
    .some(input => input.getClientRects().length && input.value === ""));
  await service.seed([other, { ...target, state: "working" }]);
  await page.getByRole("button", { name: "Interrupt", exact: true }).first().waitFor();
  const interrupts = (await service.calls("Control.Interrupt")).length;
  await box(page).press("Escape");
  await received(capture, "Control.Interrupt", interrupts);
  const turns = await service.calls("Control.Interrupt");
  capture.assert(assertions[5], turns.length === interrupts + 1 && JSON.stringify(turns.at(-1)).includes(target.id));

  const streams = new Set<Request>();
  const start = (request: Request) => {
    if (request.url().endsWith("/WatchConversation")) streams.add(request);
  };
  const end = (request: Request) => { streams.delete(request); };
  page.on("request", start);
  page.on("requestfailed", end);
  page.on("requestfinished", end);
  const baseline = await page.locator("[data-retained]").count();
  try {
    for (let i = 0; i < 4; i++) {
      await duplicate(page);
      await reader(page).getByText("Reconnected", { exact: true }).waitFor();
      if (!streams.size) throw new Error("Duplicate did not open a live stream");
      await current(page).click({ button: "middle" });
      await page.locator("[data-retained]").nth(baseline).waitFor({ state: "detached" });
      while (streams.size) await page.evaluate(() => new Promise(requestAnimationFrame));
    }
    const after = await page.locator("[data-retained]").count();
    capture.trace("comparison", { before: baseline, after, calls: streams.size });
    capture.assert(assertions[6], baseline === after && streams.size === 0 && (await installed.windows()).length === 1);
  } finally {
    page.off("request", start);
    page.off("requestfailed", end);
    page.off("requestfinished", end);
  }
  const messages = await service.calls("Inbox.Send");
  capture.assert(assertions[4], count === 0 && messages.length === 1 && JSON.stringify(messages[0]).includes("first copy"));
}

const restore: Scenario = { assertions, run };
export default restore;
