import assert from "node:assert/strict";
import { test } from "node:test";

import { create } from "@bufbuild/protobuf";
import { render } from "preact";

import { ConversationItemSchema } from "./gen/orrery/v1/orrery_pb";
import { RunningCard, runningThingOf, runningTitle } from "./runningcard";
import { installTestDom, removeTestDom } from "./testdom";
import type { ActivityLine } from "./work";

// Each test's name carries the token Running: the card of a running thing held open, read from its activity line and its
// conversation's transcript. The clock is a fixed now in unix seconds.

const now = 1_700_000_000;

// line is an activity line of the kind and fields given.
function line(init: Partial<ActivityLine> & Pick<ActivityLine, "key" | "type">): ActivityLine {
  return { who: "Explore", what: "Map the rota", doing: "", started: now - 60, mono: false, toolUseId: "", ...init };
}

test("Running: an agent's brief is its Agent call's input, found by its tool use id, else what its line says", () => {
  const agent = line({ key: "a1", type: "agent", toolUseId: "toolu-1" });
  const call = create(ConversationItemSchema, { kind: "tool", tool: "Agent", id: "toolu-1", input: "Map every hold of the rota." });
  const held = runningThingOf(agent, [call]);
  assert.equal(held?.brief, "Map every hold of the rota.");
  assert.equal(held?.key, "running:a1");
  assert.equal(runningThingOf(agent, [])?.brief, "Map the rota", "with no call held the line says what it is for");
  assert.equal(runningTitle(held ?? assert.fail("no thing")), "Explore · Map the rota");
});

test("Running: a thing with no line is none", () => {
  assert.equal(runningThingOf(undefined, []), null);
});

test("Running: the card says what it is for, what started it and when, and what it is doing as its sub-agent's running tool line", async () => {
  const window = installTestDom();
  const container = document.createElement("div");
  try {
    const call = create(ConversationItemSchema, { kind: "tool", tool: "Read", id: "r1", input: "internal/rota/keeper.go", parent: "toolu-1" });
    const thing = runningThingOf(line({ key: "a1", type: "agent", toolUseId: "toolu-1" }), [call]);
    render(<RunningCard thing={thing ?? assert.fail("no thing")} now={now} />, container);
    const sections = [...container.querySelectorAll("section")].map((section) => section.getAttribute("aria-label"));
    assert.deepEqual(sections, ["what it is for", "what it is doing"]);
    assert.equal(container.querySelector(".running-brief")?.textContent, "Map the rota");
    assert.match(container.querySelector('[aria-label="what it is for"] .inote')?.textContent ?? "", /^Started by this conversation's turn at /);
    const doing = container.querySelectorAll('[aria-label="what it is doing"] .line');
    assert.equal(doing.length, 1, "the sub-agent's one tool call is its one line");
    assert.equal(doing[0]?.querySelector("b")?.textContent, "Read");
    assert.equal(doing[0]?.querySelector(".in")?.textContent, "internal/rota/keeper.go");
    assert.deepEqual(
      [...(doing[0]?.querySelectorAll(".running-mark") ?? [])].map((mark) => mark.textContent),
      ["running", "1:00"],
      "the last line is running, with the thing's clock",
    );
    const shell = runningThingOf(line({ key: "s1", type: "shell", who: "shell", what: "just dev", mono: true }), []);
    render(<RunningCard thing={shell ?? assert.fail("no shell")} now={now} />, container);
    assert.equal(container.querySelector(".running-brief code")?.textContent, "just dev", "a shell's command is machine text");
    assert.match(container.querySelector('[aria-label="what it is for"] .inote')?.textContent ?? "", /^Left running by /);
    assert.equal(container.querySelector('[aria-label="what it is doing"] .line .in')?.textContent, "running for 1:00");
  } finally {
    render(null, container);
    await removeTestDom(window);
  }
});
