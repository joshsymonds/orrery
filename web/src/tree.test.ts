import { create } from "@bufbuild/protobuf";
import { HeadlessSessionSchema, PaneSchema } from "./gen/orrery/v1/orrery_pb";
import assert from "node:assert/strict";
import { test } from "node:test";

import { buildTree, projectCheckout, projectOf, scheduleRoutes, type Project, type View } from "./tree";
import { ScheduleSchema } from "./gen/orrery/v1/schedules_pb";
import { scheduleProject } from "./schedules";
import { rowsFrom, type Row } from "./rows";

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
  return buildTree({ rows, host: serving, view });
}

function labelsOf(project: Project): string[] {
  return project.convos.map((convo) => convo.row.label);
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

// projectAt is the project with the key: `${host}|${dir}`, or "nodir".
function projectAt(projects: Project[], key: string): Project {
  const project = projects.find((candidate) => candidate.key === key);
  assert.ok(project !== undefined, `a project keyed ${key}`);
  return project;
}

test("InboxTree moves a conversation serve reports ended behind its project's ended line, and keeps the rest in the tree", () => {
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
  const projects = treeOf(rows);
  const app = projectAt(projects, "|/srv/app");
  assert.deepEqual(app.convos.map((convo) => convo.key), ["l"]);
  assert.deepEqual(app.ended.map((convo) => convo.key), ["d"]);
  assert.deepEqual(projectAt(projects, "nodir").ended.map((convo) => convo.key), ["h"]);
});

test("InboxTree archived view draws an archived conversation serve reports ended in the tree, with no ended line", () => {
  const rows = [
    makeRow({ key: "a", label: "a", archiveId: "sess-a", project: "/srv/app", archived: true, ended: true }),
    makeRow({ key: "b", label: "b", archiveId: "sess-b", project: "/srv/app", ended: true }),
  ];
  const app = projectAt(treeOf(rows, "archived"), "|/srv/app");
  assert.deepEqual(app.convos.map((convo) => convo.key), ["a"]);
  assert.deepEqual(app.ended, []);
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
  const nodir = projectAt(treeOf(rows), "nodir");
  assert.deepEqual(nodir.convos.map((convo) => convo.row.label), ["h1", "h4"]);
  assert.deepEqual(nodir.ended.map((convo) => convo.row.label), ["h2", "h3"]);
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

test("Service conversations group by repository across checkouts, never by label or directory", () => {
  const rows = [
    { id: "talk", repositoryId: "one", dir: "/checkout/app/src", host: "remote", label: "Scheduler", started: 30n },
    { id: "local", repositoryId: "one", dir: "/root/app/lib", host: serving, started: 25n },
    { id: "branch", repositoryId: "one", dir: "/checkout/app.worktrees/change", host: "remote" },
    { id: "other", repositoryId: "two", dir: "/root/app", label: "Shipper", started: 20n },
    { id: "idle", repositoryId: "two", dir: "/root/app", serviceRole: "shipper", roleStatus: "Idle" },
    { id: "held", repositoryId: "one", dir: "/root/app", serviceRole: "shipper", roleStatus: "Held" },
    { id: "fleet", serviceRole: "scheduler", roleStatus: "dock available" },
  ].map(fields => create(HeadlessSessionSchema, fields));
  const projects = treeOf(rowsFrom([], [], rows));
  assert.deepEqual(projects.map(project => project.convos.map(c => c.row.id)),
    [["fleet"], ["held", "talk", "local", "branch"], ["idle", "other"]]);
  assert.equal(projects[1].dir, "/root/app");
  assert.equal(projects[1].convos[1].row.host, "remote");
  const routes = scheduleRoutes(rowsFrom([], [], rows), serving);
  for (const {id, dir, host} of rows.filter(r => r.repositoryId === "one" && !r.serviceRole)) {
    const checkout = projectCheckout(projects[1], serving, "session:" + id);
    assert.deepEqual([checkout.host, checkout.dir], [host, dir]);
    const schedule = create(ScheduleSchema, {project:{host, dir}});
    assert.equal(scheduleProject(schedule, serving, routes).key, projects[1].key);
  }
  assert.deepEqual(treeOf(rowsFrom([], [], rows.reverse())), projects);
});

test("Service conversations keep repository routes as unrelated rows come and go", () => {
  const shipper = makeRow({key:"s", label:"Shipper", repositoryId:"one", serviceRole:"shipper"});
  const talk = makeRow({key:"t", label:"Talk", repositoryId:"one"});
  const local = makeRow({key:"p", label:"Local"});
  const [project] = treeOf([talk, shipper]);
  const dirKey = projectOf(shipper.project, shipper.host, serving).key;
  assert.notEqual(project.key, dirKey);
  assert.equal(scheduleRoutes([shipper], serving).get(dirKey), project.key);
  assert.equal(scheduleRoutes([shipper, local], serving).get(dirKey), dirKey);
  const distinct = treeOf([talk, shipper, local]);
  assert.equal(distinct.length, 2);
  assert.deepEqual(labelsOf(distinct.find(p => p.key === project.key)!), ["Shipper", "Talk"]);
});

test("A mapped terminal shares one card with its Shipper with or without engine work", () => {
  const pane = create(PaneSchema, {id:"%2", host:"dock", cwd:"/work/app", claudeSession:"active", repositoryId:"opaque"});
  const shipper = create(HeadlessSessionSchema, {id:"ship", serviceRole:"shipper", dir:"/repo", repositoryId:"opaque"});
  const work = create(HeadlessSessionSchema, {id:"work", host:"dock", dir:pane.cwd, repositoryId:"opaque"});
  for (const sessions of [[shipper], [work, shipper]]) {
    const projects = treeOf(rowsFrom([pane], [], sessions));
    assert.equal(projects.length, 1);
    assert.equal(projects[0].convos[0].row.id, shipper.id);
    assert.equal(projects[0].convos.length, sessions.length + 1);
  }
});

test("Mapped checkout and schedule destinations stay exact for independent repositories named like worktrees", () => {
  const rows = ["/work/app", "/work/app.worktrees/demo"].map((project, i) =>
    makeRow({key:String(i), label:"Work", project, repositoryId:"repo" + i}));
  const projects = treeOf(rows);
  const routes = scheduleRoutes(rows, serving);
  assert.equal(projects.length, 2);
  for (const row of rows) {
    const group = projects.find(p => p.convos[0].key === row.key)!;
    const checkout = projectCheckout(group, serving, row.key);
    const schedule = create(ScheduleSchema, {project:{host:row.host, dir:row.project}});
    assert.equal(scheduleProject(schedule, serving, routes).key, group.key);
    assert.equal(checkout.dir, row.project);
    assert.equal(checkout.path, row.project);
  }
});

test("Opening a Shipper's project keeps its own checkout beside newer remote work", () => {
  const ship = makeRow({ key: "ship", label: "Shipper", serviceRole: "shipper", repositoryId: "one" });
  const remote = makeRow({ key: "work", label: "Work", host: "dock", project: "/remote/app", repositoryId: "one", started: 20 });
  const [project] = treeOf([remote, ship]);
  assert.equal(projectCheckout(project, serving, ship.key).dir, ship.project);
  assert.equal(projectCheckout(project, serving, remote.key).dir, remote.project);
});

test("A schedule without listed conversations retains its exact checkout", () => {
  const dir = "/work/app.worktrees/demo";
  const schedule = create(ScheduleSchema, { project: { host: "dock", dir } });
  const project = scheduleProject(schedule, serving, scheduleRoutes([], serving));
  assert.equal(project.dir, dir);
  assert.equal(project.key, "dock|" + dir);
});

test("A server-cleaned schedule path finds its checkout even when the listed directory has a trailing slash", () => {
  const work = makeRow({ key: "work", label: "Work", repositoryId: "one", project: "/checkout/app/" });
  const schedule = create(ScheduleSchema, { project: { host: serving, dir: "/checkout/app" } });
  const routes = scheduleRoutes([work], serving);
  assert.equal(scheduleProject(schedule, serving, routes).key, treeOf([work])[0].key);
});

test("remote schedule beneath a listed Shipper remains on its card after the pane closes", () => {
  const rows = ["/work/app", "/work/app.worktrees/demo"].map((project, i) =>
    makeRow({ key: String(i), label: "Shipper", host: "dock", serviceRole: "shipper", project, repositoryId: "repo" + i }));
  const routes = scheduleRoutes(rows, serving);
  for (const row of rows) {
    const schedule = create(ScheduleSchema, { project: { host: row.host, dir: row.project + "/src" } });
    assert.equal(scheduleProject(schedule, serving, routes).key, treeOf([row])[0].key);
  }
});
