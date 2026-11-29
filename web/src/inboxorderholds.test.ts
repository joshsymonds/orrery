import assert from "node:assert/strict";
import { test } from "node:test";

import { create, type MessageInitShape } from "@bufbuild/protobuf";

import { type Contract, ContractSchema } from "./gen/orrery/v1/contracts_pb";
import { DesignSchema } from "./gen/orrery/v1/designs_pb";
import { type Epic, EpicSchema, type EpicsGetResponse, EpicsGetResponseSchema } from "./gen/orrery/v1/epics_pb";
import { type Row } from "./rows";
import { buildTree, type Project, type TreeInput } from "./tree";

// The inbox holds still: a row's place among the rows, and its project's among the projects, moves only when it starts,
// ends, is archived or is unarchived. Every row here is invented, and no test reads a clock.

const serving = "halyard";

function makeRow(init: Partial<Row> & Pick<Row, "key" | "label">): Row {
  return {
    putOff: false,
    id: "%3",
    archiveId: "",
    kind: "pane",
    project: "/srv/app",
    host: serving,
    state: "done",
    summary: "",
    question: "",
    questionHash: "",
    changed: 0,
    seen: 0,
    unseen: false,
    archived: false,
    archiveKind: "session",
    tool: "",
    ...init,
  };
}

type EpicInit = MessageInitShape<typeof EpicSchema>;
type ContractInit = MessageInitShape<typeof ContractSchema>;
type DetailInit = MessageInitShape<typeof EpicsGetResponseSchema>;

// makeEpic is a live epic at /srv/app, listed as repo-a/alpha, unless the init says otherwise.
function makeEpic(init: EpicInit): Epic {
  return create(EpicSchema, { id: "repo-a/alpha", repository: "repo-a", slug: "alpha", live: true, path: "/srv/app", ...init });
}

// makeContract is a proposed contract of repo-a/beta written at /srv/app, unless the init says otherwise.
function makeContract(init: ContractInit): Contract {
  return create(ContractSchema, { id: "repo-a/beta", repository: "/srv/app", title: "Beta", care: "serious", state: "proposed", ...init });
}

function makeDetail(init: DetailInit): EpicsGetResponse {
  return create(EpicsGetResponseSchema, init);
}

// treeOf draws the rows in the inbox at the serving host, unless the input says otherwise.
function treeOf(rows: readonly Row[], init: Partial<TreeInput> = {}): Project[] {
  return buildTree({ rows, epics: [], details: new Map(), contracts: [], host: serving, view: "inbox", ...init });
}

// orderOf is each project's key with the keys of its conversations, in the order the tree draws them.
function orderOf(projects: Project[]): [string, string[]][] {
  return projects.map((project) => [project.key, project.convos.map((convo) => convo.key)]);
}

// endedOrderOf is each project's key with the keys of its ended line, in order.
function endedOrderOf(projects: Project[]): [string, string[]][] {
  return projects.map((project) => [project.key, project.ended.map((convo) => convo.key)]);
}

test("InboxOrderHolds draws conversations newest started first, whatever their states", () => {
  const rows = [
    makeRow({ key: "a", label: "a", state: "waiting", started: 10 }),
    makeRow({ key: "b", label: "b", state: "done", started: 30 }),
    makeRow({ key: "c", label: "c", state: "working", started: 20, unseen: true, changed: 9, seen: 2 }),
  ];
  assert.deepEqual(orderOf(treeOf(rows)), [["|/srv/app", ["b", "c", "a"]]]);
});

test("InboxOrderHolds draws a row with no start after every row with one, ties by key", () => {
  const rows = [
    makeRow({ key: "c", label: "c", started: 0 }),
    makeRow({ key: "a", label: "a", started: 0 }),
    makeRow({ key: "b", label: "b", started: 10 }),
  ];
  assert.deepEqual(orderOf(treeOf(rows)), [["|/srv/app", ["b", "a", "c"]]]);
});

test("InboxOrderHolds keeps a row in its place, and its project in its place, when it starts working, waits, gets a reply or turns unseen", () => {
  const rows = [
    makeRow({ key: "a", label: "a", project: "/srv/alpha", started: 30, changed: 30, seen: 30 }),
    makeRow({ key: "b", label: "b", project: "/srv/alpha", started: 20, changed: 20, seen: 20 }),
    makeRow({ key: "c", label: "c", project: "/srv/beta", started: 10, changed: 10, seen: 10 }),
  ];
  const before = orderOf(treeOf(rows));
  assert.deepEqual(before, [
    ["|/srv/alpha", ["a", "b"]],
    ["|/srv/beta", ["c"]],
  ]);
  const changes: Partial<Row>[] = [
    { state: "working", changed: 90, seen: 90 },
    { state: "waiting", question: "Ship it?", changed: 90, seen: 90 },
    { summary: "Wrote the tests", changed: 90, seen: 10, unseen: true },
    { changed: 90, seen: 10, unseen: true },
  ];
  for (const change of changes) {
    const changed = rows.map((row) => (row.key === "b" ? makeRow({ ...row, ...change }) : row));
    assert.deepEqual(orderOf(treeOf(changed)), before, `after ${JSON.stringify(change)}`);
  }
});

test("InboxOrderHolds enters a new conversation at the top of its project, and leaves the other projects where they were", () => {
  const rows = [
    makeRow({ key: "a", label: "a", project: "/srv/alpha", started: 20 }),
    makeRow({ key: "b", label: "b", project: "/srv/alpha", started: 10 }),
    makeRow({ key: "c", label: "c", project: "/srv/beta", started: 5 }),
  ];
  const added = [...rows, makeRow({ key: "d", label: "d", project: "/srv/alpha", state: "done", started: 40 })];
  assert.deepEqual(orderOf(treeOf(added)), [
    ["|/srv/alpha", ["d", "a", "b"]],
    ["|/srv/beta", ["c"]],
  ]);
});

test("InboxOrderHolds orders projects by name, lowercased, with No directory last, and a new conversation does not move them", () => {
  const rows = [
    makeRow({ key: "z", label: "z", project: "/srv/Zeta", started: 10 }),
    makeRow({ key: "a", label: "a", project: "/srv/alpha", started: 20 }),
    makeRow({ key: "b", label: "b", project: "/srv/beta", started: 30 }),
    makeRow({ key: "n", label: "n", project: "", host: "", kind: "session", archiveKind: "headless", started: 40 }),
  ];
  const names = (projects: Project[]) => projects.map((project) => project.name);
  const before = treeOf(rows);
  assert.deepEqual(names(before), ["alpha", "beta", "Zeta", "No directory"]);
  const added = [...rows, makeRow({ key: "z2", label: "z2", project: "/srv/Zeta", state: "waiting", started: 99 })];
  assert.deepEqual(names(treeOf(added)), names(before));
});

test("InboxOrderHolds puts stand-ins after the conversations, oldest made first, and holds them when a thing under them changes", () => {
  // An epic, a contract and a design with no drawn conversation, each a row of its own. The design takes the contract, so
  // its first thing made is the design's own creation, 50, before the contract's 300.
  const standIns = (changed: boolean): Partial<TreeInput> => {
    const bump = changed ? 999n : 1n;
    return {
      epics: [
        makeEpic({ id: "repo-a/late", steering: "", created: 400n, changed: bump }),
        makeEpic({ id: "repo-a/mid", steering: "", created: 200n, changed: bump }),
      ],
      contracts: [makeContract({ id: "repo-a/early", conversation: "", created: 300n, changed: bump })],
      designs: [
        create(DesignSchema, { id: "design-x", conversation: "sess-gone", created: 50n, contracts: [{ id: "repo-a/early", position: 1n }] }),
      ],
      details: changed ? new Map([["repo-a/mid", makeDetail({ questions: [{ id: "Q1", text: "Use Postgres?" }] })]]) : new Map(),
    };
  };
  const rows = [makeRow({ key: "a", label: "a", started: 10 })];
  const before = orderOf(treeOf(rows, standIns(false)));
  assert.deepEqual(before, [["|/srv/app", ["a", "design:design-x", "epic:repo-a/mid", "epic:repo-a/late"]]]);
  assert.deepEqual(orderOf(treeOf(rows, standIns(true))), before);
});

test("InboxOrderHolds draws the ended line newest ended first, and holds it when a row there changes state", () => {
  const rows = [
    makeRow({ key: "a", label: "a", state: "done", ended: true, endedAt: 100, started: 1 }),
    makeRow({ key: "b", label: "b", state: "done", ended: true, endedAt: 300, started: 2 }),
    makeRow({ key: "c", label: "c", state: "done", ended: true, endedAt: 200, started: 3 }),
  ];
  const input: Partial<TreeInput> = {
    epics: [makeEpic({ id: "repo-a/gone", steering: "", live: false, phaseAt: 250n })],
  };
  const before = endedOrderOf(treeOf(rows, input));
  assert.deepEqual(before, [["|/srv/app", ["b", "epic:repo-a/gone", "c", "a"]]]);
  const changed = rows.map((row) => (row.key === "a" ? makeRow({ ...row, state: "waiting", unseen: true, changed: 999, seen: 1 }) : row));
  assert.deepEqual(endedOrderOf(treeOf(changed, input)), before);
});

test("InboxOrderHolds draws the Archived view's conversations in the same started order, with stand-ins after", () => {
  const rows = [
    makeRow({ key: "x", label: "x", archiveId: "sess-x", state: "waiting", archived: true, started: 10 }),
    makeRow({ key: "y", label: "y", archiveId: "sess-y", state: "done", archived: true, started: 30 }),
    makeRow({ key: "z", label: "z", archiveId: "sess-z", state: "working", archived: true, started: 20 }),
  ];
  const archived = treeOf(rows, {
    view: "archived",
    epics: [makeEpic({ id: "repo-a/old", steering: "", archived: true, created: 5n })],
  });
  assert.deepEqual(orderOf(archived), [["|/srv/app", ["y", "z", "x", "epic:repo-a/old"]]]);
});

test("InboxOrderHolds moves a row that ends behind the ended line, and a row that is archived into Archived, and leaves the rest in place", () => {
  const rows = [
    makeRow({ key: "a", label: "a", archiveId: "sess-a", started: 30 }),
    makeRow({ key: "b", label: "b", archiveId: "sess-b", started: 20 }),
    makeRow({ key: "c", label: "c", archiveId: "sess-c", started: 10 }),
  ];
  assert.deepEqual(orderOf(treeOf(rows)), [["|/srv/app", ["a", "b", "c"]]]);

  const ended = rows.map((row) => (row.key === "a" ? makeRow({ ...row, ended: true, endedAt: 500 }) : row));
  const afterEnd = treeOf(ended);
  assert.deepEqual(orderOf(afterEnd), [["|/srv/app", ["b", "c"]]]);
  assert.deepEqual(endedOrderOf(afterEnd), [["|/srv/app", ["a"]]]);

  const archivedRows = ended.map((row) => (row.key === "b" ? makeRow({ ...row, archived: true }) : row));
  const afterArchive = treeOf(archivedRows);
  assert.deepEqual(orderOf(afterArchive), [["|/srv/app", ["c"]]]);
  assert.deepEqual(orderOf(treeOf(archivedRows, { view: "archived" })), [["|/srv/app", ["b"]]]);
});
