import assert from "node:assert/strict";
import { test } from "node:test";

import { create, type MessageInitShape } from "@bufbuild/protobuf";

import { type Contract, ContractSchema } from "./gen/orrery/v1/contracts_pb";
import { type Design, DesignSchema } from "./gen/orrery/v1/designs_pb";
import { type Epic, EpicSchema, type EpicsGetResponse, EpicsGetResponseSchema } from "./gen/orrery/v1/epics_pb";
import { buildTree, convoWaits, type Convo, projectOf, type Project, type TreeInput, type View, waits } from "./tree";
import { type Row } from "./rows";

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

function treeOf(rows: Row[], view: View = "inbox"): Project[] {
  return buildTree({ rows, epics: [], details: new Map(), contracts: [], host: serving, view });
}

function labelsOf(project: Project): string[] {
  return project.convos.map((convo) => convo.row?.label ?? "");
}

test("InboxTree projectOf names a home, a path under home, and a path outside it", () => {
  assert.deepEqual(
    { name: projectOf("/home/owner", serving, serving).name, path: projectOf("/home/owner", serving, serving).path },
    { name: "~", path: "~" },
  );
  const underHome = projectOf("/home/owner/code/lighthouse", serving, serving);
  assert.deepEqual({ name: underHome.name, path: underHome.path, dir: underHome.dir }, {
    name: "lighthouse",
    path: "~/code/lighthouse",
    dir: "/home/owner/code/lighthouse",
  });
  const macHome = projectOf("/Users/owner/code/x", serving, serving);
  assert.deepEqual({ name: macHome.name, path: macHome.path }, { name: "x", path: "~/code/x" });
  const outside = projectOf("/srv/app/", serving, serving);
  assert.deepEqual({ name: outside.name, path: outside.path, dir: outside.dir }, {
    name: "app",
    path: "/srv/app",
    dir: "/srv/app",
  });
});

test("InboxTree projectOf folds a worktree into its repo and leaves a last worktree segment alone", () => {
  const folded = projectOf("/home/owner/code/tide.worktrees/off/sub", serving, serving);
  assert.deepEqual({ name: folded.name, path: folded.path, dir: folded.dir }, {
    name: "sub",
    path: "~/code/tide/sub",
    dir: "/home/owner/code/tide/sub",
  });
  const dashed = projectOf("/srv/tide-worktrees/off", serving, serving);
  assert.deepEqual({ name: dashed.name, path: dashed.path }, { name: "tide", path: "/srv/tide" });
  const bare = projectOf("/srv/tide.worktrees", serving, serving);
  assert.deepEqual({ name: bare.name, path: bare.path }, { name: "tide.worktrees", path: "/srv/tide.worktrees" });
});

test("InboxTree projectOf names the host a directory runs on, the serving host's included, and keys the serving host blank", () => {
  const dir = "/srv/app";
  assert.deepEqual(
    { host: projectOf(dir, "brine", serving).host, key: projectOf(dir, "brine", serving).key },
    { host: "brine", key: "brine|/srv/app" },
  );
  assert.deepEqual(
    { host: projectOf(dir, serving, serving).host, key: projectOf(dir, serving, serving).key },
    { host: serving, key: "|/srv/app" },
  );
  assert.equal(projectOf(dir, "", serving).host, "");
});

test("InboxTree groups rows into one project per directory and host", () => {
  const rows = [
    makeRow({ key: "a", label: "one", project: "/home/owner/code/lighthouse" }),
    makeRow({ key: "b", label: "two", project: "/home/owner/code/lighthouse" }),
    makeRow({ key: "c", label: "three", project: "/home/owner/code/lighthouse", host: "brine" }),
    makeRow({ key: "d", label: "four", project: "/home/owner/code/lighthouse/docs" }),
  ];
  const projects = treeOf(rows);
  const byName = projects.map((project) => ({ name: project.name, host: project.host, count: project.convos.length }));
  assert.deepEqual(
    byName.sort((a, b) => a.name.localeCompare(b.name) || a.host.localeCompare(b.host)),
    [
      { name: "docs", host: serving, count: 1 },
      { name: "lighthouse", host: "brine", count: 1 },
      { name: "lighthouse", host: serving, count: 2 },
    ],
  );
});

test("InboxTree groups a worktree and a subdirectory under their own project", () => {
  const rows = [
    makeRow({ key: "a", label: "main", project: "/home/owner/code/tide" }),
    makeRow({ key: "b", label: "off", project: "/home/owner/code/tide.worktrees/off" }),
    makeRow({ key: "c", label: "dashed", project: "/home/owner/code/tide-worktrees/x" }),
    makeRow({ key: "d", label: "sub", project: "/home/owner/code/tide/sub" }),
    makeRow({ key: "e", label: "subwt", project: "/home/owner/code/tide.worktrees/y/sub" }),
  ];
  const projects = treeOf(rows);
  assert.equal(projects.length, 2);
  const tide = projects.find((project) => project.path === "~/code/tide");
  assert.deepEqual(tide && labelsOf(tide).sort(), ["dashed", "main", "off"]);
  const sub = projects.find((project) => project.path === "~/code/tide/sub");
  assert.deepEqual(sub && labelsOf(sub).sort(), ["sub", "subwt"]);
});

test("InboxTree puts a row with no directory in No directory, last", () => {
  const rows = [
    makeRow({ key: "a", label: "headless", project: "", host: "", kind: "session", archiveKind: "headless", state: "waiting" }),
    makeRow({ key: "b", label: "pane", project: "/srv/app", state: "done" }),
  ];
  const projects = treeOf(rows);
  const last = projects[projects.length - 1];
  assert.deepEqual({ key: last.key, name: last.name, dir: last.dir, path: last.path, host: last.host }, {
    key: "nodir",
    name: "No directory",
    dir: "",
    path: "",
    host: "",
  });
  assert.deepEqual(labelsOf(last), ["headless"]);
});

test("InboxTree leaves archived rows out of the inbox", () => {
  const rows = [
    makeRow({ key: "a", label: "live" }),
    makeRow({ key: "b", label: "gone", archived: true }),
  ];
  const labels = treeOf(rows).flatMap(labelsOf);
  assert.deepEqual(labels, ["live"]);
});

test("InboxTree archived view draws only the archived rows", () => {
  const rows = [
    makeRow({ key: "a", label: "live" }),
    makeRow({ key: "b", label: "gone", archived: true }),
  ];
  const labels = treeOf(rows, "archived").flatMap(labelsOf);
  assert.deepEqual(labels, ["gone"]);
});

test("InboxTree orders conversations newest started first, whatever their state", () => {
  const rows = [
    makeRow({ key: "rest-old", label: "rest old", state: "done", started: 5, changed: 40, seen: 40 }),
    makeRow({ key: "rest-new", label: "rest new", state: "done", started: 40, changed: 5, seen: 5 }),
    makeRow({ key: "working", label: "working", state: "working", started: 30, changed: 30, seen: 30 }),
    makeRow({ key: "unseen", label: "unseen", state: "done", started: 20, changed: 20, seen: 10, unseen: true }),
    makeRow({ key: "waiting", label: "waiting", state: "waiting", started: 10, changed: 10, seen: 10 }),
    makeRow({ key: "terminal", label: "terminal", state: "", started: 50, changed: 50, seen: 50 }),
  ];
  const [project] = treeOf(rows);
  assert.deepEqual(labelsOf(project), [
    "terminal",
    "rest new",
    "working",
    "unseen",
    "waiting",
    "rest old",
  ]);
});

test("InboxTree orders projects by name, lowercased, whatever their conversations' states", () => {
  const rows = [
    makeRow({ key: "rest", label: "rest", project: "/srv/rest", state: "done", changed: 100, seen: 100 }),
    makeRow({ key: "working-old", label: "working old", project: "/srv/working-old", state: "working", changed: 1, seen: 1 }),
    makeRow({ key: "working-new", label: "working new", project: "/srv/working-new", state: "working", changed: 9, seen: 9 }),
    makeRow({ key: "waiting", label: "waiting", project: "/srv/waiting", state: "waiting", changed: 1, seen: 1 }),
  ];
  assert.deepEqual(treeOf(rows).map((project) => project.name), ["rest", "waiting", "working-new", "working-old"]);
});

test("InboxTree shows each inbox row once", () => {
  const rows = [
    makeRow({ key: "a", label: "a", project: "/srv/one" }),
    makeRow({ key: "b", label: "b", project: "/srv/one" }),
    makeRow({ key: "c", label: "c", project: "" }),
    makeRow({ key: "d", label: "d", project: "/srv/two", archived: true }),
  ];
  const keys = treeOf(rows).flatMap((project) => project.convos.map((convo) => convo.key));
  assert.deepEqual([...keys].sort(), ["a", "b", "c"]);
});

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

// inputOf is the tree input of the rows, in the inbox at the serving host, unless the init says otherwise.
function inputOf(rows: Row[], init: Partial<TreeInput> = {}): TreeInput {
  return { rows, epics: [], details: new Map(), contracts: [], host: serving, view: "inbox", ...init };
}

// projectAt is the project with the key: `${host}|${dir}`, or `repo:${repository}` for a repository's card.
function projectAt(projects: Project[], key: string): Project {
  const project = projects.find((candidate) => candidate.key === key);
  assert.ok(project !== undefined, `a project keyed ${key}`);
  return project;
}

// layout maps each conversation of a list to the keys of the things that hang under it.
function layout(convos: Convo[]): Record<string, string[]> {
  return Object.fromEntries(convos.map((convo) => [convo.key, convo.hung.map((hung) => hung.key)]));
}

// keysOf is every key the tree draws, in the tree and behind the ended lines, the ended epics folded under a conversation
// included.
function keysOf(projects: Project[]): string[] {
  return projects
    .flatMap((project) => [...project.convos, ...project.ended])
    .flatMap((convo) => [...convo.hung, ...convo.folded].map((hung) => hung.key));
}

// foldedKeysOf is the keys of the ended epics folded under a conversation, in order.
function foldedKeysOf(convo: Convo | undefined): string[] {
  assert.ok(convo !== undefined, "the tree draws the conversation");
  return convo.folded.map((hung) => hung.key);
}

// rowConvo is the conversation in the tree of the row with the label, or undefined.
function rowConvo(projects: Project[], label: string): Convo | undefined {
  return projects.flatMap((project) => project.convos).find((convo) => convo.row?.label === label);
}

test("InboxTree hangs an epic under the conversation that steers it, and nowhere else", () => {
  const rows = [
    makeRow({ key: "a", label: "a", archiveId: "sess-a", project: "/srv/app" }),
    makeRow({ key: "b", label: "b", archiveId: "sess-b", project: "/srv/other" }),
  ];
  // The epic's path is /srv/app, where a runs; placement follows the steering conversation b alone.
  const projects = buildTree(inputOf(rows, { epics: [makeEpic({ steering: "sess-b" })] }));
  assert.deepEqual(layout(projectAt(projects, "|/srv/app").convos), { a: [] });
  assert.deepEqual(layout(projectAt(projects, "|/srv/other").convos), { b: ["epic:repo-a/alpha"] });
  assert.deepEqual(keysOf(projects), ["epic:repo-a/alpha"]);
});

test("InboxTree moves an epic to the conversation that steers it when its steering changes", () => {
  const rows = [
    makeRow({ key: "a", label: "a", archiveId: "sess-a", project: "/srv/app" }),
    makeRow({ key: "b", label: "b", archiveId: "sess-b", project: "/srv/app" }),
  ];
  const before = buildTree(inputOf(rows, { epics: [makeEpic({ steering: "sess-a" })] }));
  const after = buildTree(inputOf(rows, { epics: [makeEpic({ steering: "sess-b" })] }));
  assert.deepEqual(layout(projectAt(before, "|/srv/app").convos), { a: ["epic:repo-a/alpha"], b: [] });
  assert.deepEqual(layout(projectAt(after, "|/srv/app").convos), { a: [], b: ["epic:repo-a/alpha"] });
});

test("InboxTree draws an epic and its proposed contract of one id once, as the epic carrying the contract", () => {
  const rows = [makeRow({ key: "a", label: "a", archiveId: "sess-a", project: "/srv/app" })];
  const projects = buildTree(
    inputOf(rows, {
      epics: [makeEpic({ steering: "sess-a" })],
      contracts: [makeContract({ id: "repo-a/alpha", conversation: "sess-a" })],
    }),
  );
  assert.deepEqual(keysOf(projects), ["epic:repo-a/alpha"]);
  const node = rowConvo(projects, "a")?.hung[0];
  assert.equal(node?.kind === "epic" ? node.contract?.state : undefined, "proposed");
});

test("InboxTree hangs a contract under its conversation when proposed, or accepted with no listed epic of its id", () => {
  const rows = [makeRow({ key: "a", label: "a", archiveId: "sess-a", project: "/srv/app" })];
  const projects = buildTree(
    inputOf(rows, {
      epics: [makeEpic({ steering: "sess-a" })],
      contracts: [
        makeContract({ id: "repo-a/beta", conversation: "sess-a" }),
        makeContract({ id: "repo-a/gamma", conversation: "sess-a", state: "accepted" }),
        makeContract({ id: "repo-a/alpha", conversation: "sess-a", state: "accepted" }),
        makeContract({ id: "repo-a/delta", conversation: "sess-a", state: "set_aside" }),
      ],
    }),
  );
  assert.deepEqual(layout(projectAt(projects, "|/srv/app").convos), {
    a: ["epic:repo-a/alpha", "contract:repo-a/beta", "contract:repo-a/gamma"],
  });
});

test("InboxTree draws each epic with no listed conversation as its own row, and no empty id matches a row", () => {
  const rows = [
    makeRow({ key: "a", label: "a", archiveId: "sess-a", project: "/srv/app" }),
    makeRow({ key: "pane", label: "pane", archiveId: "", project: "/srv/app" }),
  ];
  const projects = buildTree(
    inputOf(rows, {
      epics: [makeEpic({ id: "repo-a/alpha", steering: "" }), makeEpic({ id: "repo-a/beta", steering: "sess-gone" })],
    }),
  );
  const app = projectAt(projects, "|/srv/app");
  assert.deepEqual(layout(app.convos), {
    a: [],
    pane: [],
    "epic:repo-a/alpha": ["epic:repo-a/alpha"],
    "epic:repo-a/beta": ["epic:repo-a/beta"],
  });
  assert.deepEqual(
    app.convos.filter((convo) => convo.row === null).map((convo) => convo.key).sort(),
    ["epic:repo-a/alpha", "epic:repo-a/beta"],
    "each epic with no listed conversation is a row with no conversation above it",
  );
});

test("InboxTree hangs an epic whose path is not absolute in a card named by its repository", () => {
  const projects = buildTree(
    inputOf([], { epics: [makeEpic({ id: "lighthouse/beta", repository: "lighthouse", slug: "beta", path: "" })] }),
  );
  const card = projectAt(projects, "repo:lighthouse");
  assert.deepEqual(
    { name: card.name, dir: card.dir, path: card.path, host: card.host },
    { name: "lighthouse", dir: "", path: "", host: "" },
  );
  assert.deepEqual(layout(card.convos), { "epic:lighthouse/beta": ["epic:lighthouse/beta"] });
});

test("InboxTree draws a contract with no listed conversation as its own row, in its repository's project or a repository card", () => {
  const projects = buildTree(
    inputOf([], {
      contracts: [
        makeContract({ id: "repo-c/one", repository: "/srv/app", conversation: "" }),
        makeContract({ id: "lighthouse/two", repository: "lighthouse", conversation: "sess-gone" }),
      ],
    }),
  );
  assert.deepEqual(layout(projectAt(projects, "|/srv/app").convos), { "contract:repo-c/one": ["contract:repo-c/one"] });
  assert.deepEqual(layout(projectAt(projects, "repo:lighthouse").convos), {
    "contract:lighthouse/two": ["contract:lighthouse/two"],
  });
});

test("InboxTree draws what steers an archived conversation as its own rows, and leaves the archived conversation out of the tree", () => {
  const rows = [
    makeRow({ key: "a", label: "a", archiveId: "sess-a", project: "/srv/app", archived: true }),
    makeRow({ key: "b", label: "b", archiveId: "sess-b", project: "/srv/app" }),
  ];
  const projects = buildTree(
    inputOf(rows, {
      epics: [makeEpic({ id: "repo-a/alpha", steering: "sess-a" })],
      contracts: [makeContract({ id: "repo-a/beta", conversation: "sess-a" })],
    }),
  );
  assert.deepEqual(layout(projectAt(projects, "|/srv/app").convos), {
    b: [],
    "epic:repo-a/alpha": ["epic:repo-a/alpha"],
    "contract:repo-a/beta": ["contract:repo-a/beta"],
  });
});

test("InboxTree leaves archived epics and archived conversations out of the inbox", () => {
  const rows = [
    makeRow({ key: "a", label: "a", archiveId: "sess-a", project: "/srv/app" }),
    makeRow({ key: "b", label: "b", archiveId: "sess-b", project: "/srv/app", archived: true }),
  ];
  const projects = buildTree(
    inputOf(rows, {
      epics: [
        makeEpic({ id: "repo-a/alpha", steering: "sess-a", archived: true }),
        makeEpic({ id: "repo-a/beta", steering: "sess-b", archived: true }),
        makeEpic({ id: "repo-a/gamma", steering: "", archived: true }),
      ],
    }),
  );
  assert.deepEqual(keysOf(projects), []);
  assert.deepEqual(layout(projectAt(projects, "|/srv/app").convos), { a: [] });
});

test("InboxTree folds an ended epic under its conversation in the tree, and draws nothing of that conversation behind the ended line", () => {
  const rows = [makeRow({ key: "a", label: "a", archiveId: "sess-a", project: "/srv/app", state: "working" })];
  const projects = buildTree(
    inputOf(rows, {
      epics: [
        makeEpic({ id: "repo-a/alpha", steering: "sess-a" }),
        makeEpic({ id: "repo-a/beta", steering: "sess-a", live: false }),
      ],
    }),
  );
  const app = projectAt(projects, "|/srv/app");
  assert.deepEqual(layout(app.convos), { a: ["epic:repo-a/alpha"] });
  assert.deepEqual(app.ended, []);
  assert.deepEqual(foldedKeysOf(rowConvo(projects, "a")), ["epic:repo-a/beta"]);
});

test("InboxTree folds a conversation's ended epics newest first, and keeps its live epics in hung", () => {
  const rows = [makeRow({ key: "a", label: "a", archiveId: "sess-a", project: "/srv/app", state: "working" })];
  const projects = buildTree(
    inputOf(rows, {
      epics: [
        makeEpic({ id: "repo-a/alpha", steering: "sess-a", changed: 50n }),
        makeEpic({ id: "repo-a/beta", steering: "sess-a", live: false, changed: 10n }),
        makeEpic({ id: "repo-a/gamma", steering: "sess-a", live: false, changed: 30n }),
      ],
    }),
  );
  const convo = rowConvo(projects, "a");
  assert.deepEqual(convo?.hung.map((hung) => hung.key), ["epic:repo-a/alpha"]);
  assert.deepEqual(foldedKeysOf(convo), ["epic:repo-a/gamma", "epic:repo-a/beta"]);
});

test("InboxTree keeps the ended epics of a conversation behind the ended line in hung, with nothing folded", () => {
  const rows = [makeRow({ key: "d", label: "d", archiveId: "sess-d", project: "/srv/app", state: "done", ended: true })];
  const projects = buildTree(inputOf(rows, { epics: [makeEpic({ id: "repo-a/beta", steering: "sess-d", live: false })] }));
  const behind = projectAt(projects, "|/srv/app").ended;
  assert.deepEqual(behind.map((convo) => convo.hung.map((hung) => hung.key)), [["epic:repo-a/beta"]]);
  assert.deepEqual(behind.map((convo) => convo.folded), [[]]);
});

test("InboxTree moves a conversation serve reports ended behind the line with the ended epics it steers, and keeps one that steers a live epic", () => {
  const rows = [
    makeRow({ key: "d", label: "d1", archiveId: "sess-d", project: "/srv/app", state: "done", changed: 10, ended: true }),
    makeRow({ key: "l", label: "l1", archiveId: "sess-l", project: "/srv/app", state: "done", changed: 20 }),
    makeRow({
      key: "h",
      label: "h1",
      archiveId: "sess-h",
      project: "",
      host: "",
      kind: "session",
      archiveKind: "headless",
      state: "stopped",
      ended: true,
    }),
  ];
  const projects = buildTree(
    inputOf(rows, {
      epics: [makeEpic({ id: "repo-a/alpha", steering: "sess-l" }), makeEpic({ id: "repo-a/beta", steering: "sess-d", live: false })],
    }),
  );
  const app = projectAt(projects, "|/srv/app");
  assert.deepEqual(layout(app.convos), { l: ["epic:repo-a/alpha"] });
  assert.deepEqual(layout(app.ended), { d: ["epic:repo-a/beta"] });
  assert.deepEqual(layout(projectAt(projects, "nodir").ended), { h: [] });
});

test("InboxTree places a headless session by serve's ended and not its state: one serve reports ended is behind the line, newest first, and the rest stay in the tree", () => {
  const rows = [
    makeRow({
      key: "h1",
      label: "h1",
      archiveId: "sess-1",
      project: "",
      host: "",
      kind: "session",
      archiveKind: "headless",
      state: "failed",
      unseen: true,
      started: 10,
      changed: 10,
    }),
    makeRow({
      key: "h2",
      label: "h2",
      archiveId: "sess-2",
      project: "",
      host: "",
      kind: "session",
      archiveKind: "headless",
      state: "failed",
      changed: 20,
      ended: true,
      endedAt: 30,
    }),
    makeRow({
      key: "h3",
      label: "h3",
      archiveId: "sess-3",
      project: "",
      host: "",
      kind: "session",
      archiveKind: "headless",
      state: "stopped",
      changed: 30,
      ended: true,
      endedAt: 20,
    }),
    makeRow({
      key: "h4",
      label: "h4",
      archiveId: "sess-4",
      project: "",
      host: "",
      kind: "session",
      archiveKind: "headless",
      state: "stopped",
      started: 5,
      changed: 5,
    }),
  ];
  const nodir = projectAt(buildTree(inputOf(rows)), "nodir");
  assert.deepEqual(nodir.convos.map((convo) => convo.row?.label), ["h1", "h4"]);
  assert.deepEqual(nodir.ended.map((convo) => convo.row?.label), ["h2", "h3"]);
});

test("InboxTree keeps a conversation that waits through an epic's open question in its started place", () => {
  const rows = [
    makeRow({ key: "x", label: "x", archiveId: "sess-x", project: "/srv/app", state: "done", started: 10, changed: 10 }),
    makeRow({ key: "y", label: "y", archiveId: "sess-y", project: "/srv/app", state: "done", started: 50, changed: 50 }),
  ];
  const details = new Map([["repo-a/alpha", makeDetail({ questions: [{ id: "Q1", text: "Use Postgres?" }] })]]);
  const projects = buildTree(inputOf(rows, { epics: [makeEpic({ steering: "sess-x" })], details }));
  assert.deepEqual(projectAt(projects, "|/srv/app").convos.map((convo) => convo.row?.label), ["y", "x"]);
});

test("InboxTree keeps a conversation that waits through a proposed contract it wrote in its started place", () => {
  const rows = [
    makeRow({ key: "p", label: "p", archiveId: "sess-p", project: "/srv/app", state: "done", started: 10, changed: 10 }),
    makeRow({ key: "q", label: "q", archiveId: "sess-q", project: "/srv/app", state: "done", started: 50, changed: 50 }),
  ];
  const projects = buildTree(inputOf(rows, { contracts: [makeContract({ conversation: "sess-p" })] }));
  assert.deepEqual(projectAt(projects, "|/srv/app").convos.map((convo) => convo.row?.label), ["q", "p"]);
});

test("InboxTree counts a live epic with an open question and a proposed contract as waiting, and an ended epic as not", () => {
  const rows = [
    makeRow({ key: "a", label: "a", archiveId: "sess-a", project: "/srv/app", state: "done" }),
    makeRow({ key: "b", label: "b", archiveId: "sess-b", project: "/srv/app", state: "done", ended: true }),
    makeRow({ key: "w", label: "w", archiveId: "sess-w", project: "/srv/app", state: "waiting" }),
    makeRow({ key: "x", label: "x", archiveId: "sess-x", project: "/srv/app", state: "done" }),
  ];
  const questions = [{ id: "Q1", text: "Use Postgres?" }];
  const projects = buildTree(
    inputOf(rows, {
      epics: [
        makeEpic({ id: "repo-a/alpha", steering: "sess-a" }),
        makeEpic({ id: "repo-a/beta", steering: "sess-b", live: false }),
      ],
      contracts: [makeContract({ id: "repo-a/gamma", conversation: "sess-a", state: "accepted" })],
      details: new Map([
        ["repo-a/alpha", makeDetail({ questions })],
        ["repo-a/beta", makeDetail({ questions })],
      ]),
    }),
  );
  const app = projectAt(projects, "|/srv/app");
  assert.deepEqual(rowConvo(projects, "a")?.hung.map(waits), [true, false]);
  assert.deepEqual(app.ended.flatMap((convo) => convo.hung).map(waits), [false]);
  assert.deepEqual(
    Object.fromEntries(app.convos.map((convo) => [convo.row?.label ?? "", convoWaits(convo)])),
    { a: true, w: true, x: false },
  );
});

test("InboxTree archived view hangs each archived conversation's epics and contracts under it, and an archived epic whose conversation is live as its own row", () => {
  const rows = [
    makeRow({ key: "a", label: "a", archiveId: "sess-a", project: "/srv/app", archived: true }),
    makeRow({ key: "b", label: "b", archiveId: "sess-b", project: "/srv/app" }),
  ];
  const projects = buildTree(
    inputOf(rows, {
      view: "archived",
      epics: [
        makeEpic({ id: "repo-a/alpha", steering: "sess-a" }),
        makeEpic({ id: "repo-a/beta", steering: "sess-b", archived: true }),
        makeEpic({ id: "repo-a/gamma", steering: "", archived: true }),
        makeEpic({ id: "repo-a/delta", steering: "sess-b" }),
      ],
      contracts: [makeContract({ id: "repo-a/one", conversation: "sess-a" }), makeContract({ id: "repo-a/two", conversation: "sess-b" })],
    }),
  );
  const app = projectAt(projects, "|/srv/app");
  assert.deepEqual(layout(app.convos), {
    a: ["epic:repo-a/alpha", "contract:repo-a/one"],
    "epic:repo-a/beta": ["epic:repo-a/beta"],
    "epic:repo-a/gamma": ["epic:repo-a/gamma"],
  });
  assert.deepEqual(app.ended, []);
});

test("InboxTree puts an ended epic with no drawn conversation behind the ended line, as its own row", () => {
  const rows = [
    makeRow({ key: "a", label: "a", archiveId: "sess-a", project: "/srv/app", state: "working" }),
    makeRow({ key: "z", label: "z", archiveId: "sess-z", project: "/srv/app", archived: true }),
  ];
  const projects = buildTree(
    inputOf(rows, {
      epics: [
        makeEpic({ id: "repo-a/alpha", steering: "", live: false }),
        makeEpic({ id: "repo-a/beta", steering: "sess-z", live: false }),
      ],
    }),
  );
  assert.deepEqual(layout(projectAt(projects, "|/srv/app").ended), {
    "epic:repo-a/alpha": ["epic:repo-a/alpha"],
    "epic:repo-a/beta": ["epic:repo-a/beta"],
  });
});

test("InboxTree carries only a proposed contract on the epic of its id", () => {
  const rows = [makeRow({ key: "a", label: "a", archiveId: "sess-a", project: "/srv/app" })];
  const projects = buildTree(
    inputOf(rows, {
      epics: [makeEpic({ steering: "sess-a" })],
      contracts: [makeContract({ id: "repo-a/alpha", conversation: "sess-a", state: "accepted" })],
    }),
  );
  const node = rowConvo(projects, "a")?.hung[0];
  assert.equal(node?.kind === "epic" ? node.contract : undefined, null);
});

test("InboxTree keeps a stopped session that wrote an accepted contract with no epic in the tree, with the contract", () => {
  const rows = [
    makeRow({
      key: "h1",
      label: "h1",
      archiveId: "sess-1",
      project: "/srv/app",
      host: "",
      kind: "session",
      archiveKind: "headless",
      state: "stopped",
    }),
  ];
  const projects = buildTree(
    inputOf(rows, { contracts: [makeContract({ id: "repo-a/gamma", conversation: "sess-1", state: "accepted" })] }),
  );
  const app = projectAt(projects, "|/srv/app");
  assert.deepEqual(layout(app.convos), { h1: ["contract:repo-a/gamma"] });
  assert.deepEqual(app.ended, []);
});

test("InboxTree keeps an ended epic that carries a proposed contract in the tree, so its conversation waits", () => {
  const rows = [makeRow({ key: "a", label: "a", archiveId: "sess-a", project: "/srv/app" })];
  const projects = buildTree(
    inputOf(rows, {
      epics: [makeEpic({ steering: "sess-a", live: false })],
      contracts: [makeContract({ id: "repo-a/alpha", conversation: "sess-a" })],
    }),
  );
  const app = projectAt(projects, "|/srv/app");
  assert.deepEqual(layout(app.convos), { a: ["epic:repo-a/alpha"] });
  assert.deepEqual(app.ended, []);
  assert.equal(convoWaits(app.convos[0]), true);
});

test("InboxTree places an ended epic with no drawn conversation behind the ended line, even with a proposed contract", () => {
  const projects = buildTree(
    inputOf([], {
      epics: [makeEpic({ steering: "sess-gone", live: false })],
      contracts: [makeContract({ id: "repo-a/alpha", conversation: "sess-gone" })],
    }),
  );
  const app = projectAt(projects, "|/srv/app");
  assert.deepEqual(app.convos, []);
  assert.deepEqual(layout(app.ended), { "epic:repo-a/alpha": ["epic:repo-a/alpha"] });
});

test("WaitsOnYou: a put-off waiting conversation keeps its started place, not a waiting one's", () => {
  const rows = [
    makeRow({ key: "put-off", label: "put off", state: "waiting", putOff: true, started: 10, changed: 10, seen: 10 }),
    makeRow({ key: "working", label: "working", state: "working", started: 1, changed: 1, seen: 1 }),
    makeRow({ key: "rest", label: "rest", state: "done", started: 40, changed: 40, seen: 40 }),
  ];
  assert.deepEqual(labelsOf(treeOf(rows)[0]), ["rest", "put off", "working"]);
});

test("WaitsOnYou: an archived waiting conversation keeps its started place in the archived view, not a waiting one's", () => {
  const rows = [
    makeRow({ key: "waiting", label: "waiting", archiveId: "sess-w", state: "waiting", archived: true, started: 10, changed: 10, seen: 10 }),
    makeRow({ key: "working", label: "working", archiveId: "sess-k", state: "working", archived: true, started: 1, changed: 1, seen: 1 }),
    makeRow({ key: "rest", label: "rest", archiveId: "sess-r", state: "done", archived: true, started: 40, changed: 40, seen: 40 }),
  ];
  assert.deepEqual(labelsOf(treeOf(rows, "archived")[0]), ["rest", "waiting", "working"]);
});

type DesignInit = MessageInitShape<typeof DesignSchema>;

// makeDesign is a design of two or more contracts worked by sess-a, unless the init says otherwise.
function makeDesign(init: DesignInit): Design {
  return create(DesignSchema, { id: "design", title: "Design", conversation: "sess-a", created: 10n, ...init });
}

// designLayout maps each DesignNode of a conversation to the keys of the things that hang under it.
function designLayout(convo: Convo | undefined): Record<string, string[]> {
  assert.ok(convo !== undefined, "the tree draws the conversation");
  return Object.fromEntries((convo.designs ?? []).map((node) => [node.key, node.hung.map((hung) => hung.key)]));
}

test("DesignTree a conversation working two designs gets two DesignNodes, in created order, each holding its contracts and epics in position order", () => {
  const rows = [makeRow({ key: "a", label: "a", archiveId: "sess-a", project: "/srv/app", state: "working" })];
  const projects = buildTree(
    inputOf(rows, {
      epics: [makeEpic({ id: "repo-a/alpha", steering: "sess-a" }), makeEpic({ id: "repo-a/gamma", steering: "sess-a" })],
      contracts: [makeContract({ id: "repo-a/beta", conversation: "sess-a" })],
      designs: [
        makeDesign({ id: "design-late", created: 30n, contracts: [{ id: "repo-a/delta", position: 1n, epic: "repo-a/gamma" }] }),
        makeDesign({
          id: "design-early",
          created: 10n,
          contracts: [
            { id: "repo-a/beta", position: 2n },
            { id: "repo-a/alpha", position: 1n },
          ],
        }),
      ],
    }),
  );
  const convo = rowConvo(projects, "a");
  assert.deepEqual(convo?.designs?.map((node) => node.key), ["design:design-early", "design:design-late"]);
  assert.deepEqual(designLayout(convo), {
    "design:design-early": ["epic:repo-a/alpha", "contract:repo-a/beta"],
    "design:design-late": ["epic:repo-a/gamma"],
  });
  assert.deepEqual(convo?.hung.map((hung) => hung.key), ["epic:repo-a/alpha", "contract:repo-a/beta", "epic:repo-a/gamma"]);
});

test("DesignTree a designless epic of the same conversation comes first in hung, and is in no DesignNode", () => {
  const rows = [makeRow({ key: "a", label: "a", archiveId: "sess-a", project: "/srv/app", state: "working" })];
  const projects = buildTree(
    inputOf(rows, {
      epics: [makeEpic({ id: "repo-a/alpha", steering: "sess-a" }), makeEpic({ id: "repo-a/delta", steering: "sess-a" })],
      designs: [makeDesign({ id: "design-x", contracts: [{ id: "repo-a/alpha", position: 1n }] })],
    }),
  );
  const convo = rowConvo(projects, "a");
  assert.deepEqual(convo?.hung.map((hung) => hung.key), ["epic:repo-a/delta", "epic:repo-a/alpha"]);
  assert.deepEqual(designLayout(convo), { "design:design-x": ["epic:repo-a/alpha"] });
});

test("DesignTree the stand-in design of a contract proposed with no design draws no DesignNode, and its thing hangs in the conversation as it did", () => {
  const rows = [makeRow({ key: "a", label: "a", archiveId: "sess-a", project: "/srv/app", state: "working" })];
  const projects = buildTree(
    inputOf(rows, {
      epics: [makeEpic({ id: "repo-a/alpha", steering: "sess-a" })],
      contracts: [makeContract({ id: "repo-a/beta", conversation: "sess-a" })],
      designs: [
        makeDesign({ id: "repo-a/alpha", ofOne: true, contracts: [{ id: "repo-a/alpha", position: 1n }] }),
        makeDesign({ id: "design-two", contracts: [{ id: "repo-a/beta", position: 1n }] }),
      ],
    }),
  );
  const convo = rowConvo(projects, "a");
  assert.deepEqual(convo?.designs?.map((node) => node.key), ["design:design-two"]);
  assert.deepEqual(convo?.hung.map((hung) => hung.key), ["epic:repo-a/alpha", "contract:repo-a/beta"]);
});

test("DesignTree a real design with one contract is a design like any other, and draws its DesignNode with its one child, round 8", () => {
  const rows = [makeRow({ key: "a", label: "a", archiveId: "sess-a", project: "/srv/app", state: "working" })];
  const projects = buildTree(
    inputOf(rows, {
      epics: [makeEpic({ id: "repo-a/alpha", steering: "sess-a" })],
      designs: [makeDesign({ id: "design-one", ofOne: true, contracts: [{ id: "repo-a/alpha", position: 1n }] })],
    }),
  );
  const convo = rowConvo(projects, "a");
  assert.deepEqual(designLayout(convo), { "design:design-one": ["epic:repo-a/alpha"] });
});

test("DesignTree a design's ended epic stays among its children, and is not folded under the conversation", () => {
  const rows = [makeRow({ key: "a", label: "a", archiveId: "sess-a", project: "/srv/app", state: "working" })];
  const projects = buildTree(
    inputOf(rows, {
      epics: [
        makeEpic({ id: "repo-a/alpha", steering: "sess-a", live: false }),
        makeEpic({ id: "repo-a/gamma", steering: "sess-a", live: false }),
      ],
      designs: [makeDesign({ id: "design-d", contracts: [{ id: "repo-a/alpha", position: 1n }] })],
    }),
  );
  const convo = rowConvo(projects, "a");
  assert.deepEqual(convo?.hung.map((hung) => hung.key), ["epic:repo-a/alpha"]);
  assert.deepEqual(foldedKeysOf(convo), ["epic:repo-a/gamma"]);
  assert.deepEqual(designLayout(convo), { "design:design-d": ["epic:repo-a/alpha"] });
});

test("DesignTree a design with no drawn conversation is its own row, in the project of its first child", () => {
  const projects = buildTree(
    inputOf([], {
      epics: [makeEpic({ id: "repo-a/alpha", steering: "" })],
      designs: [makeDesign({ id: "design-gone", conversation: "sess-gone", contracts: [{ id: "repo-a/alpha", position: 1n }] })],
    }),
  );
  const app = projectAt(projects, "|/srv/app");
  assert.deepEqual(layout(app.convos), { "design:design-gone": ["epic:repo-a/alpha"] });
  assert.equal(app.convos[0].row, null);
  assert.deepEqual(app.convos[0].designs?.map((node) => node.key), ["design:design-gone"]);
});

test("DesignTree a design with no drawn conversation goes behind the ended line only once every child has ended", () => {
  const projects = buildTree(
    inputOf([], {
      epics: [
        makeEpic({ id: "repo-a/alpha", steering: "", live: false }),
        makeEpic({ id: "repo-a/beta", steering: "" }),
        makeEpic({ id: "repo-a/gamma", steering: "", live: false }),
      ],
      designs: [
        makeDesign({ id: "design-done", conversation: "sess-gone", contracts: [{ id: "repo-a/alpha", position: 1n }] }),
        makeDesign({
          id: "design-mixed",
          conversation: "sess-gone",
          contracts: [
            { id: "repo-a/beta", position: 1n },
            { id: "repo-a/gamma", position: 2n },
          ],
        }),
      ],
    }),
  );
  const app = projectAt(projects, "|/srv/app");
  assert.deepEqual(layout(app.convos), { "design:design-mixed": ["epic:repo-a/beta", "epic:repo-a/gamma"] });
  assert.deepEqual(layout(app.ended), { "design:design-done": ["epic:repo-a/alpha"] });
});

test("DesignTree a drawn conversation that works a design with no drawn child gets its DesignNode, with nothing hung", () => {
  const rows = [makeRow({ key: "a", label: "a", archiveId: "sess-a", project: "/srv/app", state: "working" })];
  const projects = buildTree(
    inputOf(rows, {
      epics: [makeEpic({ id: "repo-a/alpha", steering: "sess-a" })],
      designs: [makeDesign({ id: "design-idle", contracts: [{ id: "repo-a/omega", position: 1n }] })],
    }),
  );
  const convo = rowConvo(projects, "a");
  assert.deepEqual(convo?.designs?.map((node) => node.key), ["design:design-idle"]);
  assert.deepEqual(designLayout(convo), { "design:design-idle": [] });
  assert.deepEqual(convo?.hung.map((hung) => hung.key), ["epic:repo-a/alpha"]);
});
