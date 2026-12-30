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
