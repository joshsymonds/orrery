import type { FieldChat, Square } from "./types";

export const pitch = 30;

export function cellAt(
  rect: Pick<DOMRect, "left" | "top" | "width" | "height">,
  camera: Square, clientX: number, clientY: number,
): Square {
  const snap = (n: number) => Math.round(n / pitch) * pitch || 0;
  return {
    x: snap(clientX - rect.left - rect.width / 2 + camera.x),
    y: snap(clientY - rect.top - rect.height / 2 + camera.y),
  };
}

export function eligible(chat: FieldChat): chat is FieldChat & { sessionId: string } {
  return !!chat.sessionId && !chat.archived && !chat.unavailable;
}

export interface Marker {
  chat: FieldChat;
  square: Square;
  badge?: number;
}

// Director contacts are a responsive layout, separate from user-picked world coordinates.
// Skip occupied cells, including a session whose row hasn't arrived since reconnecting.
export function markers(
  chats: readonly FieldChat[], places: ReadonlyMap<string, Square>, width: number, height: number,
) {
  const used = new Set(Array.from(places.values(), p => p.x + "," + p.y));
  const result: Marker[] = [];
  const shown = new Set<string>();
  const gap = Math.max(90, Math.min(150, Math.floor(height / 4 / pitch) * pitch));
  let contact = 0;
  let slot = 0;
  for (const chat of chats) {
    if (!eligible(chat)) continue;
    // A saved conversation can acquire one or more Director bindings. Use
    // its square once, and give additional Designs their own contact slots.
    const saved = places.get(chat.sessionId);
    if (saved && !shown.has(chat.sessionId)) {
      shown.add(chat.sessionId);
      result.push({ chat, square: saved, badge: chat.director ? contact++ : undefined });
      continue;
    }
    if (!chat.director) continue;
    for (;;) {
      const i = slot++;
      const square = width <= 760
        ? { x: -90, y: (i - 1) * gap }
        : { x: i % 2 ? 120 : -330, y: (i - 1) * 150 };
      const key = square.x + "," + square.y;
      if (used.has(key)) continue;
      used.add(key);
      result.push({ chat, square, badge: contact++ });
      break;
    }
  }
  return markerIndex(result, used);
}

// Index once per inventory update. Panning visits only tiles intersecting
// the viewport, with room for the label, reversed label and focus outline.
function markerIndex(points: Marker[], used: Set<string>) {
  const tile = (v: number) => Math.floor(v / (16 * pitch));
  const tiles = new Map<string, Marker[]>();
  const entries = new Map<string, Marker>();
  for (const point of points) {
    const key = tile(point.square.x) + "," + tile(point.square.y);
    const bucket = tiles.get(key) ?? [];
    bucket.push(point);
    tiles.set(key, bucket);
    entries.set(point.chat.id, point);
  }
  function visible(origin: Square, width: number, height: number) {
    const result: Marker[] = [];
    const margin = 9 * pitch; // Include one marker beyond the edges during a pan.
    const left = -origin.x - margin;
    const right = width - origin.x + margin;
    const top = -origin.y - margin;
    const bottom = height - origin.y + margin;
    for (let y = tile(top); y <= tile(bottom); y++) {
      for (let x = tile(left); x <= tile(right); x++) {
        for (const point of tiles.get(x + "," + y) ?? []) {
          const p = point.square;
          if (p.x >= left && p.x <= right && p.y >= top && p.y <= bottom) result.push(point);
        }
      }
    }
    return result;
  }
  const occupied = (p: Square) => used.has(p.x + "," + p.y);
  return { entries, visible, occupied };
}

// Grow in rectangular rings, starting with a central column on narrow panes.
// Leave room for a two-line label to the right of each seal.
const columnWidth = 11 * pitch;
const rowHeight = 4 * pitch;
const inset = 3 * pitch;
function* slots(): Generator<Square, never> {
  yield { x: -inset, y: 0 };
  for (let ring = 1; ; ring++) {
    for (let row = ring * 2 - 1; row <= ring * 2; row++) {
      for (let col = 1 - ring; col < ring; col++) {
        const x = col * columnWidth - inset;
        yield { x, y: -row * rowHeight };
        yield { x, y: row * rowHeight };
      }
    }
    for (let row = -ring * 2; row <= ring * 2; row++) {
      const y = row * rowHeight;
      yield { x: ring * columnWidth - inset, y };
      yield { x: -ring * columnWidth - inset, y };
    }
  }
}

// Automatic slots are derived, never claimed. Both windows can see a new
// session before the user's square commits. Always give the receipt priority.
export interface DesktopLayout {
  automatic: ReadonlyMap<string, Square>;
  places: ReadonlyMap<string, Square>;
  bindings: ReadonlyMap<string, string>;
}
type DesktopIndex = ReturnType<typeof markerIndex> & { layout: DesktopLayout };

function samePlaces(a: ReadonlyMap<string, Square>, b: ReadonlyMap<string, Square>) {
  if (a === b) return true;
  if (a.size !== b.size) return false;
  for (const [session, square] of a) {
    const other = b.get(session);
    if (other?.x !== square.x || other.y !== square.y) return false;
  }
  return true;
}

// Each mounted desktop board owns its index. Refresh the payloads in place
// on a clock tick or status change, without sorting or rebuilding tiles.
export function desktopMarkers(
  chats: readonly FieldChat[], places: ReadonlyMap<string, Square>, previous?: DesktopIndex | DesktopLayout,
): DesktopIndex {
  const active = chats.filter(c => c.id && !c.archived && !c.unavailable);
  if (previous && "entries" in previous && previous.entries.size === active.length && samePlaces(places, previous.layout.places) &&
      active.every(chat => {
        const old = previous.entries.get(chat.id)?.chat;
        return old && old.sessionId === chat.sessionId && old.director === chat.director;
      })) {
    for (const chat of active) previous.entries.get(chat.id)!.chat = chat;
    return previous;
  }
  const layout = previous && "layout" in previous ? previous.layout : previous;
  active.sort((a, b) => a.id < b.id ? -1 : a.id > b.id ? 1 : 0);
  // Several Designs can share one session. Keep the binding that was
  // already using its saved square as long as that binding survives.
  const bindings = new Map<string, string>();
  for (const { id, sessionId } of active) {
    if (!sessionId || !places.has(sessionId)) continue;
    if (!bindings.has(sessionId) || layout?.bindings.get(sessionId) === id) bindings.set(sessionId, id);
  }
  const used = new Set<string>();
  const blocked = new Set<string>();
  for (const [session, { x, y }] of places) {
    used.add(x + "," + y);
    // An absent owner reserves its exact cell but has no seal to protect.
    if (!bindings.has(session)) continue;
    const col = (x + inset) / columnWidth;
    const row = y / rowHeight;
    for (const i of [Math.floor(col), Math.ceil(col)]) {
      for (const j of [Math.floor(row), Math.ceil(row)]) {
        blocked.add((i * columnWidth - inset) + "," + j * rowHeight);
      }
    }
  }
  // Claim surviving slots before filling holes, even when a new entry
  // sorts first. Only a competing reservation can evict a survivor.
  const automatic = new Map<string, Square>();
  const saved = (chat: FieldChat) => chat.sessionId && bindings.get(chat.sessionId) === chat.id
    ? places.get(chat.sessionId) : undefined;
  for (const chat of active) {
    if (saved(chat)) continue;
    const old = layout?.automatic.get(chat.id);
    if (!old) continue;
    const key = old.x + "," + old.y;
    if (blocked.has(key) || used.has(key)) continue;
    automatic.set(chat.id, old);
    used.add(key);
  }
  const free = slots();
  let contact = 0;
  const result = active.map(chat => {
    let square = saved(chat) ?? automatic.get(chat.id);
    if (!square) {
      let key: string;
      do {
        square = free.next().value;
        key = square.x + "," + square.y;
      } while (blocked.has(key) || used.has(key));
      used.add(key);
      automatic.set(chat.id, square);
    }
    return { chat, square, badge: chat.director ? contact++ : undefined };
  });
  return { ...markerIndex(result, used), layout: { automatic, places, bindings } };
}
