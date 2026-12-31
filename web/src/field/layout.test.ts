import assert from "node:assert/strict";
import { test } from "node:test";
import { desktopMarkers } from "./grid";

const chats = Array.from({ length: 100 }, (_, i) => ({
  id: "entry" + i, sessionId: "session" + i, title: "Same", preview: "",
}));

test("adding, removing and placing a conversation preserves unrelated automatic squares", () => {
  const before = desktopMarkers(chats, new Map());
  const added = { ...chats[0], id: "a", sessionId: "new" };
  const after = desktopMarkers([added, ...chats], new Map(), before);
  for (const [id, marker] of before.entries) assert.deepEqual(after.entries.get(id)?.square, marker.square);
  const saved = after.entries.get("entry2")!.square;
  const placed = desktopMarkers(chats.slice(1), new Map([["session1", saved]]), after);
  assert.deepEqual(placed.entries.get("entry1")?.square, saved);
  assert.equal(new Set([...placed.entries.values()].map(m => JSON.stringify(m.square))).size, 99);
  for (const { id } of chats.slice(3)) {
    assert.deepEqual(placed.entries.get(id)?.square, before.entries.get(id)?.square);
  }
});

test("a fresh inventory with the same bindings reuses geometry while showing current status", () => {
  const before = desktopMarkers(chats, new Map());
  const after = desktopMarkers(chats.map(c => ({ ...c, unread: true })), new Map(), before);
  assert.ok(before.visible === after.visible);
  assert.equal(after.entries.get("entry1")?.chat.unread, true);
});

test("adding a Director binding cannot take the existing binding's saved square", () => {
  const first = { ...chats[0], director: true };
  const saved = { x: 60, y: 30 };
  const places = new Map([[first.sessionId, saved]]);
  const before = desktopMarkers([first], places);
  const other = { ...first, id: "a" };
  const after = desktopMarkers([other, first], places, before);
  assert.deepEqual(after.entries.get(first.id)?.square, saved);
  assert.notDeepEqual(after.entries.get(other.id)?.square, saved);
});

test("absent reservations leave room for a centered conversation on a 540 × 360 Field", () => {
  const places = new Map([
    ["north", { x: 210, y: -90 }],
    ["south", { x: 210, y: 90 }],
  ]);
  const chat = chats[0];
  const alone = desktopMarkers([chat], places);
  for (const square of places.values()) assert.ok(alone.occupied(square));
  const center = { x: -90, y: 0 };
  assert.deepEqual(alone.entries.get(chat.id)?.square, center);

  // Once an owner returns, leave clearance for the saved marker again.
  const owner = { ...chat, id: "owner", sessionId: "north" };
  const together = desktopMarkers([chat, owner], places, alone);
  assert.deepEqual(together.entries.get(owner.id)?.square, places.get("north"));
  assert.notDeepEqual(together.entries.get(chat.id)?.square, center);
});
