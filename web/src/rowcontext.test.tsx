import assert from "node:assert/strict";
import { test } from "node:test";

import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { render } from "preact";
import { act } from "preact/test-utils";

import {
  ConversationContextSchema,
  type HeadlessSession,
  HeadlessSessionSchema,
  SessionSchema,
} from "./gen/orrery/v1/orrery_pb";
import { ProjectPage } from "./projectpage";
import { rowsFrom } from "./rows";
import { assertNone, installTestDom, removeTestDom } from "./testdom";
import { buildTree, type Project } from "./tree";

// Each test's name carries the words RowContextWeb: a conversation line draws its row's context as a percent of the row's
// window, rounded, beside its age, and a row with no figure draws none (round 8's context on the conversation lines).

// now is the clock the page measures its times against, in unix seconds.
const now = 1_800_000_000;
const serving = "halyard";
const directory = "/srv/app";

// withDom gives the check a container on the document, and removes the container and the DOM however the check ends.
async function withDom(check: (container: HTMLElement) => void): Promise<void> {
  const window = installTestDom();
  const container = document.createElement("div");
  document.body.appendChild(container);
  try {
    check(container);
  } finally {
    render(null, container);
    container.remove();
    await removeTestDom(window);
  }
}

// draw renders the element into the container, and flushes its effects.
function draw(container: HTMLElement, sessions: HeadlessSession[]): void {
  const project = projectOf(sessions);
  act(() => {
    render(
      <ProjectPage project={project} now={now} narrow={false} onOpen={() => {}} onNewHere={() => {}} onBack={() => {}} />,
      container,
    );
  });
}

// headless is a headless session in the directory, with the context figure given.
function headless(init: MessageInitShape<typeof HeadlessSessionSchema>): HeadlessSession {
  return create(HeadlessSessionSchema, {
    dir: directory,
    host: serving,
    label: "Tide table",
    state: "done",
    changed: BigInt(now - 120),
    seen: BigInt(now - 120),
    ...init,
  });
}

// figure is a context of the tokens over the window given.
function figure(tokens: bigint, window: bigint) {
  return create(ConversationContextSchema, { tokens, window });
}

// projectOf is the directory's project of the tree over the headless sessions given.
function projectOf(sessions: HeadlessSession[]): Project {
  const rows = rowsFrom([], [], sessions);
  const projects = buildTree({ rows, epics: [], details: new Map(), contracts: [], host: serving, view: "inbox" });
  const project = projects.find((candidate) => candidate.dir === directory);
  assert.ok(project !== undefined, "the tree draws the directory");
  return project;
}

// one returns the first element under root that matches selector, which must be there.
function one(root: ParentNode, selector: string): HTMLElement {
  const found = root.querySelector<HTMLElement>(selector);
  assert.ok(found !== null, `no element matches ${selector}`);
  return found;
}

test("RowContextWeb: a conversation line draws its row's context as a percent of its window, rounded, beside its age", async () => {
  await withDom((container) => {
    draw(container, [headless({ id: "tide", label: "Tide table", contextFigure: figure(151_000n, 200_000n) })]);
    const line = one(container, ".pc-row .end");
    const context = one(line, ".t-label");
    assert.equal(context.textContent, "76% context", "75.5 percent rounds up");
    assert.equal(context.nextElementSibling?.classList.contains("id"), true, "the context sits before the age");
  });
});

test("RowContextWeb: a conversation line with no figure, or whose figure has no window, draws no context", async () => {
  await withDom((container) => {
    draw(container, [
      headless({ id: "quiet", label: "Quiet thread" }),
      headless({ id: "unwindowed", label: "Unwindowed thread", contextFigure: figure(5_000n, 0n) }),
    ]);
    const lines = container.querySelectorAll(".pc-row");
    assert.equal(lines.length, 2, "both conversations are drawn");
    assertNone(container.querySelector(".pc-row .t-label"), "neither draws a context");
  });
});

test("RowContextWeb: rowsFrom carries a session's and a headless session's context figure, and a session with none carries none", () => {
  const withFigure = create(SessionSchema, {
    id: "session-1",
    pane: "",
    state: "done",
    label: "Old thread",
    changed: String(now - 60),
    seen: String(now - 60),
    contextFigure: figure(60_000n, 200_000n),
  });
  const without = create(SessionSchema, { id: "session-2", pane: "", state: "done", label: "New thread", changed: "0", seen: "0" });
  const headlessRow = headless({ id: "headless-2", contextFigure: figure(10_000n, 200_000n) });
  const rows = rowsFrom([], [withFigure, without], [headlessRow]);
  const byId = new Map(rows.map((row) => [row.id, row]));
  assert.equal(byId.get("session-1")?.contextFigure?.tokens, 60_000n);
  assert.equal(byId.get("session-1")?.contextFigure?.window, 200_000n);
  assert.equal(byId.get("session-2")?.contextFigure, undefined);
  assert.equal(byId.get("headless-2")?.contextFigure?.tokens, 10_000n);
});
