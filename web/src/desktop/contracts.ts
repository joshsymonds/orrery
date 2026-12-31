import type { Row } from "../rows";

export const appId = "io.github.joshsymonds.Vada";
export const version = 1;

// IPC and disk share closed JSON shapes. Infer the public types from the same
// guards so extending a union cannot silently bypass validation.
type Guard<T> = (value: unknown) => value is T;
type Value<G> = G extends Guard<infer T> ? T : never;
function shape<S extends Record<string, Guard<unknown>>>(fields: S): Guard<{ [K in keyof S]: Value<S[K]> }> {
  return (v): v is { [K in keyof S]: Value<S[K]> } =>
    typeof v === "object" && v !== null && Object.getPrototypeOf(v) === Object.prototype &&
    Object.keys(v).length === Object.keys(fields).length &&
    Object.entries(fields).every(([key, check]) => Object.hasOwn(v, key) && check(Reflect.get(v, key)));
}
function either<G extends Guard<unknown>[]>(...guards: G): Guard<Value<G[number]>> {
  return (v): v is Value<G[number]> => guards.some(check => check(v));
}
function one<const T extends (string | number | null)[]>(...options: T): Guard<T[number]> {
  return (v): v is T[number] => options.some(option => option === v);
}
function array<T>(check: Guard<T>): Guard<T[]> {
  return (v): v is T[] => Array.isArray(v) && Object.keys(v).length === v.length && v.every(check);
}
const string = (v: unknown): v is string => typeof v === "string";
const id = (v: unknown): v is string => string(v) && v.trim() !== "" && !v.includes("\0");
const number = (v: unknown): v is number => typeof v === "number" && Number.isFinite(v);
const revision = (v: unknown): v is number => number(v) && Number.isSafeInteger(v) && v >= 0;
const fraction = (v: unknown): v is number => number(v) && v >= 0 && v <= 1;
const nullableId = either(id, one(null));
const target = either(
  shape({ kind: one("inbox") }),
  shape({ kind: one("session"), session: id }),
  shape({ kind: one("pane"), host: id, pane: id, session: nullableId }),
);
export type Target = Value<typeof target>;

export function rowTarget(row: Pick<Row, "kind" | "host" | "id" | "archiveId">): Target {
  return row.kind === "pane"
    ? { kind: "pane", host: row.host, pane: row.id, session: row.archiveId || null }
    : { kind: "session", session: row.id };
}

// A bare pane is addressable live but has no durable restore key.
export function durableSession(value: Target): string | null {
  return "session" in value ? value.session : null;
}

const paneFields = {
  id, target, availability: one("pending", "ready", "missing"),
  source: one("desktop", "solid"), opacity: fraction, draft: string,
  anchor: either(one(null), shape({ entry: id, offset: number })),
};
const basePane = shape(paneFields);
// Existing profiles and ordinary drafts have no prompt field. An empty ID
// records a Shipper draft begun without a visible answer.
export type Pane = Value<typeof basePane> & { draftPromptId?: string; draftPendingId?: string };
const pane: Guard<Pane> = either(
  basePane, shape({ ...paneFields, draftPromptId: string }),
  shape({ ...paneFields, draftPendingId: id }),
  shape({ ...paneFields, draftPromptId: string, draftPendingId: id }),
);

export function setPaneDraft(pane: Pane, text: string, observed?: string) {
  delete pane.draftPendingId;
  pane.draft = text;
  if (text && observed !== undefined) pane.draftPromptId = observed;
  else delete pane.draftPromptId;
}

const tabFields = {
  id, copy: id, label: nullableId, accent: nullableId, panes: array(pane),
  selectedPane: id, divider: fraction,
};
const legacyTab = shape(tabFields);
export type Tab = Value<typeof legacyTab> & { owner?: string };
const tab: Guard<Tab> = either(legacyTab,shape({...tabFields,owner:id}));
const windowState = shape({
  id, tabs: array(tab), pins: array(id), selected: nullableId, recent: array(tab),
});
export type WindowState = Value<typeof windowState>;
const identity = { version: one(version), appId: one(appId), service: id, profile: id };
const state = shape({ ...identity, revision, windows: array(windowState) });
export type Workspace = Value<typeof state>;
export type Profile = Pick<Workspace, "service" | "profile">;

function unique(ids: string[]) {
  return new Set(ids).size === ids.length;
}
function matches(value: Profile, config: Profile) {
  return value.service === config.service && value.profile === config.profile;
}
export function validWorkspace(value: unknown, config: Profile): value is Workspace {
  if (!state(value) || !matches(value, config)) return false;
  const tabs = value.windows.flatMap(w => [...w.tabs, ...w.recent]);
  return unique(value.windows.map(w => w.id)) && unique(tabs.map(t => t.id)) &&
    unique(tabs.map(t => t.copy)) && unique(tabs.flatMap(t => t.panes.map(p => p.id))) &&
    value.windows.every(w => {
      const open = new Set(w.tabs.map(t => t.id));
      return (w.selected === null ? !open.size : open.has(w.selected)) &&
        unique(w.pins) && w.pins.every(pin => open.has(pin));
    }) && tabs.every(t => (t.panes.length === 1 || (t.panes.length === 2 && t.divider > 0 && t.divider < 1)) &&
      t.panes.some(p => p.id === t.selectedPane));
}

const capability = one("windows", "title", "transfer", "state", "alpha");
export type Capability = Value<typeof capability>;
const envelope = { ...identity, window: id, request: id };
const transfer = { ...envelope, kind: one("transfer"), transfer: id, tab: id, destination: id, revision };
const offer = { ...envelope, kind: one("offer"), transfer: id, tab: id, source: id };
const live = array(shape({pane:id, identity:id}));
const command = either(
  shape({ ...envelope, kind: one("hello"), requested: array(capability) }),
  shape({ ...envelope, kind: one("create"), newWindow: id }),
  shape({ ...envelope, kind: one("activate", "close") }),
  shape({ ...envelope, kind: one("close"), owner:id }),
  shape({ ...envelope, kind: one("title"), title: string }),
  shape(transfer), shape({...transfer,create:(v):v is true => v === true}),
  shape({...transfer,live}), shape({...transfer,live,create:(v):v is true => v === true}),
  shape({ ...envelope, kind: one("ack"), transfer: id, decision: one("accept", "reject") }),
  // Compare and swap only the sender's window. Cross-window moves commit
  // together in the host after acknowledgement by the destination.
  shape({ ...envelope, kind: one("update"), revision, next: windowState }),
);
export type Command = Value<typeof command>;
const event = either(
  shape({ ...envelope, kind: one("welcome"), capabilities: array(capability) }),
  shape({ ...envelope, kind: one("activated", "deactivated", "closing", "ok", "refused", "conflict") }),
  shape(offer), shape({...offer,live}),
  shape({ ...envelope, kind: one("committed", "cancelled"), transfer: id, revision }),
  shape({ ...envelope, kind: one("snapshot"), state }),
);
export type HostEvent = Value<typeof event>;
export type Scope = Profile & { window: string };
// Derived in main from the current WebContents, frame and authorized device.
// Never deserialize these facts from the renderer.
export type Sender = Scope & { topLevel: boolean; authorized: boolean; origin: string };

export function validCommand(value: unknown, sender: Sender): value is Command {
  if (!sender.authorized || !sender.topLevel || sender.origin !== sender.service ||
      !command(value) || !matches(value, sender) || value.window !== sender.window) return false;
  if (value.kind === "update") {
    return value.next.id === sender.window && validWorkspace({ version, appId, service: sender.service,
      profile: sender.profile, revision: value.revision, windows: [value.next] }, sender);
  }
  return true;
}

export function validEvent(value: unknown, scope: Scope): value is HostEvent {
  return event(value) && matches(value, scope) && value.window === scope.window &&
    (value.kind !== "snapshot" || validWorkspace(value.state, scope));
}

export interface DesktopBridge {
  orderedStartup?: true;
  scope: Scope;
  flushStorage?(): void;
  readPreference?(key:string): string | null;
  writePreference?(key:string, value:string): boolean;
  invoke(command: Command): Promise<HostEvent>;
  subscribe(listener: (event: HostEvent) => void): () => void;
}
