import type { Pane } from "./contracts";
import { readPreference, writePreference } from "./preferences";

type Background = Pick<Pane, "source" | "opacity">;
const key = "vada.desktop.background";
// An empty tint inherits the theme’s surface token.
const initial = {source:"desktop", opacity:0.8, tint:""} as const;

export function validTint(value: unknown): value is string {
  return typeof value === "string" && /^#[0-9a-f]{6}$/i.test(value);
}

export function paneTint(id: string) {
  const value = readPreference(key + "." + id);
  return validTint(value) ? value : "";
}

export function saveTint(id: string, tint: string) {
  if (tint && !validTint(tint)) return false;
  return writePreference(key + "." + id, tint);
}

export function defaultBackground(): Background & {tint: string} {
  try {
    const value = JSON.parse(readPreference(key) ?? "null");
    if (value && ["desktop", "solid"].includes(value.source) &&
        typeof value.opacity === "number" && value.opacity >= 0 && value.opacity <= 1) {
      return {source:value.source, opacity:value.opacity, tint:validTint(value.tint) ? value.tint : ""};
    }
  } catch { /* A disabled or unreadable store uses the initial tint. */ }
  return initial;
}

export function saveBackground({source, opacity}: Background, tint: string) {
  return writePreference(key, JSON.stringify({source, opacity, tint}));
}

export function showBackground(id: string) {
  const menu = document.getElementById("background-" + id);
  if (!menu) return;
  const bounds = menu.closest(".desktop-panel")!.getBoundingClientRect();
  menu.style.right = Math.max(8, innerWidth - bounds.right + 8) + "px";
  menu.style.top = bounds.top + 6 + "px";
  menu.showPopover();
}
