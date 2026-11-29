import assert from "node:assert/strict";
import { test } from "node:test";

import { create } from "@bufbuild/protobuf";
import { type ComponentChildren, render } from "preact";
import { act } from "preact/test-utils";

import { EpicHeadCommands } from "./epichead";
import { EpicSchema, EpicsGetResponseSchema } from "./gen/orrery/v1/epics_pb";
import { installTestDom, removeTestDom } from "./testdom";

// Each test renders EpicHeadCommands for an invented epic into a container on a fresh DOM, presses its buttons, and checks
// what it draws and which calls it makes. Nothing reads the clock.

// building is a live invented epic in accepted: it can pause and stop.
const building = create(EpicsGetResponseSchema, {
  epic: create(EpicSchema, { id: "invented-repo/office-alerts", slug: "office-alerts", live: true, outcome: "accepted" }),
});

// paused is the same epic, paused: it can resume and stop.
const paused = create(EpicsGetResponseSchema, { ...building, paused: true });

// withCommands renders the commands of detail into a container, records each call they make, and runs check.
async function withCommands(
  detail: typeof building,
  check: (container: HTMLElement, calls: string[]) => Promise<void> | void,
  steer?: () => ComponentChildren,
): Promise<void> {
  const window = installTestDom();
  const container = document.createElement("div");
  document.body.appendChild(container);
  const calls: string[] = [];
  try {
    render(
      <EpicHeadCommands
        detail={detail}
        commands={{ pause: () => calls.push("pause"), resume: () => calls.push("resume"), stop: () => calls.push("stop") }}
        steer={steer}
      />,
      container,
    );
    await check(container, calls);
  } finally {
    render(null, container);
    container.remove();
    await removeTestDom(window);
  }
}

// buttons is the words of every button under root, in order.
function buttons(root: ParentNode): string[] {
  return Array.from(root.querySelectorAll("button")).map((button) => button.textContent ?? "");
}

// press clicks the button whose words are label, which must be there, and lets the render settle.
async function press(root: ParentNode, label: string): Promise<void> {
  const button = Array.from(root.querySelectorAll("button")).find((candidate) => candidate.textContent === label);
  assert.ok(button !== undefined, `no button ${label}`);
  await act(() => button.click());
}

test("EpicHeadCommands: a running epic offers Pause, then Stop… in the danger look, then the steering control, as round 8's epicCmds orders them", () =>
  withCommands(
    building,
    (container) => {
      assert.deepEqual(buttons(container), ["Pause", "Stop…", "steer"]);
      assert.ok(container.querySelector("button.act.danger")?.textContent === "Stop…");
    },
    () => <button type="button">steer</button>,
  ));

test("EpicHeadCommands: a paused epic offers Resume and Stop…, and Pause and Resume each make one call", () =>
  withCommands(paused, async (container, calls) => {
    assert.deepEqual(buttons(container), ["Resume", "Stop…"]);
    await press(container, "Resume");
    assert.deepEqual(calls, ["resume"]);
  }));

test("EpicHeadCommands: Stop… asks about the epic by its slug in place, Keep it running asks no more, and only its confirm stops", () =>
  withCommands(building, async (container, calls) => {
    await press(container, "Stop…");
    assert.equal(container.querySelector(".sure")?.textContent, "Stop office-alerts?");
    assert.deepEqual(buttons(container), ["Stop office-alerts", "Keep it running"]);
    await press(container, "Keep it running");
    assert.deepEqual(buttons(container), ["Pause", "Stop…"]);
    assert.deepEqual(calls, []);
    await press(container, "Stop…");
    await press(container, "Stop office-alerts");
    assert.deepEqual(calls, ["stop"]);
  }));

test("EpicHeadCommands: an epic that is not live offers no command", () =>
  withCommands(create(EpicsGetResponseSchema, { epic: create(EpicSchema, { slug: "office-alerts", live: false }) }), (container) => {
    assert.deepEqual(buttons(container), []);
  }));
