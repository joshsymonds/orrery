import assert from "node:assert/strict";
import { test } from "node:test";

import { create, type MessageInitShape } from "@bufbuild/protobuf";

import { type Contract, ContractSchema } from "./gen/orrery/v1/contracts_pb";
import { type Design, DesignSchema, type DesignsGetResponse, DesignsGetResponseSchema } from "./gen/orrery/v1/designs_pb";
import { type Epic, EpicSchema } from "./gen/orrery/v1/epics_pb";
import type { Row } from "./rows";
import { asksThroughDesign, buildTree, type Convo, convoWaits, inStartOrder, type Project, type TreeInput } from "./tree";
import { countsOf, narrow, search, waitOrder } from "./treefilter";
import { flyoutOf } from "./railtiles";

// Each test's name carries the word DesignTree: how the tree places a design and what waits in it (round 8, section 4):
// its released epics quiet at the foot, its open questions waiting on the owner through its conversation, and the waiting
// chip and the search narrowing a design's children too.

const serving = "halyard";
const conversation = "sess-tide";

// makeRow is a pane at /srv/app on the serving host, at rest, unless the init says otherwise.
function makeRow(init: Partial<Row> & Pick<Row, "key" | "label">): Row {
  return {
    putOff: false,
    id: "%3",
    archiveId: conversation,
    kind: "pane",
    project: "/srv/app",
    host: serving,
    state: "done",
    summary: "",
    question: "",
    questionHash: "",
    changed: 50,
    seen: 50,
    unseen: false,
    archived: false,
    archiveKind: "session",
    tool: "",
    ...init,
  };
}

// makeEpic is a live epic of the conversation at /srv/app.
function makeEpic(slug: string, init: MessageInitShape<typeof EpicSchema> = {}): Epic {
  return create(EpicSchema, { id: `work/${slug}`, repository: "work", slug, live: true, path: "/srv/app", steering: conversation, ...init });
}

// makeContract is a proposed contract of the conversation at /srv/app.
function makeContract(slug: string, init: MessageInitShape<typeof ContractSchema> = {}): Contract {
  return create(ContractSchema, {
    id: `work/${slug}`,
    repository: "/srv/app",
    title: slug,
    care: "serious",
    state: "proposed",
    conversation,
    version: 1n,
    ...init,
  });
}

// makeDesign is the conversation's design tide-alerts, with the contracts the init gives.
function makeDesign(init: MessageInitShape<typeof DesignSchema> = {}): Design {
  return create(DesignSchema, { id: "work/tide-alerts", title: "Tide alerts", conversation, created: 10n, ...init });
}

// asking is a design's record with questions open.
function asking(count: number): DesignsGetResponse {
  return create(DesignsGetResponseSchema, {
    stage: { questions: Array.from({ length: count }, (_, index) => ({ id: BigInt(index + 1), text: `q${index}?` })) },
  });
}

// inputOf is the tree input of the rows, in the inbox at the serving host, unless the init says otherwise.
function inputOf(rows: Row[], init: Partial<TreeInput> = {}): TreeInput {
  return { rows, epics: [], details: new Map(), contracts: [], host: serving, view: "inbox", ...init };
}

// convoOf is the conversation of the tree drawn under the row key.
function convoOf(projects: Project[], key: string): Convo {
  const convo = projects.flatMap((project) => project.convos).find((candidate) => candidate.key === key);
  assert.ok(convo !== undefined, `the tree draws ${key}`);
  return convo;
}

test("DesignTree a design's released epics are quiet at the foot of its children, after the rest in position order", () => {
  const design = makeDesign({
    contracts: [
      { id: "work/change-feed", position: 1n, epic: "work/change-feed", epicPhase: "released" },
      { id: "work/office-alerts", position: 2n, epic: "work/office-alerts", epicPhase: "building" },
      { id: "work/alert-history", position: 3n, epic: "work/alert-history", epicPhase: "held" },
    ],
  });
  const epics = [makeEpic("change-feed", { live: false, outcome: "released" }), makeEpic("office-alerts"), makeEpic("alert-history")];
  const projects = buildTree(inputOf([makeRow({ key: "tide", label: "tide" })], { epics, designs: [design] }));
  const [node] = convoOf(projects, "tide").designs ?? [];
  assert.deepEqual(
    node.hung.map((hung) => hung.key),
    ["epic:work/office-alerts", "epic:work/alert-history", "epic:work/change-feed"],
  );
  assert.deepEqual(
    inStartOrder(node).map((hung) => hung.key),
    ["epic:work/change-feed", "epic:work/office-alerts", "epic:work/alert-history"],
    "the list of a conversation's designs reads them in start order, the released epic in its own place",
  );
});

test("DesignTree a design node carries its record when the app holds it", () => {
  const record = asking(1);
  const projects = buildTree(
    inputOf([makeRow({ key: "tide", label: "tide" })], { designs: [makeDesign()], records: new Map([["work/tide-alerts", record]]) }),
  );
  assert.equal(convoOf(projects, "tide").designs?.[0].record, record);
});

test("DesignTree a conversation at rest turns to waiting while its design has questions open, and is counted once", () => {
  const rows = [makeRow({ key: "tide", label: "tide", state: "done" })];
  const designs = [makeDesign({ contracts: [{ id: "work/delta", position: 1n, state: "proposed" }] })];
  const contracts = [makeContract("delta")];
  const quiet = buildTree(inputOf(rows, { designs, contracts }));
  assert.equal(asksThroughDesign(convoOf(quiet, "tide")), false, "with no record held nothing is asked");
  assert.deepEqual(waitOrder(quiet), ["contract:work/delta"], "the proposed contract waits on its own");
  const asked = buildTree(inputOf(rows, { designs, contracts, records: new Map([["work/tide-alerts", asking(2)]]) }));
  const convo = convoOf(asked, "tide");
  assert.equal(asksThroughDesign(convo), true);
  assert.equal(convoWaits(convo), true);
  assert.deepEqual(waitOrder(asked), ["tide"], "the conversation is the one thing counted: the questions are asked in it");
  assert.equal(countsOf(asked).waiting, 1);
});

test("DesignTree a working, failed, archived or put-off conversation does not turn to waiting through its design", () => {
  const records = new Map([["work/tide-alerts", asking(1)]]);
  for (const init of [{ state: "working" }, { state: "failed" }, { state: "stopped" }, { putOff: true }]) {
    const projects = buildTree(inputOf([makeRow({ key: "tide", label: "tide", ...init })], { designs: [makeDesign()], records }));
    assert.equal(asksThroughDesign(convoOf(projects, "tide")), false, JSON.stringify(init));
  }
});

test("DesignTree an archived conversation's design that asks still waits in the inbox, and is counted", () => {
  const rows = [makeRow({ key: "tide", label: "tide", archived: true })];
  const designs = [makeDesign()];
  const silent = buildTree(inputOf(rows, { designs }));
  assert.deepEqual(silent.flatMap((project) => project.convos.map((convo) => convo.key)), [], "a design that asks nothing goes with it");
  const projects = buildTree(inputOf(rows, { designs, records: new Map([["work/tide-alerts", asking(3)]]) }));
  const convo = convoOf(projects, "design:work/tide-alerts");
  assert.equal(convo.row, null);
  assert.equal(projects[0].key, "|/srv/app", "it stands in its conversation's project");
  assert.equal(convoWaits(convo), true);
  assert.deepEqual(waitOrder(projects), ["design:work/tide-alerts"]);
  assert.deepEqual(
    flyoutOf(projects[0], 100).rows.map((row) => (row.kind === "hung" ? [row.name, row.ask] : [])),
    [["tide-alerts", "3 questions open"]],
    "the rail's flyout names the design and what it asks",
  );
  const archived = buildTree(inputOf(rows, { view: "archived", designs, records: new Map([["work/tide-alerts", asking(3)]]) }));
  assert.equal(convoOf(archived, "tide").designs?.length, 1, "in Archived it hangs under its conversation");
});

test("DesignTree the waiting chip narrows a design to its children that wait, and keeps a design that asks", () => {
  const rows = [makeRow({ key: "tide", label: "tide", state: "working" })];
  const designs = [
    makeDesign({
      contracts: [
        { id: "work/alpha", position: 1n, epic: "work/alpha", epicPhase: "building" },
        { id: "work/delta", position: 2n, state: "proposed" },
      ],
    }),
  ];
  const projects = buildTree(inputOf(rows, { designs, epics: [makeEpic("alpha")], contracts: [makeContract("delta")] }));
  const narrowed = narrow(projects, "waiting");
  const convo = convoOf(narrowed, "tide");
  assert.deepEqual(convo.designs?.map((node) => node.hung.map((hung) => hung.key)), [["contract:work/delta"]]);
  assert.deepEqual(convo.hung.map((hung) => hung.key), ["contract:work/delta"]);
  const fresh = narrow(
    buildTree(inputOf([makeRow({ key: "tide", label: "tide", unseen: true })], { designs, epics: [makeEpic("alpha")] })),
    "new",
  );
  assert.deepEqual(convoOf(fresh, "tide").designs, [], "the new chip keeps the conversation alone");
});

test("DesignTree the search keeps a design that matches with all its children, and of any other only the children that match", () => {
  const rows = [makeRow({ key: "tide", label: "tide" })];
  const designs = [
    makeDesign({
      contracts: [
        { id: "work/alpha", position: 1n, epic: "work/alpha", epicPhase: "building" },
        { id: "work/beta", position: 2n, epic: "work/beta", epicPhase: "building" },
      ],
    }),
  ];
  const projects = buildTree(inputOf(rows, { designs, epics: [makeEpic("alpha"), makeEpic("beta")] }));
  const named = convoOf(search(projects, ["tide-alerts"]), "tide");
  assert.deepEqual(named.designs?.[0].hung.map((hung) => hung.key), ["epic:work/alpha", "epic:work/beta"]);
  const child = convoOf(search(projects, ["beta"]), "tide");
  assert.deepEqual(child.designs?.[0].hung.map((hung) => hung.key), ["epic:work/beta"]);
  assert.deepEqual(child.hung.map((hung) => hung.key), ["epic:work/beta"]);
  assert.deepEqual(search(projects, ["nothing"]), []);
});
