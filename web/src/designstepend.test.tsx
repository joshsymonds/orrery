import assert from "node:assert/strict";
import { test } from "node:test";

import { create } from "@bufbuild/protobuf";
import { render } from "preact";
import { act } from "preact/test-utils";

import { DesignPage } from "./designpage";
import { DesignSteelman } from "./designsteelman";
import { at } from "./fixtures/clock";
import { closureStep, designOf, discoveryStep, endedPass, endedSteps, recordOf } from "./fixtures/design";
import { DesignStageSchema, type DesignStep } from "./gen/orrery/v1/designs_pb";
import { noticeClock } from "./noticewords";
import { installTestDom, removeTestDom } from "./testdom";

// now is 15:10, after every step here has ended, so no running clock is drawn.
const now = Number(at("@15:10"));

// withPage renders the design's page with the research steps given, runs check on it, and removes it.
async function withPage(steps: DesignStep[], check: (container: HTMLElement) => void): Promise<void> {
  const design = designOf();
  const window = installTestDom();
  const container = document.createElement("div");
  document.body.append(container);
  try {
    await act(() => {
      render(
        <DesignPage design={design} get={recordOf(design, { stage: { steps } })} error="" now={now} onOpenContract={() => undefined} onAnswer={async () => {}} />,
        container,
      );
    });
    check(container);
  } finally {
    await act(() => {
      render(null, container);
    });
    container.remove();
    await removeTestDom(window);
  }
}

// withSteelman renders the steelman section with the steps given, runs check on it, and removes it.
async function withSteelman(steps: DesignStep[], check: (container: HTMLElement) => void): Promise<void> {
  const window = installTestDom();
  const container = document.createElement("div");
  document.body.append(container);
  try {
    await act(() => {
      render(<DesignSteelman stage={create(DesignStageSchema, { steps })} log={[]} now={now} />, container);
    });
    check(container);
  } finally {
    await act(() => {
      render(null, container);
    });
    container.remove();
    await removeTestDom(window);
  }
}

// textOf is an element's text with its runs of space made one, or null for no element.
function textOf(element: Element | null | undefined): string | null {
  return element === null || element === undefined ? null : (element.textContent ?? "").replace(/\s+/g, " ").trim();
}

// rowOf returns the research row of the step given, and fails when none is drawn for it.
function rowOf(root: ParentNode, step: string): HTMLElement {
  const row = root.querySelector<HTMLElement>(`button.tr[data-step="${step}"]`);
  assert.ok(row, `the research row of ${step} is drawn`);
  return row;
}

// cellOf returns the budget's cell of the pass given, and fails when none is drawn for it.
function cellOf(root: ParentNode, pass: "discovery" | "closure"): HTMLElement {
  const cell = root.querySelector<HTMLElement>(`[data-cell="${pass}"]`);
  assert.ok(cell, `the ${pass} cell is drawn`);
  return cell;
}

test("StepEndWeb: a scout that returned draws the time it ended in its row, not the time it started", () =>
  withPage([endedSteps.returned], (container) => {
    assert.equal(textOf(rowOf(container, endedSteps.returned.step).querySelector(".end .id")), noticeClock(endedSteps.returned.ended));
  }));

test("StepEndWeb: a reproduction that ran draws the time it ended in its row", () =>
  withPage([endedSteps.replayed], (container) => {
    assert.equal(textOf(rowOf(container, endedSteps.replayed.step).querySelector(".end .id")), noticeClock(endedSteps.replayed.ended));
  }));

test("StepEndWeb: a scout that failed says the step failed with its reason in the bad role, and draws the time it ended", () =>
  withPage([endedSteps.failed], (container) => {
    const row = rowOf(container, endedSteps.failed.step);
    assert.equal(textOf(row.querySelector(".ans .is-bad")), "The step failed: the API refused the request");
    assert.equal(textOf(row.querySelector(".end .id")), noticeClock(endedSteps.failed.ended));
  }));

test("StepEndWeb: a scout that ended with no return and no reason says the step failed with no report, in the bad role", () =>
  withPage([endedSteps.noReturn], (container) => {
    const row = rowOf(container, endedSteps.noReturn.step);
    assert.equal(textOf(row.querySelector(".ans .is-bad")), "The step failed: no report");
    assert.equal(textOf(row.querySelector(".end .id")), noticeClock(endedSteps.noReturn.ended));
  }));

test("StepEndWeb: a discovery pass that returned draws the time it ended in its budget cell", () => {
  const discovery = endedPass(discoveryStep("NEEDS_DECISION"), "@14:20");
  return withSteelman([discovery], (container) => {
    assert.equal(textOf(cellOf(container, "discovery").querySelector(".ds")), `used ${noticeClock(discovery.ended)} · needs your decision`);
  });
});

test("StepEndWeb: a discovery pass that failed draws the time it ended in its cell, and its reason in the bad note", () => {
  const discovery = endedPass(discoveryStep(""), "@14:20", "the API refused the request");
  return withSteelman([discovery], (container) => {
    assert.equal(textOf(cellOf(container, "discovery").querySelector(".ds")), `the step failed ${noticeClock(discovery.ended)} · still 1 left`);
    assert.equal(
      textOf(container.querySelector(".inote.error")),
      `The discovery step failed ${noticeClock(discovery.ended)}: the API refused the request`,
    );
  });
});

test("StepEndWeb: a closure pass that failed with no reason says it ended with no return, at the time it ended", () => {
  const closure = endedPass(closureStep(null), "@14:55", "", "failed");
  return withSteelman([endedPass(discoveryStep("REVISE"), "@14:20"), closure], (container) => {
    assert.equal(textOf(cellOf(container, "closure").querySelector(".ds")), `the step failed ${noticeClock(closure.ended)} · still 1 left`);
    assert.deepEqual(
      [...container.querySelectorAll(".inote.error")].map(textOf),
      [`The closure step failed ${noticeClock(closure.ended)}: it ended with no return.`],
    );
  });
});
