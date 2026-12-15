import { blueprint, type BlueprintLive } from "../magnum/blueprint";
import { formatRoute, parseRoute, type MagnumRoute } from "../magnum/route";
import type { MagnumProviders } from "./context";
import type { Pane, Tab } from "./contracts";

// The model owns loading and subscription. A timeline with sheets can use
// this adapter without mounting a second Magnum shell.
export function blueprintTimeline(read: (route: MagnumRoute) => BlueprintLive): MagnumProviders["timeline"] {
  return route => blueprint(read(route));
}

export function destination(route: MagnumRoute, providers: MagnumProviders) {
  switch (route.layout.kind) {
    case "field": return providers.field;
    case "conv": return providers.conversation;
    case "pane": return providers.timeline;
    case "work": return providers.work ?? (providers.conversation && providers.timeline);
  }
}

function target(route: MagnumRoute): Pane["target"] {
  return { kind: "magnum", route: formatRoute(route) };
}

// The Work provider receives the common route and a side-specific pane
// target. A provider can distinguish the two without decoding an opaque id.
export function sidePane(route: MagnumRoute, pane: Pane, left: boolean): Pane {
  const { layout, project } = route;
  if (layout.kind !== "work") return pane;
  return { ...pane, target: target({ project, layout: left ?
    { kind: "pane", opened: layout.opened } : { kind: "conv", conv: layout.conv } }) };
}

// Split Work at navigation time so normal tab moves carry both identities.
// Keep the complete route for a dedicated Work provider.
export function openLayout(tab: Tab, route: MagnumRoute, providers: MagnumProviders, newId: () => string): Tab | null {
  if (!destination(route, providers)) return null;
  function pane(left: boolean): Pane {
    const result: Pane = { id: newId(), target: target(route), availability: "ready", source: "solid",
      opacity: 0.8, anchor: null, draft: "" };
    return providers.work ? result : sidePane(route, result, left);
  }
  const panes = route.layout.kind === "work" ? [pane(true), pane(false)] : [pane(true)];
  return { ...tab, panes, selectedPane: panes[panes.length - 1].id };
}

export function closePane(tab: Tab, id: string): Tab {
  const survivor = tab.panes.find(p => p.id !== id);
  if (tab.panes.length !== 2 || !survivor || !tab.panes.some(p => p.id === id)) return tab;
  const route = survivor.target.kind === "magnum" && parseRoute(survivor.target.route);
  const solo = route ? sidePane(route, survivor, tab.panes[0] === survivor) : survivor;
  return { ...tab, panes: [solo], selectedPane: survivor.id };
}
