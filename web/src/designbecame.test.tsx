import assert from "node:assert/strict";
import { test } from "node:test";

import { create } from "@bufbuild/protobuf";
import { render } from "preact";
import { act } from "preact/test-utils";

import { DesignPage } from "./designpage";
import { at } from "./fixtures/clock";
import { recordOf } from "./fixtures/design";
import {
  DesignContractSchema,
  DesignSchema,
  DesignStepBecameSchema,
  DesignStepSchema,
  type DesignStep,
} from "./gen/orrery/v1/designs_pb";
import { assertNone, installTestDom, removeTestDom } from "./testdom";

// The invented design writes a tide change into two contracts, in start order.
const design = create(DesignSchema, {
  id: "tidepool/tide-change",
  title: "Tell the harbour when a tide table changes",
  created: at("@13:02"),
  contracts: [
    create(DesignContractSchema, { id: "tidepool/office-alerts", title: "Alert the harbour office", state: "proposed", position: 1n }),
    create(DesignContractSchema, {
      id: "tidepool/pilot-push",
      title: "Push the change to pilots",
      state: "proposed",
      position: 2n,
      after: ["tidepool/office-alerts"],
    }),
  ],
});

// now is 14:41, after every step here has ended, so no running clock is drawn.
const now = Number(at("@14:41"));

// reportOf is a scout's return as a step's report holds it.
function reportOf(answer: string): string {
  return JSON.stringify({ status: "done", answer, evidence: [] });
}

// hashed is a research step that became two contract rows, oldest first.
const hashed = create(DesignStepSchema, {
  step: "step-hash",
  kind: "research",
  subject: "How is a table published, and what identifies one?",
  status: "done",
  created: at("@13:03"),
  ended: at("@13:06"),
  report: reportOf("`tables/publish.go` writes one content hash per table."),
  became: [
    create(DesignStepBecameSchema, { contract: "tidepool/office-alerts", row: "F3", text: "The office hears within a minute of a change." }),
    create(DesignStepBecameSchema, { contract: "tidepool/pilot-push", row: "R2", text: "A pilot’s phone shows the change." }),
  ],
});

// replayed is a reproduction that became one row of the office contract.
const replayed = create(DesignStepSchema, {
  step: "step-replay",
  kind: "reproduce",
  subject: "go test ./tables -run StaleAfterPublish",
  status: "done",
  created: at("@13:12"),
  ended: at("@13:13"),
  report: "exit 1: FAIL TestStaleAfterPublish\n--- FAIL: TestStaleAfterPublish",
  became: [create(DesignStepBecameSchema, { contract: "tidepool/office-alerts", row: "F4", text: "A stale table is never sent to the office." })],
});

// office is a research step that became no row.
const office = create(DesignStepSchema, {
  step: "step-office",
  kind: "research",
  subject: "Where does the harbour office receive data today?",
  status: "done",
  created: at("@13:08"),
  ended: at("@13:14"),
  report: reportOf("One HTTPS endpoint, named in `config/office.toml`."),
});

// textOf is an element's text with its runs of space made one.
function textOf(element: Element | null | undefined): string | null {
  return element === null || element === undefined ? null : (element.textContent ?? "").replace(/\s+/g, " ").trim();
}

// withPage renders the design's page with the steps given and the press on a contract given, runs check on it, and removes it.
async function withPage(
  steps: DesignStep[],
  onOpenContract: (id: string) => void,
  check: (container: HTMLElement) => Promise<void>,
): Promise<void> {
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
          onOpenContract={onOpenContract}
          onAnswer={async () => {}}
        />,
        container,
      );
    });
    await check(container);
  } finally {
    await act(() => {
      render(null, container);
    });
    container.remove();
    await removeTestDom(window);
  }
}

// openStep presses the research row of the step given, which opens its report, and returns the report.
async function openStep(container: HTMLElement, step: string): Promise<HTMLElement> {
  const row = container.querySelector<HTMLButtonElement>(`button.tr[data-step="${step}"]`);
  assert.ok(row, `the research row of ${step} is drawn`);
  await act(() => {
    row.click();
  });
  const report = container.querySelector<HTMLElement>(".tr-detail .report");
  assert.ok(report, `the report of ${step} is drawn`);
  return report;
}

// labelsOf are the labels of a report's fields, in the order drawn.
function labelsOf(report: HTMLElement): string[] {
  return [...report.querySelectorAll(".k")].map((key) => textOf(key) ?? "");
}

test("BecameWeb: an opened research report lists each row its step became, with its contract's name, its id and its text", () =>
  withPage([hashed, office], () => undefined, async (container) => {
    const report = await openStep(container, hashed.step);
    assert.ok(labelsOf(report).includes("Became"), "the report draws a Became field");
    assert.deepEqual(
      [...report.querySelectorAll(".became-row")].map(textOf),
      [
        "office-alerts F3 The office hears within a minute of a change.",
        "pilot-push R2 A pilot’s phone shows the change.",
      ],
    );
  }));

test("BecameWeb: an opened reproduce report lists the rows its reproduction became", () =>
  withPage([replayed], () => undefined, async (container) => {
    const report = await openStep(container, replayed.step);
    assert.deepEqual([...report.querySelectorAll(".became-row")].map(textOf), [
      "office-alerts F4 A stale table is never sent to the office.",
    ]);
  }));

test("BecameWeb: pressing a became row opens the contract that row is on, and no other", () => {
  const opened: string[] = [];
  return withPage([hashed], (id) => opened.push(id), async (container) => {
    const report = await openStep(container, hashed.step);
    const rows = report.querySelectorAll<HTMLButtonElement>(".became-row");
    await act(() => {
      rows[1].click();
    });
    assert.deepEqual(opened, ["tidepool/pilot-push"], "pressing the second row did not open its contract, and only that one");
  });
});

test("BecameWeb: a step that became no row draws no Became field in its report", () =>
  withPage([office], () => undefined, async (container) => {
    const report = await openStep(container, office.step);
    assert.ok(!labelsOf(report).includes("Became"), "a step with no became draws a Became field");
    assertNone(report.querySelector(".became-row"), "a became row is drawn for a step that became none");
  }));
