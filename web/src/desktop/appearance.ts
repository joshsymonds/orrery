import type { Pane } from "./contracts";

type Background = Pick<Pane, "source" | "opacity">;
const key = "vada.desktop.background";
// An empty tint inherits the theme’s surface token.
const initial = {source:"desktop", opacity:0.8, tint:""} as const;

export function validTint(value: unknown): value is string {
  return typeof value === "string" && /^#[0-9a-f]{6}$/i.test(value);
}

// The installed host has a closed pane schema. Keep the renderer preference
// with the profile's other appearance settings, keyed by stable pane ID.
export function paneTint(id: string) {
  try {
    const value = window.localStorage.getItem(key + "." + id);
    if (validTint(value)) return value;
  } catch { /* The profile may disallow storage. */ }
  return "";
}

export function saveTint(id: string, tint: string) {
  if (tint && !validTint(tint)) return false;
  try {
    if (!tint) window.localStorage.removeItem(key + "." + id);
    else window.localStorage.setItem(key + "." + id, tint);
    window.vadaDesktop?.flushStorage?.();
    return true;
  } catch { return false; }
}

export function defaultBackground(): Background & {tint: string} {
  try {
    const value = JSON.parse(window.localStorage.getItem(key) ?? "null");
    if (value && ["desktop", "solid"].includes(value.source) &&
        typeof value.opacity === "number" && value.opacity >= 0 && value.opacity <= 1) {
      return {source:value.source, opacity:value.opacity, tint:validTint(value.tint) ? value.tint : ""};
    }
  } catch { /* A disabled or unreadable store uses the initial tint. */ }
  return initial;
}

export function saveBackground({source, opacity}: Background, tint: string) {
  try {
    window.localStorage.setItem(key, JSON.stringify({source, opacity, tint}));
    window.vadaDesktop?.flushStorage?.();
    return true;
  } catch { return false; }
}

export function showBackground(id: string) {
  const menu = document.getElementById("background-" + id);
  if (!menu) return;
  const bounds = menu.closest(".desktop-panel")!.getBoundingClientRect();
  menu.style.right = Math.max(8, innerWidth - bounds.right + 8) + "px";
  menu.style.top = bounds.top + 6 + "px";
  menu.showPopover();
}
