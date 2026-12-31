import { chooseProject, conversations } from "./tabs";
import { ipc, nativeTitle } from "./compositor";
import type { Locator, Page } from "playwright-core";
import type { Row } from "../src/rows";
import type { Scenario } from "./api";

const source: Row = {
  key: "session:labels", id: "labels", archiveId: "labels", kind: "session", archiveKind: "headless",
  host: "test", project: "/work/fleet", label: "Fleet notes", state: "waiting", question: "Deploy?",
  summary: "", questionHash: "", tool: "", changed: 30, seen: 0, unseen: true, putOff: false, archived: false,
};
const method = "Control.Rename";
const tab = (page: Page, name: string) => page.getByRole("tab", { name: new RegExp(name) }).first();

async function marker(page: Page, title: string) {
  const node = page.locator(".fp-board:visible .fp-node:visible").filter({
    has: page.getByText(title, { exact: true }),
  });
  return node.evaluate((button, expected) => {
    const point = button.closest<HTMLElement>(".fp-point");
    const id = button.getAttribute("data-entry");
    if (!id || !point?.style.left || !point.style.top || button.getAttribute("data-title") !== expected)
      throw Error("Missing Field marker identity, world square or title");
    // The camera translates the world, so compare the point within it.
    return { id, x: point.style.left, y: point.style.top };
  }, title);
}

async function menu(target: Locator, action: string) {
  await target.click({ button: "right" });
  await target.page().getByRole("menu").getByText(action, { exact: true }).click();
}

async function label(target: Locator, value: string) {
  await menu(target, "Label this tab only");
  const input = target.page().getByRole("textbox", { name: "Tab name" });
  await input.fill(value);
  await input.press("Enter");
  await input.waitFor({ state: "hidden" });
}

// Compare rendered swatches with the synthetic color study, independently of
// the tab's status. A selected swatch alone cannot prove a visible tab accent.
async function tinted(target: Locator, rgb: string) {
  return target.evaluate((node, color) => {
    const root = node.closest("[data-tab-id]") ?? node;
    const icon = root.querySelector("[role=tab] > span");
    if (!icon || !getComputedStyle(icon).color.includes(color)) return false;
    const style = getComputedStyle(root);
    return root.querySelector("[aria-selected=true]")
      ? style.outlineColor.includes(color) && !!root.querySelector(".tab-corner")
      : style.borderLeftColor.includes(color);
  }, rgb);
}

export const labels: Scenario = {
  assertions: ["color", "title", "authoritative", "refusal", "external", "clear", "pin", "reopen", "attention"],
  async run(capture) {
    const { installed, service } = capture;
    await service.seed([source]);
    const first = await installed.launch("labels");
    const page = first.page;
    ipc("action", "set-window-width", "--id", first.id, "980");
    await page.waitForFunction(() => innerWidth >= 960);
    const inbox = page.locator('[data-row][data-key="session:labels"]:visible .title').first();
    await chooseProject(page, "fleet");
    const initial = await marker(page, source.label);
    const checkMarker = async (title: string) => {
      await page.getByRole("button", { name: "Open Field", exact: true }).click();
      const current = await marker(page, title);
      if (current.id !== initial.id || current.x !== initial.x || current.y !== initial.y)
        throw Error("Rename changed the Field marker identity or world square");
    };
    await conversations(page);
    await inbox.click({ modifiers: ["Control"] });
    await tab(page,"Field · fleet").waitFor();
    const originalId = await tab(page, source.label).evaluate(el => el.closest<HTMLElement>("[data-tab-id]")?.dataset.tabId);
    if (!originalId) throw Error("Missing original");
    const original = page.locator(`[data-tab-id="${originalId}"] [role=tab]`);
    await original.click({ button: "right" });
    const colors = page.locator(".desktop-labels button[aria-pressed]");
    await colors.first().waitFor();
    const swatches = await colors.evaluateAll(nodes => nodes.map(node => {
      const label = node.getAttribute("aria-label");
      if (label === "None") return label;
      if (!node.querySelector("svg.tab-ribbon path")) return "missing ribbon";
      const style = getComputedStyle(node);
      const color = node.matches("[aria-pressed=true], :hover") ? style.backgroundColor : style.color;
      return label + " " + color;
    }));
    await page.getByRole("button", { name: "Iris", exact: true }).click();
    await page.getByRole("button", { name: "Iris", pressed: true }).waitFor();
    await page.keyboard.press("Escape");
    await menu(original, "Duplicate tab");
    const duplicate = page.getByRole("tab", { name: /Fleet notes · 2/, selected: true });
    await duplicate.click({ button: "right" });
    await page.getByRole("button", { name: "Mint", exact: true }).click();
    await page.getByRole("button", { name: "Mint", pressed: true }).waitFor();
    await page.keyboard.press("Escape");
    await label(duplicate, "Review copy");
    const review = tab(page, "Review copy");
    const id = await review.evaluate(node => node.closest("[data-tab-id]")?.getAttribute("data-tab-id"));
    if (!id || id === originalId) throw new Error("Missing copy identity for drag");
    await installed.drag(first, null, id);
    const second = (await installed.windows()).find(win => win.id !== first.id);
    if (!second) throw new Error("The detached copy has no window");
    const other = second.page;
    const movedTab = other.locator(`[data-tab-id="${id}"]`);
    const moved = movedTab.getByRole("tab", { name: /Review copy · 2/ });
    await moved.waitFor();
    const titles = async (main: string, copy = "Review copy") =>
      await nativeTitle(first, main + " · Vada") && await nativeTitle(second, copy + " · Vada");
    const accents = async () => await tinted(original, "187, 152, 255") &&
      await tinted(movedTab, "100, 220, 182");
    capture.trace("color", { count: swatches.length });
    capture.assert("color", swatches.join("|") === [
      "Rose rgb(251, 140, 170)", "Mint rgb(100, 220, 182)", "Iris rgb(187, 152, 255)",
      "Amber rgb(255, 189, 114)", "Sky rgb(121, 185, 255)", "Lime rgb(180, 233, 106)",
      "Pink rgb(238, 138, 220)", "Aqua rgb(81, 221, 246)", "Coral rgb(255, 138, 101)",
      "Lemon rgb(255, 228, 108)", "None",
    ].join("|") && await accents() && await titles("Field · fleet"));

    await first.activate();
    await original.click();
    await menu(original, "Rename conversation");
    const input = page.getByRole("dialog", { name: "Rename" }).getByRole("textbox");
    capture.assert("title", await input.inputValue() === source.label && await input.isEditable());
    await input.fill("Fleet review");
    await input.press("Enter");
    await tab(page, "Fleet review").waitFor();
    const renamed = await titles("Fleet review");
    await tab(page, "Field · fleet").click();
    if (!await inbox.isVisible()) await conversations(page);
    await inbox.filter({ hasText: "Fleet review" }).waitFor();
    capture.assert("authoritative", (await service.calls(method)).length === 1 && renamed && await moved.isVisible() && await titles("Field · fleet"));
    await checkMarker("Fleet review");
    await conversations(page);
    await service.failNext(method, "title refused");
    await menu(original, "Rename conversation");
    await input.fill("Rejected");
    await input.press("Enter");
    await page.locator(".rename-note").filter({ hasText: /Not renamed: .*title refused.*Nothing changed/ }).waitFor();
    capture.assert("refusal", await input.inputValue() === "Rejected" && await inbox.innerText() === "Fleet review" &&
      (await service.calls(method)).length === 2 && await original.locator("b").innerText() === "Fleet review");
    await input.press("Escape");
    await checkMarker("Fleet review");
    await conversations(page);
    await service.seed([{ ...source, label: "External" }]);
    await tab(page, "External").waitFor();
    await inbox.filter({ hasText: "External" }).waitFor();
    await checkMarker("External");
    await original.click();
    capture.assert("external", await moved.isVisible() && await accents() && await titles("External"));
    await second.activate();
    await label(moved, "");
    const following = movedTab.getByRole("tab", { name: /External · 2/ });
    await following.waitFor();
    capture.assert("clear", await following.isVisible() && !(await moved.isVisible()) && await titles("External", "External · 2") && await accents());
    await label(following, "Review copy");
    await menu(moved, "Pin tab");
    await other.getByRole("tablist", { name: "Pinned tabs" }).getByRole("tab", { name: /Review copy/ }).waitFor();
    capture.assert("pin", await accents() && await titles("External"));
    const attention = movedTab.locator('[role="tab"][aria-description="Waiting for you"] i');
    capture.assert("attention", await attention.isVisible() &&
      await attention.evaluate(el => getComputedStyle(el).backgroundColor !== "rgb(100, 220, 182)"));
    await menu(moved, "Unpin tab");
    await movedTab.and(other.locator("[data-tab-id]:not([data-pinned])")).waitFor();
    await menu(moved, "Duplicate tab");
    await other.getByRole("tab", {name: /Review copy · 3/}).waitFor();
    await menu(moved, "Close tab");
    await moved.waitFor({ state: "hidden" });
    await other.getByRole("button", { name: "Undo close", exact: true }).click();
    await moved.waitFor();
    capture.assert("reopen", await moved.getAttribute("aria-selected") === "true" && await accents() && await titles("External"));
  },
};
