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
): Marker[] {
  const used = new Set(Array.from(places.values(), p => p.x + "," + p.y));
  const result: Marker[] = [];
  const gap = Math.max(90, Math.min(150, Math.floor(height / 4 / pitch) * pitch));
  let contact = 0;
  let slot = 0;
  for (const chat of chats) {
    if (!eligible(chat)) continue;
    if (!chat.director) {
      const square = places.get(chat.sessionId);
      if (square) result.push({ chat, square });
      continue;
    }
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
  return result;
}
