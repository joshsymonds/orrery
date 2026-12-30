import { useLayoutEffect, useRef, useState } from "preact/hooks";
import { memo } from "preact/compat";
import type { ComponentChildren, ComponentType } from "preact";
import { rowsFrom, type Row } from "../rows";
import { DesktopContext, type AppInputs, type ViewContext } from "./context";
import { durableSession, rowTarget } from "./contracts";
import { selectedOwner, type ReaderFocus } from "./focus";
import { restoreConversation, selected } from "./restore";

type LivePage = ComponentType<AppInputs & { focus: ReaderFocus }>;

// A mounted VNode links back to the workspace it was rendered into. Reusing
// the VNode itself in a hidden tab pins that workspace and its old siblings.
// Skip the update at the component boundary so Preact reparents the live tree.
const PanePage = memo(({ children }: {
  children: ComponentChildren;
  visible: boolean;
  suspended?: boolean;
  clients: AppInputs["clients"];
  Page: LivePage;
  focus: ReaderFocus;
}) => <>{children}</>, (before, after) =>
  !before.visible && !after.visible && before.suspended === after.suspended && before.clients === after.clients &&
  before.Page === after.Page && before.focus === after.focus);

export function renderRetained(view: ViewContext, app: AppInputs, Page: LivePage, focus: ReaderFocus) {
  return <Retained view={view} app={app} Page={Page} focus={focus} />;
}

// Only the canonical Shipper may still be listed. Verify a saved address
// before mounting its composer. Hand the reader the same watch, including
// its first snapshot, so no second reset or gap is needed.
function useUnlistedShipper(clients: AppInputs["clients"], id?: string) {
  const [verified, setVerified] = useState<{
    source: AppInputs["clients"]; clients: AppInputs["clients"]; row: Row;
  }>();
  const [attempt, retry] = useState(0);
  useLayoutEffect(() => {
    setVerified(undefined);
    if (!id) return;
    const controller = new AbortController();
    const { signal } = controller;
    const check = async () => {
      const stream = clients.sessions.watchConversation({ id }, { signal })[Symbol.asyncIterator]();
      const first = await stream.next();
      const session = !first.done && first.value.state?.session;
      if (signal.aborted || !session || session.id !== id || session.serviceRole !== "shipper") {
        controller.abort();
        await stream.return?.();
        return;
      }
      let claimed = false;
      const watchConversation: typeof clients.sessions.watchConversation = async function* (request, options) {
        if (claimed || request.id !== id || request.after) {
          yield* clients.sessions.watchConversation(request, options);
          return;
        }
        claimed = true;
        options?.signal?.addEventListener("abort", () => controller.abort(), { once: true });
        try {
          yield first.value;
          yield* { [Symbol.asyncIterator]: () => stream };
        } finally {
          controller.abort();
        }
      };
      setVerified({ source: clients, row: rowsFrom([], [], [session])[0],
        clients: { ...clients, sessions: { ...clients.sessions, watchConversation } } });
    };
    void check().catch(() => controller.abort());
    return () => controller.abort();
  }, [clients, id, attempt]);
  const restored = verified?.source === clients && verified.row.id === id ? verified : undefined;
  return { restored, retry: () => retry(n => n + 1) };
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
  const unlisted = resolution.availability === "missing" && target.kind === "session" ? target.session : undefined;
  // A mapping change retires a Shipper from the list while its original
  // address and conversation watch remain valid. Keep that reader mounted.
  const listed = resolution.availability === "ready" ? resolution.row : undefined;
  const previous = useRef<{ clients: AppInputs["clients"]; row: Row }>();
  const retained = previous.current?.clients === app.clients && previous.current.row.id === unlisted
    ? previous.current.row : undefined;
  const { restored, retry } = useUnlistedShipper(app.clients, retained ? undefined : unlisted);
  const clients = restored?.clients ?? app.clients;
  const row = invalid === app.rows ? null : listed ?? retained ?? restored?.row;
  useLayoutEffect(() => {
    previous.current = row?.serviceRole === "shipper" && listed ? { clients: app.clients, row }
      : retained && row ? previous.current : undefined;
  });
  useLayoutEffect(() => {
    if (!row && (target.kind === "session" || target.kind === "pane")) {
      focus.update(selectedOwner(view), durableSession(target) ?? JSON.stringify(target), null, undefined, false);
    }
  });
  const unlistedRow = !listed && row ? row : undefined;
  useLayoutEffect(() => {
    if (unlistedRow) return view.registerUnlisted?.(pane.id, unlistedRow);
  }, [view.registerUnlisted, pane.id, unlistedRow]);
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
  // A hidden page keeps its stream, local state and DOM. Do not fan every
  // clock tick, list refresh and unrelated tab change through its entire tree.
  // Resolve identity above on every draw so replacement or removal still
  // tears down the old stream. Reapply all current inputs on selection.
  const identity = JSON.stringify([tab.copy, pane.id, durableSession(target), row?.key]);
  const page = (
    <PanePage key={identity} visible={visible} suspended={app.suspended} clients={clients} Page={Page} focus={focus}>
      <DesktopContext.Provider value={live}>
        <Page
          {...app} clients={clients} focus={focus} onTargetChanged={() => {
            invalidate(latest.current.rows);
            latest.current.onRetry?.();
          }} address={address} onAddress={active ? view.history.onAddress : undefined}
          onViewing={active ? app.onViewing : undefined} restoredRow={row ?? undefined} />
      </DesktopContext.Provider>
    </PanePage>
  );
  return (
    <div hidden={!visible} style={{ display: "contents" }}
      ref={node => { if (node) node.inert = !visible; }} data-retained={pane.id}>
      {row || target.kind === "inbox" ? page :
        <section role="status">
          {resolution.availability === "pending" ? "Looking for conversation…" : "Conversation unavailable"}
          <button type="button" onClick={() => { retry(); app.onRetry?.(); }}>Try again</button>
          {pane.draft && <textarea readOnly value={pane.draft} aria-label="Saved draft" />}
        </section>}
    </div>
  );
}
