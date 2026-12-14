import { create } from "@bufbuild/protobuf";
import type { Page } from "playwright-core";
import { SessionSchema } from "../src/gen/orrery/v1/orrery_pb";
import { rowsFrom } from "../src/rows";
import type { Capture, Scenario } from "./api";

const first = "focus-one";
const second = "focus-two";
const interrupt = "/orrery.v1.Control/Interrupt";
const list = "/orrery.v1.Sessions/List";
const composer = ".reply textarea:visible";
const focused = composer + ":focus";
const row = (id: string) => `[data-row][data-key="session:${id}"]:visible`;
const checks = ["pointer", "back", "forward", "refresh", "former shortcuts", "overlay and IME", "interrupt"];

async function typeImmediately(page: Page, capture: Capture, name: string) {
  const input = page.locator(focused);
  const before = await page.evaluate(() => {
    const active = document.activeElement;
    return active instanceof HTMLTextAreaElement ? active.value : null;
  });
  await page.keyboard.type("jk1");
  const passed = before !== null && await input.count() === 1 && await input.inputValue() === before + "jk1";
  capture.trace(name, { acceptedText: passed });
  capture.assert(name, passed);
}

async function escape(page: Page, capture: Capture, name: string, expected: string) {
  const before = (await capture.service.calls(interrupt)).length;
  const response = page.waitForResponse(r => r.url().endsWith(interrupt));
  await page.keyboard.press("Escape");
  const ok = (await response).ok();
  const calls = (await capture.service.calls(interrupt)).slice(before);
  capture.trace(name, { requests: calls.length, ok });
  capture.assert(name, ok && calls.length === 1 && (calls[0] as { id?: string })?.id === expected);
}

async function readers(page: Page, capture: Capture, mode: string) {
  const name = (check: string) => mode + " " + check;
  const baseline = (await capture.service.calls(interrupt)).length;
  const select = async (id: string) => {
    await page.locator(row(id)).click();
    await page.locator(row(id) + '[aria-current="true"]').waitFor();
  };
  await select(second);
  await select(first);
  await select(second);
  await typeImmediately(page, capture, name("pointer"));
  await page.evaluate(() => history.back());
  await page.locator(row(first) + '[aria-current="true"]').waitFor();
  await typeImmediately(page, capture, name("back"));
  await page.evaluate(() => history.forward());
  await page.locator(row(second) + '[aria-current="true"]').waitFor();
  await typeImmediately(page, capture, name("forward"));

  const input = page.locator(focused);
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
  if (mode === "installed") {
    await page.keyboard.press("Control+1");
    await page.keyboard.press("Control+t");
  }
  capture.assert(name("former shortcuts"), typed && await tabs.count() === count &&
    await page.locator(row(second) + '[aria-current="true"]').isVisible() &&
    await page.locator('[role="dialog"]:visible, .find input:visible, .read.pinned:visible').count() === 0);

  await select(second);
  await input.dispatchEvent("keydown", { key: "Escape", isComposing: true, bubbles: true });
  await page.keyboard.press("Shift+Escape");
  const more = page.locator(".convo-head button.more:visible");
  await more.click();
  const menu = page.locator(".head-menu:visible");
  await menu.waitFor();
  await page.keyboard.press("Escape");
  if (await menu.isVisible()) await more.click();
  await page.getByRole("button", { name: "Search conversations", exact: true }).click();
  const search = page.locator('input[aria-label="Search conversations"]:visible');
  await search.waitFor();
  await page.keyboard.press("Escape");
  await search.waitFor({ state: "hidden" });
  await select(second);
  capture.assert(name("overlay and IME"), (await capture.service.calls(interrupt)).length === baseline);
  await escape(page, capture, name("interrupt"), second);
}

async function delayed(page: Page, capture: Capture, mode: string) {
  const release = await capture.service.hold(list);
  try {
    await Promise.all([
      page.waitForRequest(request => request.url().endsWith(list)),
      page.reload(),
    ]);
    capture.trace(mode + " held list", { mountedBeforeRelease: await page.locator(composer).count() });
  } finally {
    await release();
  }
  await page.locator(composer).waitFor();
  await typeImmediately(page, capture, mode + " delayed loading");
}

export const focus: Scenario = {
  assertions: ["browser delayed loading", "installed delayed loading", ...["browser", "installed"].flatMap(mode => checks.map(c => mode + " " + c)),
    "retained tab", "paired left", "paired right", "native window", "window interrupt"],
  async run(capture) {
    const { service, installed } = capture;
    const seed = () => service.seed(rowsFrom([], [first, second].map(id =>
      create(SessionSchema, { id, label: id, state: "working" })), []));
    await seed();
    const browser = await capture.browser(service.origin);
    await browser.goto(service.origin + "/#/inbox/session/" + first);
    await delayed(browser, capture, "browser");
    await readers(browser, capture, "browser");
    await browser.close();

    await seed();
    const source = await installed.launch("focus");
    await source.activate();
    const page = source.page;
    await page.locator(row(first)).click();
    await delayed(page, capture, "installed");
    await readers(page, capture, "installed");
    await page.locator(row(first)).click();
    const original = page.getByRole("tab", { selected: true });
    await original.click({ button: "right" });
    await page.getByText("Duplicate tab", { exact: true }).click();
    const tabs = page.getByRole("tab");
    await tabs.nth(1).waitFor();
    await tabs.first().click();
    await typeImmediately(page, capture, "retained tab");
    const copy = tabs.nth(1);
    const tab = await copy.getAttribute("data-tab-id");
    if (!tab) throw new Error("Missing transferable tab identity");
    await installed.drag(source, null, tab);
    const other = (await installed.windows()).find(w => w.id !== source.id);
    if (!other) throw new Error("Detached tab did not create a window");
    await source.activate();
    await page.locator(row(second)).click({ button: "right" });
    await page.getByText(/open (beside|in (a )?(paired|second) pane)/i).click();
    const panes = page.locator(composer);
    await panes.nth(1).waitFor();
    for (const [index, side] of ["left", "right"].entries()) {
      await page.locator(".read:visible").nth(index).click();
      if (!await panes.nth(index).evaluate(el => document.activeElement === el)) {
        throw new Error("Wrong paired pane focused");
      }
      await typeImmediately(page, capture, "paired " + side);
    }
    await other.activate();
    if (!(await capture.compositor.observe(other)).focused) throw new Error("Detached window is in background");
    await typeImmediately(other.page, capture, "native window");
    await escape(other.page, capture, "window interrupt", first);
  },
};

export default focus;
