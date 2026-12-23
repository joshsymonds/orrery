import assert from "node:assert/strict";
import { test } from "node:test";

import { listHolds } from "./listholds";
import type { Address, Entry, View } from "./router";
import type { Row } from "./rows";

const views: View[] = ["inbox", "archived"];

// at is the address of view with entry.
function at(view: View, entry: Entry | null): Address {
  return { view, entry };
}

// rowOf is a pane or session row, archived or not, on host. Only the fields listHolds reads carry a meaning here.
function rowOf(kind: Row["kind"], id: string, archived: boolean, host = "box"): Row {
  return {
    putOff: false,
    tool: "",
    key: `${kind}:${host}:${id}`,
    id,
    archiveId: id,
    kind,
    label: "",
    project: "",
    host,
    state: "done",
    summary: "",
    question: "",
    questionHash: "",
    changed: 0,
    seen: 0,
    unseen: false,
    archived,
    archiveKind: "session",
  };
}

test("HashRoute: an address with no entry holds under every view", () => {
  for (const view of views) {
    assert.equal(listHolds(at(view, null), []), true, `${view} did not hold an address with no entry`);
  }
});

test("HashRoute: a session holds under the inbox when its row is not archived", () => {
  const rows = [rowOf("session", "s1", false)];
  const session: Entry = { kind: "session", id: "s1" };
  assert.equal(listHolds(at("inbox", session), rows), true);
});

test("HashRoute: a session under the inbox does not hold when its row is archived", () => {
  const rows = [rowOf("session", "s1", true)];
  const session: Entry = { kind: "session", id: "s1" };
  assert.equal(listHolds(at("inbox", session), rows), false);
});

test("HashRoute: a session holds under archived only when its row is archived", () => {
  const session: Entry = { kind: "session", id: "s1" };
  assert.equal(listHolds(at("archived", session), [rowOf("session", "s1", true)]), true);
  assert.equal(listHolds(at("archived", session), [rowOf("session", "s1", false)]), false);
});

test("HashRoute: a pane holds by its host and pane id, under the line its archive state gives", () => {
  const pane: Entry = { kind: "pane", host: "box", pane: "%3" };
  assert.equal(listHolds(at("inbox", pane), [rowOf("pane", "%3", false)]), true);
  assert.equal(listHolds(at("inbox", pane), [rowOf("pane", "%3", true)]), false);
  assert.equal(listHolds(at("archived", pane), [rowOf("pane", "%3", true)]), true);
  assert.equal(listHolds(at("archived", pane), [rowOf("pane", "%3", false)]), false);
  assert.equal(
    listHolds(at("inbox", pane), [rowOf("pane", "%3", false, "other")]),
    false,
    "a pane on another host held the entry",
  );
});

test("HashRoute: an id no row carries holds under no view", () => {
  const rows = [rowOf("session", "s1", false), rowOf("pane", "%3", false)];
  const absent: Entry[] = [
    { kind: "session", id: "gone" },
    { kind: "pane", host: "box", pane: "%9" },
  ];
  for (const view of views) {
    for (const entry of absent) {
      assert.equal(listHolds(at(view, entry), rows), false, `${view} held ${JSON.stringify(entry)}`);
    }
  }
});

test("ProjectPage address: a project entry holds under either view", () => {
  const project: Entry = { kind: "project", key: "|/home/owner/code/lighthouse" };
  for (const view of views) {
    assert.equal(listHolds(at(view, project), []), true, view);
  }
});
