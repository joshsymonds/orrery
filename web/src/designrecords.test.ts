import assert from "node:assert/strict";
import { test } from "node:test";

import { create } from "@bufbuild/protobuf";

import { designReadKeys, recordsHeld } from "./designrecords";
import { DesignSchema, DesignsGetResponseSchema } from "./gen/orrery/v1/designs_pb";
import type { Row } from "./rows";

// Each test's name carries the words DesignRecords: which designs the tree reads the records of, and when it reads them
// again (round 8, section 4).

// row is a conversation's row with the session and the change given.
function row(archiveId: string, changed: number): Row {
  return {
    key: `pane:${archiveId}`,
    id: "%1",
    archiveId,
    kind: "pane",
    label: "",
    project: "/srv/app",
    host: "",
    state: "done",
    summary: "",
    question: "",
    questionHash: "",
    tool: "",
    changed,
    seen: changed,
    unseen: false,
    archived: false,
    putOff: false,
    archiveKind: "session",
  };
}

test("DesignRecords a design that is not finished is read, keyed by its listing and its conversation's change", () => {
  const live = create(DesignSchema, { id: "work/live", conversation: "sess-a", state: "building: 1 of 2 released" });
  const done = create(DesignSchema, { id: "work/done", conversation: "sess-a", state: "released" });
  const aside = create(DesignSchema, { id: "work/aside", conversation: "sess-a", state: "set aside" });
  const before = designReadKeys([live, done, aside], [row("sess-a", 10)]);
  assert.deepEqual(before.map(([id]) => id), ["work/live"], "a released or set aside design is not read for the tree");
  const after = designReadKeys([live], [row("sess-a", 11)]);
  assert.notEqual(after[0][1], before[0][1], "its conversation's change reads it again");
  const moved = designReadKeys([{ ...live, state: "building: 2 of 2 released" }], [row("sess-a", 10)]);
  assert.notEqual(moved[0][1], before[0][1], "a change of its listing reads it again");
  assert.equal(designReadKeys([live], [row("sess-a", 10)])[0][1], before[0][1], "nothing new reads nothing");
});

test("DesignRecords share listing serialization across panes and refresh on a new answer", () => {
  const design = create(DesignSchema, {id:"work/a", title:"Plan", state:"building"});
  let reads = 0;
  const listed = new Proxy(design, {
    get(target, property, receiver) {
      if (property === "title") reads++;
      return Reflect.get(target, property, receiver);
    },
  });
  const first = designReadKeys([listed], []);
  assert.ok(reads > 0);
  const before = reads;
  assert.deepEqual(designReadKeys([listed], []), first);
  assert.equal(reads, before);
  assert.notDeepEqual(designReadKeys([{...design, title:"New plan"}], []), first);
});

test("DesignRecords recordsHeld keeps the records that hold a response, and leaves out a read that failed", () => {
  const get = create(DesignsGetResponseSchema, {});
  const held = recordsHeld(
    new Map([
      ["work/a", { get, error: "" }],
      ["work/b", { get: null, error: "The server could not read this design." }],
    ]),
  );
  assert.deepEqual([...held.keys()], ["work/a"]);
  assert.equal(held.get("work/a"), get);
});
