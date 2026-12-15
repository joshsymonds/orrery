import { type ComponentProps, h } from "preact";

import { App } from "./app";
import { buildTree } from "./tree";

// Component fixture for the full project tree and its work controls. It lets
// those tests drive the controls directly without adding a work view to the
// application. Inbox and routing tests mount App or start the page itself.
export function ProjectTreeApp(props: Omit<ComponentProps<typeof App>, "listProjects">) {
  const work = props.epics || props.contracts || props.designs;
  return h(App, { ...props, listProjects: work ? buildTree : undefined });
}
