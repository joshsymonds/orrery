import assert from "node:assert/strict";
import { test } from "node:test";

import { countsOf, narrow, projectWaiting, search, waitOrder } from "./treefilter";
import { buildTree, projectOf, type Project, type TreeInput } from "./tree";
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

// inputOf is the tree input of the rows, in the inbox at the serving host, unless the init says otherwise.
function inputOf(rows: Row[], init: Partial<TreeInput> = {}): TreeInput {
  return { rows, host: serving, view: "inbox", ...init };
}

// projectAt is the project keyed as the tree keys it: `${host}|${dir}`, or "nodir".
function projectAt(projects: Project[], key: string): Project {
  const project = projects.find((candidate) => candidate.key === key);
  assert.ok(project !== undefined, `a project keyed ${key}`);
  return project;
}

// keysOf is the key of each conversation in the tree, in order.
function keysOf(projects: Project[]): string[] {
  return projects.flatMap((project) => project.convos.map((convo) => convo.key));
}

test("InboxTree counts each waiting conversation once, and none behind the ended line", () => {
  const rows = [
    makeRow({ key: "d", label: "d", archiveId: "sess-d", state: "done" }),
    makeRow({ key: "w", label: "w", archiveId: "sess-w", state: "waiting" }),
    makeRow({ key: "v", label: "v", archiveId: "sess-v", project: "/srv/other", state: "waiting" }),
    makeRow({ key: "e", label: "e", archiveId: "sess-e", state: "waiting", ended: true }),
  ];
  assert.equal(countsOf(buildTree(inputOf(rows.slice(0, 1)))).waiting, 0);
  assert.equal(countsOf(buildTree(inputOf(rows))).waiting, 2);
});

test("InboxTree counts each unseen row once, in the tree or behind the ended line", () => {
  const rows = [
    makeRow({ key: "u1", label: "u1", archiveId: "sess-u1", state: "done", unseen: true }),
    makeRow({ key: "x", label: "x", archiveId: "sess-x", state: "done", unseen: true }),
    makeRow({ key: "s", label: "s", archiveId: "sess-s", state: "done" }),
    makeRow({
      key: "h",
      label: "h",
      archiveId: "sess-h",
      project: "",
      host: "",
      kind: "session",
      archiveKind: "headless",
      state: "stopped",
      unseen: true,
      ended: true,
    }),
  ];
  const projects = buildTree(inputOf(rows));
  assert.equal(countsOf(projects).fresh, 3);
});

test("InboxTree a folded project's waiting number is the count over that project alone", () => {
  const rows = [
    makeRow({ key: "a", label: "a", archiveId: "sess-a", project: "/srv/app", state: "waiting" }),
    makeRow({ key: "w", label: "w", archiveId: "sess-w", project: "/srv/app", state: "waiting" }),
    makeRow({ key: "q", label: "q", archiveId: "sess-q", project: "/srv/quiet", state: "done" }),
  ];
  const projects = buildTree(inputOf(rows));
  const app = projectAt(projects, "|/srv/app");
  const quiet = projectAt(projects, "|/srv/quiet");
  assert.equal(projectWaiting(app), 2);
  assert.equal(projectWaiting(quiet), 0);
  assert.equal(countsOf(projects).waiting, projects.reduce((sum, project) => sum + projectWaiting(project), 0));
});

test("InboxTree narrows to the conversations that wait, dropping the ended line and each project with none", () => {
  const rows = [
    makeRow({ key: "w", label: "w", archiveId: "sess-w", project: "/srv/app", state: "waiting", changed: 30 }),
    makeRow({ key: "d", label: "d", archiveId: "sess-d", project: "/srv/app", state: "done", changed: 20 }),
    makeRow({ key: "e", label: "e", archiveId: "sess-e", project: "/srv/app", state: "stopped", changed: 10, ended: true }),
    makeRow({ key: "q", label: "q", archiveId: "sess-q", project: "/srv/quiet", state: "done", changed: 5 }),
  ];
  const projects = buildTree(inputOf(rows));
  assert.deepEqual(projectAt(projects, "|/srv/app").ended.map((convo) => convo.key), ["e"]);
  const waiting = narrow(projects, "waiting");
  assert.deepEqual(waiting.map((project) => project.name), ["app"]);
  assert.deepEqual(keysOf(waiting), ["w"]);
  assert.deepEqual(waiting[0].ended, []);
});

test("InboxTree narrows to unseen rows, in the tree or behind the ended line, with no ended line kept", () => {
  const rows = [
    makeRow({ key: "u1", label: "u1", archiveId: "sess-u1", state: "done", unseen: true }),
    makeRow({ key: "x", label: "x", archiveId: "sess-x", state: "done", unseen: true }),
    makeRow({ key: "s", label: "s", archiveId: "sess-s", state: "done" }),
    makeRow({
      key: "h",
      label: "h",
      archiveId: "sess-h",
      project: "",
      host: "",
      kind: "session",
      archiveKind: "headless",
      state: "stopped",
      unseen: true,
      ended: true,
    }),
  ];
  const fresh = narrow(buildTree(inputOf(rows)), "new");
  assert.deepEqual(keysOf(fresh).sort(), ["h", "u1", "x"]);
  assert.deepEqual(fresh.flatMap((project) => project.ended), []);
});

test("InboxTree narrow with no filter returns the projects unchanged", () => {
  const rows = [makeRow({ key: "a", label: "a", archiveId: "sess-a", state: "done" })];
  const projects = buildTree(inputOf(rows));
  assert.deepEqual(narrow(projects, ""), projects);
});

test("InboxTree waitOrder lists each waiting conversation oldest change first, ties by key, and skips the ones the count skips", () => {
  const rows = [
    makeRow({ key: "w", label: "w", archiveId: "sess-w", state: "waiting", changed: 30 }),
    makeRow({ key: "z", label: "z", archiveId: "sess-z", project: "/srv/other", state: "waiting", changed: 10 }),
    makeRow({ key: "a", label: "a", archiveId: "sess-a", state: "waiting", changed: 10 }),
    makeRow({ key: "p", label: "p", archiveId: "sess-p", state: "waiting", putOff: true, changed: 1 }),
    makeRow({ key: "d", label: "d", archiveId: "sess-d", state: "done", changed: 1 }),
  ];
  assert.deepEqual(waitOrder(buildTree(inputOf(rows))), ["a", "z", "w"]);
});

test("InboxTree search ignores case and needs every word to match", () => {
  const projects = searchTree();
  assert.deepEqual(search(projects, ["ALPHA"]).map((project) => project.name), ["lighthouse"]);
  assert.deepEqual(search(projects, ["alpha", "lighthouse"]).map((project) => project.name), ["lighthouse"]);
  assert.deepEqual(search(projects, ["alpha", "brine"]), []);
});

test("InboxTree search keeps only the conversations that match, in the tree and behind the ended line", () => {
  const [project, ...others] = search(searchTree(), ["quay"]);
  assert.deepEqual(others, []);
  assert.deepEqual([project.convos.map((convo) => convo.key), project.ended.map((convo) => convo.key)], [["c"], ["e"]]);
});

test("InboxTree search finds a conversation by its state, its host, and its project's path", () => {
  const projects = searchTree();
  assert.deepEqual(keysOf(search(projects, ["waiting"])), ["b"]);
  assert.deepEqual(keysOf(search(projects, ["brine"])), ["b"]);
  assert.deepEqual(search(projects, ["~/code"]).map((project) => project.name), ["lighthouse"]);
});

test("InboxTree search returns nothing when no word matches", () => {
  assert.deepEqual(search(searchTree(), ["zebra"]), []);
});

test("InboxTree search keeps a project held by scheduled work alone, found by its own words", () => {
  const bare: Project = { ...projectOf("/home/owner/code/tidepool", serving, serving), convos: [], ended: [] };
  assert.deepEqual(search([bare], ["tidepool"]).map((project) => project.name), ["tidepool"]);
  assert.deepEqual(search([bare], ["zebra"]), []);
});

// searchTree is two projects: lighthouse, with alpha and quay in the tree and quay-old behind the ended line, and
// /srv/other on brine, where beta waits.
function searchTree(): Project[] {
  const lighthouse = { project: "/home/owner/code/lighthouse", host: serving };
  return buildTree(
    inputOf([
      makeRow({ key: "a", label: "alpha convo", archiveId: "sess-a", ...lighthouse }),
      makeRow({ key: "c", label: "quay convo", archiveId: "sess-c", ...lighthouse }),
      makeRow({ key: "e", label: "quay old", archiveId: "sess-e", state: "stopped", ended: true, ...lighthouse }),
      makeRow({ key: "b", label: "beta convo", archiveId: "sess-b", project: "/srv/other", host: "brine", state: "waiting" }),
    ]),
  );
}

test("WaitsOnYou: a put-off waiting conversation is left out of every waiting count, and counts again once it is not put off", () => {
  const withRow = (putOff: boolean) =>
    buildTree(inputOf([makeRow({ key: "p", label: "p", archiveId: "sess-p", project: "/srv/app", state: "waiting", putOff, changed: 30, seen: 30 })]));
  const off = withRow(true);
  assert.equal(countsOf(off).waiting, 0);
  assert.equal(projectWaiting(projectAt(off, "|/srv/app")), 0);
  assert.deepEqual(waitOrder(off), []);
  assert.deepEqual(narrow(off, "waiting"), []);
  const on = withRow(false);
  assert.equal(countsOf(on).waiting, 1);
  assert.equal(projectWaiting(projectAt(on, "|/srv/app")), 1);
  assert.deepEqual(waitOrder(on), ["p"]);
  assert.deepEqual(narrow(on, "waiting").map((project) => project.name), ["app"]);
});

test("WaitsOnYou: an archived waiting conversation is left out of projectWaiting, waitOrder and narrow", () => {
  const projects = buildTree(
    inputOf([
      makeRow({ key: "a", label: "a", archiveId: "sess-a", project: "/srv/app", state: "waiting", archived: true }),
      makeRow({ key: "b", label: "b", archiveId: "sess-b", project: "/srv/app", state: "done" }),
    ]),
  );
  assert.equal(projectWaiting(projectAt(projects, "|/srv/app")), 0);
  assert.deepEqual(waitOrder(projects), []);
  assert.deepEqual(narrow(projects, "waiting"), []);
});

test("WaitsOnYou: an archived waiting conversation in the archived view counts nothing", () => {
  const projects = buildTree(
    inputOf([makeRow({ key: "a", label: "a", archiveId: "sess-a", project: "/srv/app", state: "waiting", archived: true, changed: 30, seen: 30 })], {
      view: "archived",
    }),
  );
  assert.equal(countsOf(projects).waiting, 0);
  assert.deepEqual(waitOrder(projects), []);
  assert.deepEqual(narrow(projects, "waiting"), []);
});
