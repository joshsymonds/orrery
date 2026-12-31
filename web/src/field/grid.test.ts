import assert from "node:assert/strict";
import { test } from "node:test";
import { cellAt, desktopMarkers, markers } from "./grid";
import { placeSession, readCamera, saveCamera } from "./places";
import { installTestDom, removeTestDom } from "../testdom";

test("cell centers use world space after a fractional pan and a phone header offset", () => {
  const rect = { left: 10, top: 55, width: 390, height: 730 };
  const center = { x: -74.5, y: 35 };
  assert.deepEqual(cellAt(rect, center, 339.5, 473), { x: 60, y: 90 });
  assert.deepEqual(cellAt(rect, center, 264, 370), { x: -30, y: 0 });
});

test("durable placements stay put through layout changes and never follow a reused pane", () => {
  const places = new Map([["saved", { x: -90, y: -150 }]]);
  const chat = { id: "entry", title: "Same", preview: "Answer", sessionId: "saved" };
  const director = { ...chat, id: "design", director: true, sessionId: "active" };
  const chats = [director, chat, { ...chat, id: "other", sessionId: "other" }];
  const before = [...markers(chats, places, 390, 730).entries.values()];
  assert.equal(before.length, 2);
  assert.notDeepEqual(before[0].square, before[1].square);
  for (const width of [390, 1400]) {
    assert.deepEqual(markers(chats, places, width, 600).entries.get("entry")?.square, places.get("saved"));
  }
  for (const stale of [{ archived: true }, { sessionId: "" }, { sessionId: "new" }, { unavailable: "Gone" }]) {
    const grid = markers([{ ...chat, ...stale }], places, 390, 730);
    assert.equal(grid.entries.size, 0);
    assert.ok(grid.occupied(places.get("saved")!));
  }
});

test("camera is local to a principal and an opaque project", async () => {
  const win = installTestDom();
  try {
    const p = { x: -60, y: 71.5 };
    saveCamera("a:b", "c", p);
    assert.deepEqual(readCamera("a:b", "c"), p);
    assert.deepEqual(readCamera("a", "c"), { x: 0, y: 0 });
    assert.deepEqual(readCamera("a", "b:c"), { x: 0, y: 0 });
    assert.deepEqual(readCamera("a:b", "d"), { x: 0, y: 0 });
  } finally {
    await removeTestDom(win);
  }
});

test("empty principal, unconfirmed session, changed project or invalid cell cannot commit", async () => {
  const square = { x: 60, y: 90 };
  const target = { projectId: "a", sessionId: "s" };
  assert.equal(await placeSession("", "a", target, square), "mismatch");
  assert.equal(await placeSession("user", "a", { ...target, sessionId: "" }, square), "mismatch");
  assert.equal(await placeSession("user", "b", target, square), "mismatch");
  assert.equal(await placeSession("user", "a", target, { x: 15, y: 90 }), "mismatch");
});

test("a saved session keeps its square when it becomes a Director with multiple Designs", () => {
  const first = { id: "design", sessionId: "s", title: "One", preview: "", director: true };
  const other = { ...first, id: "second", title: "Two" };
  const saved = { x: 0, y: 0 };
  const points = [...markers([first, other], new Map([["s", saved]]), 1400, 800).entries.values()];
  assert.deepEqual(points.map(p => p.chat.id), ["design", "second"]);
  assert.deepEqual(points[0].square, saved);
  assert.notDeepEqual(points[1].square, saved);
});

test("desktop fits all live entries around reservations independent of list order and activity", () => {
  const chats = Array.from({ length: 100 }, (_, i) => ({
    id: "entry" + i, sessionId: i ? "session" + i : undefined, title: "Same", preview: "",
  }));
  const first = desktopMarkers(chats, new Map()).entries;
  const absent = first.get("entry0")!.square;
  const saved = first.get("entry2")!.square;
  const places = new Map([["absent", { ...absent }], ["session1", { ...saved }]]);
  const grid = desktopMarkers([...chats, { ...chats[0], id: "old", archived: true },
    { ...chats[0], id: "stale", unavailable: "Disconnected" }], places);
  assert.equal(grid.entries.size, 100);
  assert.deepEqual(grid.entries.get("entry1")?.square, saved);
  assert.ok(grid.occupied(absent));
  const squares = [absent, ...Array.from(grid.entries.values(), p => p.square)];
  assert.equal(new Set(squares.map(({ x, y }) => JSON.stringify([x, y]))).size, 101);
  const updated = desktopMarkers(chats.reverse().map(c => ({ ...c, title: "New", unread: true })), places);
  for (const [id, point] of grid.entries) {
    assert.deepEqual(updated.entries.get(id)?.square, point.square);
    assert.equal(updated.entries.get(id)?.chat.unread, true);
  }
  assert.deepEqual(places, new Map([["absent", absent], ["session1", saved]]));
});
