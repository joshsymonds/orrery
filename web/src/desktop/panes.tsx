import type { DesktopSession, ViewContext } from "./context";
import type { Pane } from "./contracts";

export function sources(session?: DesktopSession, alpha = false): Pane["source"][] {
  const available: Pane["source"][] = ["solid"];
  if (session && alpha) available.push("desktop");
  if (session?.magnum?.field) available.push("field");
  return available;
}

export function renderPaneContent(_props: { view: ViewContext }) {
  return null;
}
