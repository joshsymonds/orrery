import assert from "node:assert/strict";
import { test } from "node:test";

import { create, type MessageInitShape } from "@bufbuild/protobuf";

import {
  HeadlessSessionSchema,
  PaneSchema,
  SessionSchema,
  type HeadlessSession,
  type Pane,
  type Session,
} from "./gen/orrery/v1/orrery_pb";
import { rowsFrom, waitsOnYou, type Row } from "./rows";

function makePane(init: MessageInitShape<typeof PaneSchema>): Pane {
  return create(PaneSchema, { host: "box", session: "work", cwd: "/work/app", claudeSession: "claude-1", ...init });
}

function makeSession(init: MessageInitShape<typeof SessionSchema>): Session {
  return create(SessionSchema, init);
}

function makeHeadless(init: MessageInitShape<typeof HeadlessSessionSchema>): HeadlessSession {
  return create(HeadlessSessionSchema, init);
}


test("a pane row takes its label, project, host, state, text, and times from the pane", () => {
  const rows = rowsFrom(
    [
      makePane({
        id: "%3",
        host: "box",
        label: "api",
        cwd: "/work/api",
        state: "working",
        summary: "building",
        question: "",
        changed: 40n,
        seen: 10n,
      }),
    ],
    [],
  );

  assert.deepEqual(rows, [
    {
      key: "pane:box:%3",
      id: "%3",
      archiveId: "",
      kind: "pane",
      label: "api",
      project: "/work/api",
      host: "box",
      state: "working",
      summary: "building",
      conversationSummary: "",
      question: "",
      questionHash: "",
      changed: 40,
      seen: 10,
      unseen: true,
      archived: false,
      tool: "",
      putOff: false,
      archiveKind: "none",
      ended: false,
      endedAt: 0,
      started: 0,
      unbound: false,
      unreachable: false,
    },
  ]);
});

test("a pane row carries the pane's id and question hash, and a session row carries the session's id with no hash", () => {
  const [paneRow] = rowsFrom(
    [makePane({ id: "%3", host: "box", questionHash: "hash-of-question", state: "waiting" })],
    [],
  );
  const [sessionRow] = rowsFrom([], [makeSession({ id: "sess-7", pane: "", state: "done" })]);

  assert.equal(paneRow?.id, "%3");
  assert.equal(paneRow?.questionHash, "hash-of-question");
  assert.equal(sessionRow?.id, "sess-7");
  assert.equal(sessionRow?.questionHash, "");
});

test("a pane row carries its pane's running tool, and a session or headless row carries an empty tool", () => {
  const tool = JSON.stringify({ id: "toolu_1", name: "Bash", input: "go test ./...", start: 1781000000 });
  const rows = rowsFrom(
    [makePane({ id: "%11", tool })],
    [makeSession({ id: "sess-7", pane: "" })],
    [makeHeadless({ id: "head-1" })],
  );

  assert.deepEqual(
    rows.map((row) => [row.id, row.tool]),
    [
      ["%11", tool],
      ["sess-7", ""],
      ["head-1", ""],
    ],
  );
});

test("TitleParts: a pane with no summary and no stored title has an empty label, never its tmux session, so its title is its directory alone", () => {
  const [row] = rowsFrom([makePane({ id: "%4", session: "deploy", cwd: "/work/app", summary: "" })], []);
  assert.equal(row?.label, "");
  assert.equal(row?.project, "/work/app");
});

test("a session row is keyed by its id, reads 'session' as its line when it has no label, and has no project or host", () => {
  const rows = rowsFrom(
    [],
    [
      makeSession({
        id: "0123456789abcdef",
        pane: "",
        label: "",
        state: "done",
        summary: "finished",
        question: "",
        changed: "42",
        seen: "42",
      }),
    ],
  );

  assert.deepEqual(rows, [
    {
      key: "session:0123456789abcdef",
      id: "0123456789abcdef",
      archiveId: "0123456789abcdef",
      kind: "session",
      label: "session",
      project: "",
      host: "",
      state: "done",
      summary: "finished",
      conversationSummary: "",
      question: "",
      questionHash: "",
      changed: 42,
      seen: 42,
      unseen: false,
      archived: false,
      tool: "",
      putOff: false,
      archiveKind: "session",
      ended: false,
      endedAt: 0,
      started: 0,
      unbound: false,
    },
  ]);
});

test("a session row reads a label when one is set and treats non-numeric times as zero", () => {
  const [row] = rowsFrom(
    [],
    [makeSession({ id: "s2", pane: "", label: "nightly", state: "working", changed: "7", seen: "soon" })],
  );

  assert.equal(row?.label, "nightly");
  assert.equal(row?.changed, 7);
  assert.equal(row?.seen, 0);
  assert.equal(row?.unseen, true);
});

test("a pane row carries Pane.unreachable, and no session or headless row is marked unreachable by its list", () => {
  const rows = rowsFrom(
    [makePane({ id: "%30", host: "box", unreachable: true }), makePane({ id: "%31", host: "box" })],
    [makeSession({ id: "sess-1", pane: "" })],
    [makeHeadless({ id: "head-3", host: "box" })],
  );

  assert.deepEqual(
    rows.map((row) => [row.key, row.unreachable === true]),
    [
      ["pane:box:%30", true],
      ["pane:box:%31", false],
      ["session:sess-1", false],
      ["session:head-3", false],
    ],
  );
});

test("a row carries serve's ended and endedAt from its session, and a pane's unbound, with false and zero when a pane has no owner", () => {
  const rows = rowsFrom(
    [
      makePane({ id: "%20", orreryId: "sess-owned", unbound: true }),
      makePane({ id: "%21", orreryId: "sess-missing" }),
    ],
    [makeSession({ id: "sess-owned", pane: "", ended: true, endedAt: 1781000500n })],
    [makeHeadless({ id: "head-2", ended: true, endedAt: 1781000700n })],
  );

  assert.deepEqual(
    rows.map((row) => [row.key, row.ended, row.endedAt, row.unbound]),
    [
      ["pane:box:%20", true, 1781000500, true],
      ["pane:box:%21", false, 0, false],
      ["session:sess-owned", true, 1781000500, false],
      ["session:head-2", true, 1781000700, false],
    ],
  );
});

test("a row carries its conversation's started: a pane's from the session with its orrery id, a session's and a headless session's own, and zero with no owner", () => {
  const rows = rowsFrom(
    [
      makePane({ id: "%22", orreryId: "sess-owned" }),
      makePane({ id: "%23", orreryId: "sess-missing" }),
      makePane({ id: "%24" }),
    ],
    [makeSession({ id: "sess-owned", pane: "", started: 1781000300n })],
    [makeHeadless({ id: "head-4", started: 1781000400n })],
  );

  assert.deepEqual(
    rows.map((row) => [row.key, row.started]),
    [
      ["pane:box:%22", 1781000300],
      ["pane:box:%23", 0],
      ["pane:box:%24", 0],
      ["session:sess-owned", 1781000300],
      ["session:head-4", 1781000400],
    ],
  );
});

test("TitleParts: a headless row's line is its stored title and its project its directory, with no id in either, and an empty stored title leaves the line empty", () => {
  const rows = rowsFrom(
    [],
    [],
    [
      makeHeadless({
        id: "0123456789abcdef",
        dir: "/work/app",
        label: "",
        headline: "Served headline",
        state: "idle",
        changed: 42n,
        seen: 42n,
      }),
      makeHeadless({
        id: "fedcba9876543210",
        dir: "/work/app",
        label: "Billing rounding plan",
        headline: "Billing rounding plan, drafted",
        state: "working",
        changed: 7n,
        seen: 0n,
      }),
    ],
  );

  assert.deepEqual(
    rows.map((row) => [row.id, row.label, row.project]),
    [
      ["0123456789abcdef", "", "/work/app"],
      ["fedcba9876543210", "Billing rounding plan", "/work/app"],
    ],
  );
});

test("ArchiveView: rowsFrom marks archived session and headless rows with their archive kinds, and a pane with no orrery_id has no archive kind", () => {
  const rows = rowsFrom(
    [makePane({ id: "%3", orreryId: "" })],
    [makeSession({ id: "sess-archived", pane: "", archived: true }), makeSession({ id: "sess-live", pane: "" })],
    [makeHeadless({ id: "head-archived", dir: "/work/app", archived: true }), makeHeadless({ id: "head-live" })],
  );

  assert.deepEqual(
    rows.map((row) => [row.id, row.archived, row.archiveKind]),
    [
      ["%3", false, "none"],
      ["sess-archived", true, "session"],
      ["sess-live", false, "session"],
      ["head-archived", true, "headless"],
      ["head-live", false, "headless"],
    ],
  );
});

test("ArchivePaneRow: a pane with an orrery_id archives as the session that id names, and reads archived from that session, or not when the session is missing", () => {
  const rows = rowsFrom(
    [
      makePane({ id: "%1", orreryId: "sess-archived" }),
      makePane({ id: "%2", orreryId: "sess-live" }),
      makePane({ id: "%4", orreryId: "sess-missing" }),
    ],
    [
      makeSession({ id: "sess-archived", pane: "%1", archived: true }),
      makeSession({ id: "sess-live", pane: "%2" }),
    ],
  );

  assert.deepEqual(
    rows.map((row) => [row.id, row.archiveId, row.archiveKind, row.archived]),
    [
      ["%1", "sess-archived", "session", true],
      ["%2", "sess-live", "session", false],
      ["%4", "sess-missing", "session", false],
    ],
  );
});

test("panes in shell sessions are dropped", () => {
  const rows = rowsFrom([makePane({ id: "%9", session: "_orrery-shell-1" })], []);
  assert.deepEqual(rows, []);
});

test("a pane with no claudeSession makes no row unless it is unbound, and an unbound pane makes one", () => {
  const rows = rowsFrom(
    [makePane({ id: "%5", claudeSession: "" }), makePane({ id: "%6", claudeSession: "", unbound: true })],
    [],
  );
  assert.deepEqual(rows.map((row) => [row.id, row.unbound]), [["%6", true]]);
});

test("a session entry that names a pane is dropped, since Panes.List already lists that pane", () => {
  const rows = rowsFrom([], [makeSession({ id: "s1", pane: "%3", state: "working" })]);
  assert.deepEqual(rows, []);
});

test("a row is unseen only when it has a state and changed after it was seen", () => {
  const cases: { name: string; state: string; changed: bigint; seen: bigint; unseen: boolean }[] = [
    { name: "a state and changed after seen", state: "working", changed: 2n, seen: 1n, unseen: true },
    { name: "changed equal to seen", state: "working", changed: 1n, seen: 1n, unseen: false },
    { name: "changed after seen but no state", state: "", changed: 5n, seen: 1n, unseen: false },
  ];

  for (const testCase of cases) {
    const [row] = rowsFrom(
      [makePane({ id: "%1", state: testCase.state, changed: testCase.changed, seen: testCase.seen })],
      [],
    );
    assert.equal(row?.unseen, testCase.unseen, testCase.name);
  }
});

test("WaitsOnYou: rowsFrom gives a pane row putOff from Pane.putOff, and a headless row putOff from HeadlessSession.putOff", () => {
  const rows = rowsFrom(
    [makePane({ id: "%3", putOff: true }), makePane({ id: "%4", putOff: false })],
    [],
    [makeHeadless({ id: "head-1", putOff: true })],
  );

  assert.deepEqual(
    rows.map((row) => [row.id, row.putOff]),
    [
      ["%3", true],
      ["%4", false],
      ["head-1", true],
    ],
  );
});

test("WaitsOnYou: a Sessions.List row is never put off", () => {
  const [row] = rowsFrom([], [makeSession({ id: "sess-7", pane: "", state: "waiting" })]);
  assert.equal(row?.putOff, false);
});

test("WaitsOnYou: a waiting row waits on you, and a put-off waiting row does not", () => {
  const rows = rowsFrom(
    [makePane({ id: "%3", state: "waiting", putOff: false }), makePane({ id: "%4", state: "waiting", putOff: true })],
    [],
  );

  assert.deepEqual(rows.map(waitsOnYou), [true, false]);
});

test("WaitsOnYou: an archived waiting row does not wait on you, and a row in any other state does not either", () => {
  const rows = rowsFrom(
    [],
    [makeSession({ id: "sess-a", pane: "", state: "waiting", archived: true })],
    ["working", "idle", "done", "failed", "stopped", ""].map((state, index) =>
      makeHeadless({ id: `head-${index}`, state }),
    ),
  );

  assert.deepEqual(rows.map(waitsOnYou), [false, false, false, false, false, false, false]);
});

test("WaitsOnYou: the same pane read again with putOff false, for a new question, waits on you", () => {
  const before = rowsFrom([makePane({ id: "%3", state: "waiting", putOff: true })], []);
  const after = rowsFrom([makePane({ id: "%3", state: "waiting", putOff: false })], []);

  assert.deepEqual([...before.map(waitsOnYou), ...after.map(waitsOnYou)], [false, true]);
});

test("a headless session row takes the host the session runs on, and a session row from Sessions.List has none", () => {
  const rows = rowsFrom(
    [],
    [makeSession({ id: "sess-list", pane: "", state: "done" })],
    [makeHeadless({ id: "sess-head", host: "brine", dir: "/srv/app", headline: "work", state: "done" })],
  );

  assert.deepEqual(rows.map((row) => [row.id, row.host]), [
    ["sess-list", ""],
    ["sess-head", "brine"],
  ]);
});

test("a row carries its conversation's summary: a pane's, a session's and a headless session's own", () => {
  const rows = rowsFrom(
    [makePane({ id: "%30", conversationSummary: "Plans the import." })],
    [makeSession({ id: "sess-list", pane: "", conversationSummary: "Drafts the guide." })],
    [makeHeadless({ id: "head-5", conversationSummary: "Fixes the build." })],
  );

  assert.deepEqual(rows.map((row) => [row.key, row.conversationSummary]), [
    ["pane:box:%30", "Plans the import."],
    ["session:sess-list", "Drafts the guide."],
    ["session:head-5", "Fixes the build."],
  ]);
});

test("a waiting Goal stays visible alongside conversation context", () => {
  const [row] = rowsFrom([], [], [makeHeadless({ id: "goal", goalSummary: "Goal · waiting", conversationSummary: "Parser" })]);
  assert.equal(row.conversationSummary, "Goal · waiting · Parser");
});
