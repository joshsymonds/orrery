import type { Pane } from "./contracts";

type Background = Pick<Pane, "source" | "opacity">;
const key = "orrery.desktop.background";
const initial: Background = {source:"desktop", opacity:0.8};

export function defaultBackground(): Background {
  try {
    const value = JSON.parse(window.localStorage.getItem(key) ?? "null");
    if (value && ["desktop", "solid", "field"].includes(value.source) &&
        typeof value.opacity === "number" && value.opacity >= 0 && value.opacity <= 1) {
      return {source:value.source, opacity:value.opacity};
    }
  } catch { /* A disabled or unreadable store uses the initial tint. */ }
  return initial;
}

export function saveBackground({source, opacity}: Background) {
  try {
    window.localStorage.setItem(key, JSON.stringify({source, opacity}));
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
