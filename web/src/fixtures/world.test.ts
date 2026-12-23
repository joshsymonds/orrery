// The fixture world: the host, the directories and the conversations the fixture slices hold. The conversations
// are read the way the inbox reads them, through rowsFrom over the sample slices, and the instant is the fixtures' own.

import assert from "node:assert/strict";
import { test } from "node:test";

import { rowsFrom, type Row } from "../rows";
import { buildTree, type Convo, type Project } from "../tree";
import { at, liveEpoch } from "./clock";
import { sampleSlices } from "./slices";

// rows are the fixture conversations, one row each, as load.ts reads the panes and the headless sessions.
const rows = rowsFrom(sampleSlices.panes.panes, sampleSlices.sessions.sessions, sampleSlices.headless.sessions);

// treeInput is the fixture world the inbox tree places, as the page places it on the serving host.
const treeInput = {
  rows,
  host: sampleSlices.host.host,
};
const inboxTree = buildTree({ ...treeInput, view: "inbox" });
const archivedTree = buildTree({ ...treeInput, view: "archived" });

// drawnConvo is the conversation the tree draws for the row key. It fails the test when the tree draws none.
function drawnConvo(tree: Project[], rowKey: string): Convo {
  const convo = tree.flatMap((project) => project.convos).find((candidate) => candidate.key === rowKey);
  assert.ok(convo !== undefined, `the tree draws the conversation ${rowKey}`);
  return convo;
}

// titled is the fixture row whose title, its line, is title. The fixtures hold each title once.
function titled(title: string): Row {
  const found = rows.filter((row) => row.label === title);
  assert.equal(found.length, 1, `the fixtures hold one conversation titled "${title}"`);
  return found[0];
}

test("FixtureWorld: Host.Status serves host halyard", () => {
  assert.equal(sampleSlices.host.host, "halyard");
});

test("FixtureWorld: Host.Status reports its stats: cpu 12%, ram 14G, disk 49% and net ↓1M ↑298K", () => {
  assert.deepEqual(
    sampleSlices.host.stats.map((stat) => [stat.label, stat.value]),
    [["cpu", "12%"], ["ram", "14G"], ["disk", "49%"], ["net", "↓1M ↑298K"]],
  );
});

test("FixtureWorld: every pane sits on host halyard but kelp's, which sits on host brine", () => {
  const elsewhere = rows.filter((row) => row.kind === "pane" && row.host !== "halyard").map((row) => [row.host, row.label]);
  assert.deepEqual(elsewhere, [["brine", "Kelp bed survey importer"]]);
});

test("FixtureWorld: the conversations sit in the directories lighthouse, tidepool, commonframe, almanac, orrery, orchard, kelp and the home directory", () => {
  const projects = [...new Set(rows.map((row) => row.project))].sort();
  assert.deepEqual(projects, [
    "/home/owner",
    "/home/owner/code/almanac",
    "/home/owner/code/kelp",
    "/home/owner/code/lighthouse",
    "/home/owner/code/orchard",
    "/home/owner/code/orrery",
    "/home/owner/code/tidepool",
    "/home/owner/work/commonframe",
  ]);
});

test("FixtureWorld: the fixtures hold 20 conversations, two of them archived", () => {
  assert.equal(rows.length, 20);
});

// Each conversation by its title, its state and its directory. The directory is the row's project.
const conversations: [title: string, state: string, dir: string, project: string][] = [
  ["Retry backoff and jitter for the telemetry uploader", "working", "lighthouse", "/home/owner/code/lighthouse"],
  ["Export the rota as CSV", "done", "lighthouse", "/home/owner/code/lighthouse"],
  ["Why the roster page is slow past forty shifts", "waiting", "tidepool", "/home/owner/code/tidepool"],
  ["Alert the harbour office when a table changes", "waiting", "tidepool", "/home/owner/code/tidepool"],
  ["Offline tables for the tide page", "done", "tidepool", "/home/owner/code/tidepool"],
  ["Started from the shell: buoy-feeds", "done", "tidepool", "/home/owner/code/tidepool"],
  ["Holder scopes for the tide API", "done", "tidepool", "/home/owner/code/tidepool"],
  ["Eviction for the tide cache", "done", "tidepool", "/home/owner/code/tidepool"],
  ["Tide table cache warm-up", "stopped", "tidepool", "/home/owner/code/tidepool"],
  ["Merging main into the story-out client branch", "waiting", "commonframe", "/home/owner/work/commonframe"],
  ["Phase endpoint returns ISO dates", "done", "almanac", "/home/owner/code/almanac"],
  ["The 2027 ephemeris import", "interrupted", "almanac", "/home/owner/code/almanac"],
  ["Follow-ups from the round-5 review", "done", "orrery", "/home/owner/code/orrery"],
  ["Parser tests for nested scion grafting", "done", "orchard", "/home/owner/code/orchard"],
  ["Kelp bed survey importer", "failed", "kelp", "/home/owner/code/kelp"],
  ["Swapping the phone’s font for a subset", "waiting", "the home directory", "/home/owner"],
  ["Serving the buoy feeds", "working", "tidepool", "/home/owner/code/tidepool"],
  ["Moon phase rounding at the date line", "done", "almanac", "/home/owner/code/almanac"],
  ["Leap-second table refresh", "done", "almanac", "/home/owner/code/almanac"],
];

for (const [title, state, dir, project] of conversations) {
  test(`FixtureWorld: "${title}" is ${state} in ${dir}`, () => {
    const row = titled(title);
    assert.equal(row.state, state, `"${title}" is ${state}`);
    assert.equal(row.project, project, `"${title}" sits in ${project}`);
  });
}

// The two archived sessions of almanac: each is done, archived, and seen after it changed, and its summary is the line it draws.
const archivedSessions: [title: string, changed: string, summary: string][] = [
  ["Moon phase rounding at the date line", "@-9d 14:00", "Fixed and merged."],
  ["Leap-second table refresh", "@-12d 14:00", "The table is current to 2027."],
];

for (const [title, changed, summary] of archivedSessions) {
  test(`FixtureWorld: "${title}" is an archived done session in almanac, changed ${changed} and seen after it`, () => {
    const row = titled(title);
    assert.deepEqual(
      [row.archived, row.archiveKind, row.state, row.project, row.changed, row.summary],
      [true, "headless", "done", "/home/owner/code/almanac", Number(at(changed)), summary],
    );
    assert.ok(row.seen > row.changed, `"${title}" is seen after it changed`);
  });
}

test('FixtureWorld: "zsh" is a terminal pane with no state in orrery', () => {
  const row = titled("zsh");
  assert.equal(row.kind, "pane");
  assert.equal(row.state, "");
  assert.equal(row.project, "/home/owner/code/orrery");
});

test("FixtureWorld: \"Why the roster page is slow past forty shifts\" changed four minutes before the fixtures' instant", () => {
  const instant = Date.parse(liveEpoch) / 1000;
  assert.equal(instant - titled("Why the roster page is slow past forty shifts").changed, 240);
});

// buoyFeedsSession is the headless session that serves the buoy feeds.
const buoyFeedsSession = "6c2f9e14-3a7b-4d58-9b0e-2f7a1c8d4e55";
// moonSession is the archived almanac conversation Moon phase rounding.
const moonSession = "e7c4b2a1-5d9f-4e3a-9b61-2a8f0c4d7e13";
// warmupSession is the stopped tidepool conversation Tide table cache warm-up, which stays listed.
const warmupSession = "9b5e1a47-2c0d-4e8f-8a31-6d7c0f5b2e90";

test("FixtureWorld: the headless session Serving the buoy feeds runs two agents and one shell", () => {
  const stream = sampleSlices.sessionStreams.get(buoyFeedsSession);
  assert.ok(stream !== undefined, "the fixtures hold the conversation of Serving the buoy feeds");
  const running = (stream.state?.background ?? []).filter((task) => task.status === "running");
  assert.deepEqual(running.map((task) => [task.type, task.description]), [
    ["agent", "Map the buoy feed formats"],
    ["agent", "Check the station list against NOAA's"],
    ["shell", "just serve --port 8710"],
  ]);
});

test("InboxTree: the Archived view holds Moon phase rounding, archived, in almanac", () => {
  const convo = drawnConvo(archivedTree, `session:${moonSession}`);
  const project = archivedTree.find((candidate) => candidate.convos.includes(convo));
  assert.equal(convo.row.archived, true, "the conversation is archived");
  assert.equal(project?.dir, "/home/owner/code/almanac", "the conversation sits in almanac");
});

test("InboxTree: Tide table cache warm-up is listed in the inbox and not in the Archived view, since it is not archived", () => {
  const listed = (tree: Project[]) => tree.some((project) => project.convos.some((convo) => convo.key === `session:${warmupSession}`));
  assert.deepEqual([listed(inboxTree), listed(archivedTree)], [true, false]);
});

test("InboxTree: pane %12 has the orrery_id sess-beacon-12, whose Session is listed unarchived, so its row archives as that session", () => {
  const session = sampleSlices.sessions.sessions.find((candidate) => candidate.id === "sess-beacon-12");
  const row = rows.find((candidate) => candidate.key === "pane:halyard:%12");
  assert.deepEqual([session?.pane, session?.archived], ["%12", false], "the Session of the orrery_id is listed for pane %12");
  assert.deepEqual([row?.archiveId, row?.archiveKind, row?.archived], ["sess-beacon-12", "session", false]);
});
