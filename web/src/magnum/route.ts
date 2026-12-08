// The Magnum route: where the alchemical field's window stands, as a typed value that parses from and prints to a URL.
// The round 11 wireframe writes it as a hash, and so does this. The hash is '#', a head, then each extra joined by '+'.
// The head is 'field'; 'design:<id>' or 'epic:<part>', which open a piece at the left; or 'conv:<id>', which opens a
// conversation at the right. An extra is 'conv:<id>', the conversation that steers the piece (the work layout), or
// 'bp:<key>=<value>,…', which holds 'full=1' for the whole window and the keys of a place in the piece's blueprints. A
// project other than orrery's is written first, as 'p:<project>/'. Every id and value is encodeURIComponent'd, so a
// '+', a ',' or a '|' inside one never reads as a separator.

// orreryProject is the project whose addresses are written with no prefix.
export const orreryProject = "orrery";

// A piece is a design, or one of a design's parts.
export type Piece = { kind: "design"; id: string } | { kind: "part"; id: string };

// A note is one pin's note open, with its text when it has some.
export interface Note {
  pin: number;
  text: string | null;
}

// A place is a point in a design's blueprints: the sheet whose track opens, the column the road is at, the groups shown
// opened, a revision, and a pin's note. A key a place does not set is null, or empty for unfold.
export interface Place {
  sheet: string | null;
  at: string | null;
  unfold: string[];
  rev: number | null;
  note: Note | null;
}

// Opened is a piece's pane: the piece, whether the pane is the whole window, and the place in its blueprints.
export interface Opened {
  piece: Piece;
  whole: boolean;
  place: Place;
}

// Layout is what the window shows: the field alone; one pane beside it; a conversation beside it; or a piece and the
// conversation that steers it, with no field.
export type Layout =
  | { kind: "field" }
  | { kind: "pane"; opened: Opened }
  | { kind: "conv"; conv: string }
  | { kind: "work"; opened: Opened; conv: string };

// MagnumRoute is an address of the field: the project it is in, and its layout.
export interface MagnumRoute {
  project: string;
  layout: Layout;
}

// blankPlace is a place that names nothing.
export function blankPlace(): Place {
  return { sheet: null, at: null, unfold: [], rev: null, note: null };
}

// decoded reads a segment's percent escapes, or is undefined when they are malformed. An empty segment reads as empty.
function decoded(segment: string): string | undefined {
  try {
    return decodeURIComponent(segment);
  } catch {
    return undefined;
  }
}

// name reads an id or a value: decoded, and not empty.
function name(segment: string): string | undefined {
  const value = decoded(segment);
  return value === undefined || value === "" ? undefined : value;
}

// count reads a positive whole number written in digits, such as a revision or a pin's number.
function count(segment: string): number | undefined {
  const value = Number(segment);
  return /^[1-9]\d*$/.test(segment) && Number.isSafeInteger(value) ? value : undefined;
}

// readPiece reads a head that names a piece: a design, or a part.
function readPiece(head: string): Piece | undefined {
  if (head.startsWith("design:")) {
    const id = name(head.slice("design:".length));
    return id === undefined ? undefined : { kind: "design", id };
  }
  if (head.startsWith("epic:")) {
    const id = name(head.slice("epic:".length));
    return id === undefined ? undefined : { kind: "part", id };
  }
  return undefined;
}

// readBp reads the pairs of a 'bp:' extra: 'full=1' for the whole window, and the keys of a place. A pair with no '=',
// a key given twice or not known, a value that does not read, and a 'text' with no note, read as no route.
function readBp(pairs: string): Pick<Opened, "whole" | "place"> | undefined {
  const place = blankPlace();
  const keys = new Set<string>();
  let whole = false;
  let text: string | undefined;
  for (const pair of pairs.split(",")) {
    const equals = pair.indexOf("=");
    if (equals < 0) {
      return undefined;
    }
    const key = pair.slice(0, equals);
    const value = pair.slice(equals + 1);
    if (keys.has(key)) {
      return undefined;
    }
    keys.add(key);
    switch (key) {
      case "full":
        if (value !== "1") {
          return undefined;
        }
        whole = true;
        break;
      case "sheet": {
        const sheet = name(value);
        if (sheet === undefined) {
          return undefined;
        }
        place.sheet = sheet;
        break;
      }
      case "at": {
        const at = name(value);
        if (at === undefined) {
          return undefined;
        }
        place.at = at;
        break;
      }
      case "unfold": {
        const groups: string[] = [];
        for (const segment of value.split("|")) {
          const group = name(segment);
          if (group === undefined) {
            return undefined;
          }
          groups.push(group);
        }
        place.unfold = groups;
        break;
      }
      case "rev": {
        const rev = count(value);
        if (rev === undefined) {
          return undefined;
        }
        place.rev = rev;
        break;
      }
      case "note": {
        const pin = count(value);
        if (pin === undefined) {
          return undefined;
        }
        place.note = { pin, text: null };
        break;
      }
      case "text":
        text = decoded(value);
        if (text === undefined) {
          return undefined;
        }
        break;
      default:
        return undefined;
    }
  }
  if (text !== undefined) {
    if (place.note === null) {
      return undefined;
    }
    place.note.text = text;
  }
  return { whole, place };
}

// readLayout reads the head and the extras after it into a layout. A piece heads every layout but the field and
// a conversation alone; its extras are at most one conversation and one 'bp:' group.
function readLayout(head: string, extras: string[]): Layout | undefined {
  if (head === "field") {
    return extras.length === 0 ? { kind: "field" } : undefined;
  }
  if (head.startsWith("conv:")) {
    const conv = name(head.slice("conv:".length));
    return conv === undefined || extras.length > 0 ? undefined : { kind: "conv", conv };
  }
  const piece = readPiece(head);
  if (piece === undefined) {
    return undefined;
  }
  let conv: string | undefined;
  let focus: Pick<Opened, "whole" | "place"> | undefined;
  for (const extra of extras) {
    if (extra.startsWith("conv:") && conv === undefined) {
      conv = name(extra.slice("conv:".length));
      if (conv === undefined) {
        return undefined;
      }
    } else if (extra.startsWith("bp:") && focus === undefined) {
      focus = readBp(extra.slice("bp:".length));
      if (focus === undefined) {
        return undefined;
      }
    } else {
      return undefined;
    }
  }
  const opened: Opened = { piece, whole: focus?.whole ?? false, place: focus?.place ?? blankPlace() };
  return conv === undefined ? { kind: "pane", opened } : { kind: "work", opened, conv };
}

// parseRoute reads a hash with or without its leading '#'. It returns null for a hash it cannot read: an empty one, an
// unknown head or extra, a value that does not read, or a repeated part.
export function parseRoute(hash: string): MagnumRoute | null {
  const path = hash.startsWith("#") ? hash.slice(1) : hash;
  let project = orreryProject;
  let rest = path;
  if (path.startsWith("p:")) {
    const slash = path.indexOf("/");
    const key = slash < 0 ? undefined : name(path.slice("p:".length, slash));
    if (key === undefined) {
      return null;
    }
    project = key;
    rest = path.slice(slash + 1);
  }
  const [head, ...extras] = rest.split("+");
  const layout = readLayout(head, extras);
  return layout === undefined ? null : { project, layout };
}

// encode writes an id or a value so that no separator of the hash can read inside it.
function encode(value: string): string {
  return encodeURIComponent(value);
}

// formatPiece writes a piece as its head.
function formatPiece(piece: Piece): string {
  return `${piece.kind === "design" ? "design" : "epic"}:${encode(piece.id)}`;
}

// formatBp writes an opened piece's whole-window flag and place as a 'bp:' extra, or as nothing when it names neither.
function formatBp({ whole, place }: Opened): string[] {
  const pairs: string[] = [];
  if (whole) {
    pairs.push("full=1");
  }
  if (place.sheet !== null) {
    pairs.push(`sheet=${encode(place.sheet)}`);
  }
  if (place.at !== null) {
    pairs.push(`at=${encode(place.at)}`);
  }
  if (place.unfold.length > 0) {
    pairs.push(`unfold=${place.unfold.map((group) => encode(group)).join("|")}`);
  }
  if (place.rev !== null) {
    pairs.push(`rev=${place.rev}`);
  }
  if (place.note !== null) {
    pairs.push(`note=${place.note.pin}`);
    if (place.note.text !== null) {
      pairs.push(`text=${encode(place.note.text)}`);
    }
  }
  return pairs.length === 0 ? [] : [`bp:${pairs.join(",")}`];
}

// formatLayout writes a layout as its head and extras.
function formatLayout(layout: Layout): string {
  switch (layout.kind) {
    case "field":
      return "field";
    case "conv":
      return `conv:${encode(layout.conv)}`;
    case "pane":
      return [formatPiece(layout.opened.piece), ...formatBp(layout.opened)].join("+");
    case "work":
      return [formatPiece(layout.opened.piece), `conv:${encode(layout.conv)}`, ...formatBp(layout.opened)].join("+");
  }
}

// formatRoute writes a route as its hash, with the leading '#'. parseRoute reads the result back to the same route.
export function formatRoute(route: MagnumRoute): string {
  const prefix = route.project === orreryProject ? "" : `p:${encode(route.project)}/`;
  return `#${prefix}${formatLayout(route.layout)}`;
}
