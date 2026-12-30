import assert from "node:assert/strict";
import { test } from "node:test";
import { cellAt, markers } from "./grid";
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
  const before = markers(chats, places, 390, 730);
  assert.equal(before.length, 2);
  assert.notDeepEqual(before[0].square, before[1].square);
  for (const width of [390, 1400]) {
    assert.deepEqual(markers(chats, places, width, 600).find(m => m.chat.id === "entry")?.square, places.get("saved"));
  }
  for (const stale of [{ archived: true }, { sessionId: "" }, { sessionId: "new" }, { unavailable: "Gone" }]) {
    assert.deepEqual(markers([{ ...chat, ...stale }], places, 390, 730), []);
  }
});

test("camera is local to a principal and an opaque project", async () => {
  const win = installTestDom();
  try {
    const p = { x: -60, y: 71.5 };
    saveCamera("a:b", "c", p);
    assert.deepEqual(readCamera("a:b", "c"), p);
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
