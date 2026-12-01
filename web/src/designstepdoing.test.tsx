import assert from "node:assert/strict";
import { test } from "node:test";

import { create } from "@bufbuild/protobuf";
import { render } from "preact";
import { act } from "preact/test-utils";

import { DesignPage } from "./designpage";
import { at } from "./fixtures/clock";
import { recordOf } from "./fixtures/design";
import { DesignContractSchema, DesignSchema, DesignStepSchema, type DesignStep } from "./gen/orrery/v1/designs_pb";
import { noticeClock } from "./noticewords";
import { assertNone, installTestDom, removeTestDom } from "./testdom";

// The invented design writes one contract, which the research below is for.
const design = create(DesignSchema, {
  id: "tidepool/tide-change",
  title: "Tell the harbour when a tide table changes",
  created: at("@13:02"),
  contracts: [create(DesignContractSchema, { id: "tidepool/office-alerts", title: "Alert the harbour office", state: "proposed", position: 1n })],
});

// now is 13:10: a step started at 13:03 has run seven minutes.
const now = Number(at("@13:10"));

// scouting is a research step still running, which reports what it is doing.
const scouting = create(DesignStepSchema, {
  step: "step-push",
  kind: "research",
  subject: "How do pilots’ phones get pushes today?",
  status: "running",
  created: at("@13:03"),
  doing: "Reading the push service for its retry rule",
});

// idle is a research step still running that reports nothing it is doing.
const idle = create(DesignStepSchema, {
  step: "step-idle",
  kind: "research",
  subject: "Which pilots hold a phone with the app?",
  status: "running",
  created: at("@13:03"),
});

// returned is a research step that ended, and still holds the doing it reported while it ran.
const returned = create(DesignStepSchema, {
  step: "step-hash",
  kind: "research",
  subject: "How is a table published, and what identifies one?",
  status: "done",
  created: at("@13:03"),
  ended: at("@13:06"),
  report: JSON.stringify({ status: "done", answer: "`tables/publish.go` writes one content hash per table.", evidence: [] }),
  doing: "Reading the push service for its retry rule",
});

// textOf is an element's text with its runs of space made one, or null for no element.
function textOf(element: Element | null | undefined): string | null {
  return element === null || element === undefined ? null : (element.textContent ?? "").replace(/\s+/g, " ").trim();
}

// withPage renders the design's page with the research steps given, runs check on it, and removes it.
async function withPage(steps: DesignStep[], check: (container: HTMLElement) => void): Promise<void> {
  const window = installTestDom();
  const container = document.createElement("div");
  document.body.append(container);
  try {
    await act(() => {
      render(
        <DesignPage
          design={design}
          get={recordOf(design, { stage: { steps } })}
          error=""
          now={now}
          onOpenContract={() => undefined}
          onAnswer={async () => {}}
        />,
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

// rowOf returns the research row of the step given, and fails when none is drawn for it.
function rowOf(root: ParentNode, step: string): HTMLElement {
  const row = root.querySelector<HTMLElement>(`button.tr[data-step="${step}"]`);
  assert.ok(row, `the research row of ${step} is drawn`);
  return row;
}

test("StepDoingWeb: a running step's row reads what it is doing beside its clock", () =>
  withPage([scouting], (container) => {
    const end = rowOf(container, scouting.step).querySelector<HTMLElement>(".end");
    assert.equal(textOf(end?.querySelector(".ink-3")), "Reading the push service for its retry rule");
    assert.equal(textOf(end?.querySelector(".id")), "7:00", "the running clock is not drawn beside the doing");
  }));

test("StepDoingWeb: a running step that reports no doing draws no doing beside its clock", () =>
  withPage([idle], (container) => {
    const end = rowOf(container, idle.step).querySelector<HTMLElement>(".end");
    assertNone(end?.querySelector(".ink-3"), "a running step with no doing draws one");
    assert.equal(textOf(end?.querySelector(".id")), "7:00");
  }));

test("StepDoingWeb: an ended step's row does not read its doing, only the time it ended", () =>
  withPage([returned], (container) => {
    const row = rowOf(container, returned.step);
    assert.equal(textOf(row.querySelector(".end")), noticeClock(returned.ended), "an ended step's row reads its doing");
    assert.ok(!textOf(row)?.includes("Reading the push service"), "an ended step's row reads its doing");
  }));
