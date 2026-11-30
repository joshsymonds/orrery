import assert from "node:assert/strict";
import { test } from "node:test";

import { create } from "@bufbuild/protobuf";
import { type JSX, render } from "preact";

import { type DockFacts, placeholder, stateLine } from "./dockwords";
import { NoticeKeySchema } from "./gen/orrery/v1/notice_pb";
import { StateGlyph } from "./glyphs";
import { type NoticeFields, noticeHead } from "./noticewords";
import { installTestDom, removeTestDom } from "./testdom";

// A session the server sends as lost has lost its process: its dock says so and offers Resume as for a cut-off one, its
// placeholder says the same, its glyph draws the cut-off ring under its own name, and its notice is worded by its state.
// Every instant is fixed, and each test's name carries the token SessionLost.

const now = 100_000;

function lostFacts(over: Partial<DockFacts> = {}): DockFacts {
  return {
    kind: "session",
    name: "widgets",
    state: "lost",
    interrupting: false,
    interruptingSince: 0,
    turnSince: 0,
    tool: null,
    changed: 0,
    reason: "",
    interruptedAt: 0,
    putOff: false,
    archived: false,
    step: null,
    ...over,
  };
}

// drawn renders element into a fresh DOM, runs check on the container, and removes the DOM again.
async function drawn(element: JSX.Element, check: (container: HTMLElement) => void): Promise<void> {
  const window = installTestDom();
  const container = document.createElement("div");
  try {
    render(element, container);
    check(container);
  } finally {
    render(null, container);
    await removeTestDom(window);
  }
}

// one returns the first element of container that matches selector, which the drawing must hold.
function one(container: ParentNode, selector: string): Element {
  const found = container.querySelector(selector);
  assert.ok(found !== null, `no element matches ${selector}`);
  return found;
}

// shapes is a glyph's drawing: the markup of each shape it draws, without its title.
function shapes(glyph: Element): string {
  return [...glyph.children]
    .filter((child) => child.localName !== "title")
    .map((child) => child.outerHTML)
    .join("");
}

test("SessionLost: the dock's state line says lost its process, with its reason and age, and offers Resume as a cut-off session does", () => {
  const line = stateLine(lostFacts({ reason: "host restarted", changed: now - 7_200 }), now);
  assert.deepEqual(line, {
    tone: "interrupted",
    word: "lost its process",
    tool: "",
    what: "· host restarted · 2h ago",
    clock: "",
    control: "resume",
  });
});

test("SessionLost: the placeholder says the session lost its process, to resume it or say what to do next", () => {
  assert.equal(placeholder(lostFacts(), false), "widgets lost its process. Resume it, or say what to do next");
});

test("SessionLost: a StateGlyph of a lost state names it lost its process and draws the cut-off ring", async () => {
  let cutOffShapes = "";
  await drawn(<StateGlyph state="interrupted" />, (container) => {
    cutOffShapes = shapes(one(container, "svg.glyph"));
  });
  await drawn(<StateGlyph state="lost" />, (container) => {
    const glyph = one(container, "svg.glyph");
    assert.equal(glyph.getAttribute("data-state"), "lost");
    assert.equal(glyph.getAttribute("aria-label"), "lost its process");
    assert.equal(one(glyph, "title").textContent, "lost its process");
    assert.equal(shapes(glyph), cutOffShapes, "lost draws the cut-off ring");
  });
});

test("SessionLost: a session notice whose state is lost leads with a lost glyph and words it lost its process, with no tone", () => {
  const fields: NoticeFields = {
    key: create(NoticeKeySchema, { session: "sess-7" }),
    state: "lost",
    title: "orrery · widgets",
  };
  assert.deepEqual(noticeHead(fields, [], []), {
    lead: { kind: "glyph", state: "lost" },
    dir: "orrery",
    what: "lost its process",
    tone: "",
  });
});

test("SessionLost: a lost session's notice keeps its own title as its words when the title has no separator", () => {
  const fields: NoticeFields = {
    key: create(NoticeKeySchema, { session: "sess-7" }),
    state: "lost",
    title: "The Director lost its process",
  };
  assert.deepEqual(noticeHead(fields, [], []), {
    lead: { kind: "glyph", state: "lost" },
    dir: "",
    what: "The Director lost its process",
    tone: "",
  });
});
