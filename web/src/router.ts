// The pure address of a web page: the view the list shows and the cursor's entry. The hash form is '#/<view>[/<entry>]'. Every id segment is encoded with encodeURIComponent, so a slash inside an id
// travels as %2F and a pane id that holds a percent sign travels with its percent sign escaped.

const VIEWS = ["inbox", "archived"] as const;
export type View = (typeof VIEWS)[number];

export type Entry =
  | { kind: "session"; id: string }
  | { kind: "pane"; host: string; pane: string }
  | { kind: "project"; key: string }
  | { kind: "accounts" }
  | { kind: "hosts" };

export interface Address {
  view: View;
  entry: Entry | null;
}

// The address every unreadable hash parses to.
function inbox(): Address {
  return { view: "inbox", entry: null };
}

function isView(segment: string): segment is View {
  return (VIEWS as readonly string[]).includes(segment);
}

// The view a hash's first segment names. The attention and project orders are the inbox now: their addresses still
// open it, and no address is written in either form.
function viewOf(segment: string): View | undefined {
  if (segment === "attention" || segment === "project") {
    return "inbox";
  }
  return isView(segment) ? segment : undefined;
}

// An id or name segment, decoded once. It is undefined when its percent escapes are malformed or it is empty.
function readValue(segment: string): string | undefined {
  let value: string;
  try {
    value = decodeURIComponent(segment);
  } catch {
    return undefined;
  }
  return value === "" ? undefined : value;
}

// The entry from the segments after the view. It is undefined when the segments name no entry this router knows.
function readEntry(segments: readonly string[]): Entry | undefined {
  const [head, ...values] = segments;
  if (head === "session" && values.length === 1) {
    const id = readValue(values[0]);
    return id === undefined ? undefined : { kind: "session", id };
  }
  if (head === "pane" && values.length === 2) {
    const host = readValue(values[0]);
    const pane = readValue(values[1]);
    return host !== undefined && pane !== undefined ? { kind: "pane", host, pane } : undefined;
  }
  if (head === "project" && values.length === 1) {
    const key = readValue(values[0]);
    return key === undefined ? undefined : { kind: "project", key };
  }
  return undefined;
}

// parseAddress reads a hash with or without its leading '#'. It never throws: a hash it cannot read, such as an empty
// one, an unknown view or kind, a wrong segment count or a malformed percent escape, parses to the inbox with no entry.
export function parseAddress(hash: string): Address {
  const path = hash.startsWith("#") ? hash.slice(1) : hash;
  if (!path.startsWith("/")) {
    return inbox();
  }
  const [viewSegment, ...rest] = path.slice(1).split("/");
  // The accounts page and the hosts view are each one address with no segment after it, and each opens over the inbox.
  if (viewSegment === "accounts") {
    return rest.length === 0 ? { view: "inbox", entry: { kind: "accounts" } } : inbox();
  }
  if (viewSegment === "hosts") {
    return rest.length === 0 ? { view: "inbox", entry: { kind: "hosts" } } : inbox();
  }
  const view = viewOf(viewSegment);
  if (view === undefined) {
    return inbox();
  }
  if (rest.length === 0) {
    return { view, entry: null };
  }
  const entry = readEntry(rest);
  return entry === undefined ? inbox() : { view, entry };
}

function encodeValue(value: string): string {
  return encodeURIComponent(value);
}

// formatAddress writes an address as its hash, with the leading '#'. parseAddress reads the result back to the same
// address. The accounts page and the hosts view are written as '#/accounts' and '#/hosts' whatever the view they are over.
export function formatAddress(address: Address): string {
  const entry = address.entry;
  if (entry?.kind === "accounts") {
    return "#/accounts";
  }
  if (entry?.kind === "hosts") {
    return "#/hosts";
  }
  const segments: string[] = [address.view];
  if (entry !== null) {
    switch (entry.kind) {
      case "session":
        segments.push("session", encodeValue(entry.id));
        break;
      case "pane":
        segments.push("pane", encodeValue(entry.host), encodeValue(entry.pane));
        break;
      case "project":
        segments.push("project", encodeValue(entry.key));
        break;
    }
  }
  return `#/${segments.join("/")}`;
}
