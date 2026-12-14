import assert from "node:assert/strict";
import { act } from "preact/test-utils";

// Drive the same controls a reader uses. Each click lets the next render settle.
async function click(target: HTMLElement | undefined | null, name: string): Promise<void> {
  assert.ok(target, "missing " + name);
  await act(() => target.click());
}

export function control(selector: string): Promise<void> {
  return click(document.querySelector<HTMLElement>(selector), selector);
}

export function rowAt(offset: number | "first" | "last"): Promise<void> {
  const rows = [...document.querySelectorAll<HTMLElement>(".list .row[data-key]:not(.standin)")];
  const current = rows.findIndex((row) => row.classList.contains("cur"));
  const index = offset === "first" ? 0 : offset === "last" ? rows.length - 1 : current + offset;
  return click(rows[index], "row " + index);
}

export async function togglePin(): Promise<void> {
  const back = document.querySelector<HTMLButtonElement>(".pinned:not([hidden]) button.back");
  if (back) return click(back, "close pinned reader");
  await control(".read:not(.pinned) button.more");
  return menuItem("Pin beside conversation");
}

export function menuItem(name: string): Promise<void> {
  const items = [...document.querySelectorAll<HTMLElement>(".head-menu button, .inbox-foot button")];
  return click(items.find((item) => item.textContent?.trim() === name), name);
}

export async function markSeen(): Promise<void> {
  await control(".read:not(.pinned) button.more");
  await menuItem("Mark seen");
}

export function answer(index: number): Promise<void> {
  const options = [...document.querySelectorAll<HTMLElement>(".read:not(.pinned) .ask .opts button.opt")].filter((el) => !el.closest(".now-block"));
  return click(options[index - 1], "option " + index);
}
