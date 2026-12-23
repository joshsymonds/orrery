import assert from "node:assert/strict";
import { test } from "node:test";

import { type Row } from "./rows";
import { flyoutOf, type FlyoutRow, railTiles, type RailTileModel } from "./railtiles";
import { buildTree, type Project, type TreeInput } from "./tree";

const serving = "halyard";

function makeRow(init: Partial<Row> & Pick<Row, "key" | "label">): Row {
  return {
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
    putOff: false,
    archiveKind: "session",
    tool: "",
    ...init,
  };
}

// inputOf is the tree input of the rows, in the inbox at the serving host, unless the init says otherwise.
function inputOf(rows: Row[], init: Partial<TreeInput> = {}): TreeInput {
  return { rows, host: serving, view: "inbox", ...init };
}

// tileOf is the model of the project with the key.
function tileOf(tiles: RailTileModel[], key: string): RailTileModel {
  const tile = tiles.find((candidate) => candidate.key === key);
  assert.ok(tile !== undefined, `a tile keyed ${key}`);
  return tile;
}

test("InboxRail keeps the tree's project order, one tile per project", () => {
  const rows = [
    makeRow({ key: "a", label: "a", project: "/srv/zeta" }),
    makeRow({ key: "b", label: "b", project: "/srv/alpha" }),
    makeRow({ key: "c", label: "c", project: "/srv/mid" }),
  ];
  const projects = buildTree(inputOf(rows));
  assert.deepEqual(
    railTiles(projects, "").map((tile) => tile.key),
    ["|/srv/alpha", "|/srv/mid", "|/srv/zeta"],
  );
});

test("InboxRail gives each tile its project's whole name, even where two names share their first letters", () => {
  const rows = [
    makeRow({ key: "a", label: "a", project: "/srv/lighthouse" }),
    makeRow({ key: "b", label: "b", project: "/srv/lilac" }),
    makeRow({ key: "c", label: "c", project: "/srv/tide" }),
  ];
  const tiles = railTiles(buildTree(inputOf(rows)), "");
  assert.deepEqual(
    tiles.map((tile) => tile.name),
    ["lighthouse", "lilac", "tide"],
  );
});

test("InboxRail makes a tile quiet when nothing in its project waits on you and nothing is new, and only then", () => {
  const rows = [
    makeRow({ key: "w", label: "w", project: "/srv/waiting", state: "waiting" }),
    makeRow({ key: "u", label: "u", project: "/srv/new", state: "done", unseen: true }),
    makeRow({ key: "r", label: "r", project: "/srv/rest", state: "working" }),
    makeRow({ key: "e", label: "e", project: "/srv/ended", state: "stopped", archiveKind: "headless", unseen: true, ended: true }),
  ];
  const tiles = railTiles(buildTree(inputOf(rows)), "");
  assert.equal(tileOf(tiles, "|/srv/waiting").quiet, false, "a project with a row that waits is not quiet");
  assert.equal(tileOf(tiles, "|/srv/new").quiet, false, "a project with an unseen row is not quiet");
  assert.equal(tileOf(tiles, "|/srv/rest").quiet, true, "a working project with nothing waiting or new is quiet");
  assert.equal(tileOf(tiles, "|/srv/ended").quiet, false, "an unseen row behind the ended line is new");
});

test("InboxRail counts a project's waiting conversations as the tree does", () => {
  const rows = [
    makeRow({ key: "w", label: "w", archiveId: "sess-w", project: "/srv/app", state: "waiting" }),
    makeRow({ key: "v", label: "v", archiveId: "sess-v", project: "/srv/app", state: "waiting" }),
    makeRow({ key: "p", label: "p", archiveId: "sess-p", project: "/srv/app", state: "waiting", putOff: true }),
    makeRow({ key: "q", label: "q", archiveId: "sess-q", project: "/srv/quiet", state: "done" }),
  ];
  const tiles = railTiles(buildTree(inputOf(rows)), "");
  assert.equal(tileOf(tiles, "|/srv/app").n, 2);
  assert.equal(tileOf(tiles, "|/srv/quiet").n, 0);
});

test("InboxRail is live for a project whose conversation works", () => {
  const rows = [
    makeRow({ key: "w", label: "w", archiveId: "sess-w", project: "/srv/working", state: "working" }),
    makeRow({ key: "r", label: "r", archiveId: "sess-r", project: "/srv/rest", state: "done" }),
  ];
  const tiles = railTiles(buildTree(inputOf(rows)), "");
  assert.deepEqual(
    tiles.map((tile) => [tile.key, tile.live]),
    [
      ["|/srv/rest", false],
      ["|/srv/working", true],
    ],
  );
});

test("InboxRail is fresh for a project with an unseen conversation", () => {
  const rows = [
    makeRow({ key: "u", label: "u", project: "/srv/new", state: "done", unseen: true }),
    makeRow({ key: "s", label: "s", project: "/srv/seen", state: "done", unseen: false }),
  ];
  const tiles = railTiles(buildTree(inputOf(rows)), "");
  assert.deepEqual(
    tiles.map((tile) => [tile.key, tile.fresh]),
    [
      ["|/srv/new", true],
      ["|/srv/seen", false],
    ],
  );
});

test("InboxRail marks only the project that holds the open conversation, in the tree or behind the ended line, or project key", () => {
  const rows = [
    makeRow({ key: "a", label: "a", archiveId: "sess-a", project: "/srv/one" }),
    makeRow({ key: "b", label: "b", archiveId: "sess-b", project: "/srv/two" }),
    makeRow({ key: "e", label: "e", archiveId: "sess-e", project: "/srv/two", state: "stopped", ended: true }),
  ];
  const projects = buildTree(inputOf(rows));
  const curKeys = (open: string): string[] =>
    railTiles(projects, open)
      .filter((tile) => tile.cur)
      .map((tile) => tile.key);
  assert.deepEqual(curKeys("a"), ["|/srv/one"]);
  assert.deepEqual(curKeys("e"), ["|/srv/two"]);
  assert.deepEqual(curKeys("|/srv/two"), ["|/srv/two"]);
  assert.deepEqual(curKeys(""), []);
  assert.deepEqual(curKeys("b-not-open"), []);
});

test("InboxRail titles a tile with its name, and with its waiting count when one waits", () => {
  const rows = [
    makeRow({ key: "w", label: "w", archiveId: "sess-w", project: "/srv/app", state: "waiting" }),
    makeRow({ key: "v", label: "v", archiveId: "sess-v", project: "/srv/app", state: "waiting" }),
    makeRow({ key: "x", label: "x", archiveId: "sess-x", project: "/srv/lone", state: "waiting" }),
    makeRow({ key: "r", label: "r", archiveId: "sess-r", project: "/srv/rest", state: "done" }),
  ];
  const tiles = railTiles(buildTree(inputOf(rows)), "");
  assert.equal(tileOf(tiles, "|/srv/app").title, "app: 2 wait on you");
  assert.equal(tileOf(tiles, "|/srv/lone").title, "lone: 1 waits on you");
  assert.equal(tileOf(tiles, "|/srv/rest").title, "rest");
});

// flyoutProject is one project of each kind of row a flyout draws, at /srv/app on the serving host:
// - w-old and w-new wait on you, changed at 100 and 300, and w-new is also unseen;
// - d is a seen done row;
// - u is a done row, unseen; e is an unseen headless row serve reports ended, so it is behind the ended line;
// - s is a seen done row, and ended-seen is a seen headless row serve reports ended, behind the ended line.
function flyoutProject(): Project {
  const rows = [
    makeRow({ key: "w-old", label: "old ask", archiveId: "sess-wo", state: "waiting", changed: 100 }),
    makeRow({ key: "w-new", label: "new ask", archiveId: "sess-wn", state: "waiting", changed: 300, unseen: true }),
    makeRow({ key: "d", label: "done", archiveId: "sess-d", state: "done", changed: 50 }),
    makeRow({ key: "u", label: "fresh", archiveId: "sess-u", state: "done", changed: 400, unseen: true }),
    makeRow({ key: "s", label: "seen", archiveId: "sess-s", state: "done", changed: 20 }),
    makeRow({ key: "e", label: "ended fresh", archiveId: "sess-e", state: "stopped", archiveKind: "headless", changed: 10, unseen: true, ended: true }),
    makeRow({ key: "ended-seen", label: "ended seen", archiveId: "sess-x", state: "stopped", archiveKind: "headless", changed: 5, ended: true }),
  ];
  const projects = buildTree(inputOf(rows));
  assert.equal(projects.length, 1, "the rows are one project");
  return projects[0];
}

// keysOf is each flyout row's item key, in order.
function keysOf(rows: readonly FlyoutRow[]): string[] {
  return rows.map((row) => row.key);
}

test("ProjectFlyout names the project and its path, and counts what waits and what is new in words", () => {
  const model = flyoutOf(flyoutProject());
  assert.equal(model.key, "|/srv/app");
  assert.equal(model.name, "app");
  assert.equal(model.path, "/srv/app");
  assert.equal(model.waits, "2 wait", "the two waiting rows wait");
  assert.equal(model.fresh, "3 new", "w-new, u and the ended e are unseen");
});

test("ProjectFlyout says waits for one, and draws no count for nothing", () => {
  const one = buildTree(inputOf([makeRow({ key: "w", label: "w", state: "waiting" })]))[0];
  assert.equal(flyoutOf(one).waits, "1 waits");
  assert.equal(flyoutOf(one).fresh, "", "nothing is new");
  const none = buildTree(inputOf([makeRow({ key: "s", label: "s", state: "done" })]))[0];
  assert.equal(flyoutOf(none).waits, "", "nothing waits");
});

test("ProjectFlyout lists what waits on you oldest first, as w scoped to the project does, then the new rows not already listed", () => {
  const model = flyoutOf(flyoutProject());
  assert.deepEqual(keysOf(model.rows), ["w-old", "w-new", "u", "e"]);
});

test("ProjectFlyout carries a conversation's row, so the flyout draws its title, age and second line from it", () => {
  const model = flyoutOf(flyoutProject());
  const row = model.rows.find((candidate) => candidate.key === "w-old");
  assert.ok(row !== undefined, "w-old is listed");
  assert.equal(row.row.label, "old ask");
});

test("ProjectFlyout counts the rest: the tree's other conversations, none waiting, and the conversations behind the ended line", () => {
  // The tree holds w-old, w-new, d, u and s: three are listed, so d and s are the two more. Behind the ended line are e and
  // ended-seen.
  assert.equal(flyoutOf(flyoutProject()).rest, "and 2 more, none waiting · 2 ended");
});

test("ProjectFlyout's rest line drops a zero part, and is empty when there is no rest", () => {
  const tree = buildTree(inputOf([makeRow({ key: "w", label: "w", state: "waiting" }), makeRow({ key: "s", label: "s" })]))[0];
  assert.equal(flyoutOf(tree).rest, "and 1 more, none waiting");
  const ended = buildTree(
    inputOf([
      makeRow({ key: "w", label: "w", state: "waiting" }),
      makeRow({ key: "e", label: "e", state: "stopped", archiveKind: "headless", ended: true }),
    ]),
  )[0];
  assert.equal(flyoutOf(ended).rest, "1 ended");
  const alone = buildTree(inputOf([makeRow({ key: "w", label: "w", state: "waiting" })]))[0];
  assert.equal(flyoutOf(alone).rest, "");
});

test("ProjectFlyout of a quiet project lists no rows, so a click on its tile opens the project's page", () => {
  const quiet = buildTree(inputOf([makeRow({ key: "s", label: "s" })]))[0];
  const model = flyoutOf(quiet);
  assert.deepEqual(model.rows, []);
  assert.equal(model.rest, "and 1 more, none waiting");
});
