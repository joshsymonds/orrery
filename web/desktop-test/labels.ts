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

async function menu(target: Locator, action: string) {
  await target.click({ button: "right" });
  await target.page().getByText(action, { exact: true }).click();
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
    return [root, ...root.querySelectorAll("*")].some(el => {
      if (!el.getClientRects().length) return false;
      return [null, "::before", "::after"].some(pseudo => {
        const style = getComputedStyle(el, pseudo);
        return (!pseudo || style.content !== "none") &&
          [style.backgroundColor, style.borderLeftColor, style.boxShadow].some(value => value.includes(color));
      });
    });
  }, rgb);
}

export const labels: Scenario = {
  assertions: ["color", "title", "authoritative", "refusal", "external", "clear", "pin", "reopen", "attention"],
  async run(capture) {
    const { installed, service } = capture;
    await service.seed([source]);
    const first = await installed.launch("labels");
    const page = first.page;
    const inbox = page.locator('[data-row][data-key="session:labels"]:visible .title').first();
    await inbox.click({ modifiers: ["Control"] });
    const original = tab(page, source.label);
    await original.click({ button: "right" });
    const colors = page.locator(".desktop-labels button[aria-pressed]");
    await colors.first().waitFor();
    const swatches = await colors.evaluateAll(nodes => nodes.map(node => getComputedStyle(node).backgroundColor));
    await page.getByRole("button", { name: "Iris", exact: true }).click();
    await page.keyboard.press("Escape");
    await menu(original, "Duplicate tab");
    const duplicate = page.getByRole("tab", { name: /Fleet notes/ }).nth(1);
    await duplicate.click({ button: "right" });
    await page.getByRole("button", { name: "Mint", exact: true }).click();
    await page.keyboard.press("Escape");
    await label(duplicate, "Review copy");
    const review = tab(page, "Review copy");
    const id = await review.evaluate(node => node.closest("[data-tab-id]")?.getAttribute("data-tab-id"));
    if (!id) throw new Error("Missing copy identity for drag");
    await installed.drag(first, null, id);
    const second = (await installed.windows()).find(win => win.id !== first.id);
    if (!second) throw new Error("The detached copy has no window");
    const other = second.page;
    const movedTab = other.locator(`[data-tab-id="${id}"]`);
    const moved = movedTab.getByRole("tab", { name: /Review copy/ });
    await moved.waitFor();
    capture.trace("color", { swatches });
    capture.assert("color", swatches.join("|") === [
      "rgba(0, 0, 0, 0)", "rgb(251, 140, 170)", "rgb(255, 189, 114)", "rgb(100, 220, 182)",
      "rgb(121, 185, 255)", "rgb(187, 152, 255)", "rgb(238, 138, 220)",
    ].join("|") && await tinted(original, "187, 152, 255") && await tinted(moved, "100, 220, 182"));

    await first.activate();
    await original.click();
    await menu(original, "Rename conversation");
    const input = page.getByRole("dialog", { name: "Rename" }).getByRole("textbox");
    capture.assert("title", await input.inputValue() === source.label && await input.isEditable());
    await input.fill("Fleet review");
    await input.press("Enter");
    await tab(page, "Fleet review").waitFor();
    await page.waitForFunction(() => document.title.includes("Fleet review"));
    await tab(page, "Inbox").click();
    await inbox.filter({ hasText: "Fleet review" }).waitFor();
    capture.assert("authoritative", (await service.calls(method)).length === 1 && await moved.isVisible());
    await service.failNext(method, "title refused");
    await menu(tab(page, "Fleet review"), "Rename conversation");
    await input.fill("Rejected");
    await input.press("Enter");
    await page.locator(".rename-note").filter({ hasText: "title refused" }).waitFor();
    capture.assert("refusal", await input.inputValue() === "Rejected" && await inbox.innerText() === "Fleet review");
    await input.press("Escape");
    await service.seed([{ ...source, label: "External" }]);
    await tab(page, "External").waitFor();
    await inbox.filter({ hasText: "External" }).waitFor();
    capture.assert("external", await moved.isVisible() && await tinted(moved, "100, 220, 182"));
    await second.activate();
    await label(moved, "");
    const following = tab(other, "External");
    await following.waitFor();
    await other.waitForFunction(() => document.title.includes("External"));
    capture.assert("clear", await following.isVisible() && !(await moved.isVisible()));
    await label(following, "Review copy");
    await menu(moved, "Pin tab");
    await other.getByRole("tablist", { name: "Pinned tabs" }).getByRole("tab", { name: /Review copy/ }).waitFor();
    capture.assert("pin", await tinted(moved, "100, 220, 182"));
    const attention = movedTab.getByLabel("Needs attention");
    capture.assert("attention", await attention.isVisible() &&
      await attention.evaluate(el => getComputedStyle(el).backgroundColor !== "rgb(100, 220, 182)"));
    await menu(moved, "Unpin tab");
    await menu(moved, "Duplicate tab");
    await menu(moved, "Close tab");
    await moved.waitFor({ state: "hidden" });
    await other.getByRole("button", { name: "Undo close", exact: true }).click();
    await moved.waitFor();
    capture.assert("reopen", await tinted(moved, "100, 220, 182") && await tinted(tab(page, "External"), "187, 152, 255"));
  },
};
