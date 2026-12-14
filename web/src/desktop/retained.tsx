import { useLayoutEffect, useRef, useState } from "preact/hooks";
import type { ComponentType } from "preact";
import { DesktopContext, type AppInputs, type ViewContext } from "./context";
import { durableSession, rowTarget } from "./contracts";
import { selectedOwner, type ReaderFocus } from "./focus";
import { restoreConversation, selected } from "./restore";

type LivePage = ComponentType<AppInputs & { focus: ReaderFocus }>;

export function renderRetained(view: ViewContext, app: AppInputs, Page: LivePage, focus: ReaderFocus) {
  return <Retained view={view} app={app} Page={Page} focus={focus} />;
}

// Keep the live App in the same keyed subtree across selection changes.
// Changing a pane's durable conversation must discard all its local handles.
function Retained({ view, app, Page, focus }: {
  view: ViewContext; app: AppInputs; Page: LivePage; focus: ReaderFocus;
}) {
  const { tab, pane } = view;
  const visible = view.window.selected === tab.id;
  const active = selected(view);
  const target = pane.target;
  const resolution = (view.restore ?? restoreConversation)(pane, app);
  const latest = useRef(app);
  latest.current = app;
  const [invalid, invalidate] = useState<AppInputs["rows"]>();
  const row = resolution.availability === "ready" && invalid !== app.rows ? resolution.row : null;
  useLayoutEffect(() => {
    if (!row && (target.kind === "session" || target.kind === "pane")) {
      focus.update(selectedOwner(view), durableSession(target) ?? JSON.stringify(target), null, undefined, false);
    }
  });
  // Availability and the current live address are observations. Never let
  // yesterday's availability authorize a composer or rewrite its saved key.
  const live: ViewContext = row
    ? { ...view, pane: { ...pane, availability: "ready", target: rowTarget(row) } }
    : view;
  const address = row ? {
    view: row.archived ? "archived" as const : "inbox" as const,
    entry: row.kind === "session" ? { kind: "session" as const, id: row.id }
      : { kind: "pane" as const, host: row.host, pane: row.id },
  } : view.history.address;
  return (
    <div hidden={!visible} style={{ display: visible ? "contents" : "none" }}
      ref={node => { if (node) node.inert = !visible; }} data-retained={pane.id}>
      {row || target.kind === "inbox" ?
        <DesktopContext.Provider value={live}>
          <Page key={JSON.stringify([tab.copy, pane.id, durableSession(target), row?.key])}
            {...app} focus={focus} onTargetChanged={() => {
              invalidate(latest.current.rows);
              latest.current.onRetry?.();
            }} address={address} onAddress={active ? view.history.onAddress : undefined}
            onViewing={active ? app.onViewing : undefined} restoredRow={row ?? undefined} />
        </DesktopContext.Provider> :
        <section role="status">
          {resolution.availability === "pending" ? "Looking for conversation…" : "Conversation unavailable"}
          <button type="button" onClick={app.onRetry}>Try again</button>
          {pane.draft && <textarea readOnly value={pane.draft} aria-label="Saved draft" />}
        </section>}
    </div>
  );
}
