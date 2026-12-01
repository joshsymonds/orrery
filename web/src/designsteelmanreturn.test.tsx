import assert from "node:assert/strict";
import { test } from "node:test";

import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { render } from "preact";
import { act } from "preact/test-utils";

import { DesignSteelman } from "./designsteelman";
import { at } from "./fixtures/clock";
import {
  DesignLedgerItemSchema,
  DesignStageSchema,
  DesignStepSchema,
  type DesignStep,
  DesignSteelmanReturnSchema,
  RecordMakerSchema,
} from "./gen/orrery/v1/designs_pb";
import { iconPath } from "./glyphs";
import { noticeClock } from "./noticewords";
import { assertNone, installTestDom, removeTestDom } from "./testdom";

// now is 14:41, the fixtures' instant. The design is invented: a lock's schedule, kept in the lockkeeper repository, with
// the contracts lock-schedule and gate-alarm, and its steelman's words are invented too.
const now = Number(at("@14:41"));

type StageInit = MessageInitShape<typeof DesignStageSchema>;
type ReturnInit = MessageInitShape<typeof DesignSteelmanReturnSchema>;
type ItemInit = MessageInitShape<typeof DesignLedgerItemSchema>;

// withSteelman renders a DesignSteelman of the stage given into a fresh container, runs check on it, and removes it.
async function withSteelman(init: StageInit, check: (container: HTMLElement) => void | Promise<void>): Promise<void> {
  const window = installTestDom();
  const container = document.createElement("div");
  document.body.append(container);
  try {
    await act(() => {
      render(<DesignSteelman stage={create(DesignStageSchema, init)} log={[]} now={now} />, container);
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

// textOf is an element's text with its runs of space made one, or null for no element.
function textOf(element: Element | null | undefined): string | null {
  return element === null || element === undefined ? null : (element.textContent ?? "").replace(/\s+/g, " ").trim();
}

// valueOf returns the element that holds the value of the field with the given label, or null when none is drawn for it.
function valueOf(root: ParentNode, label: string): Element | null {
  const key = [...root.querySelectorAll(".k")].find((candidate) => textOf(candidate) === label);
  return key?.nextElementSibling ?? null;
}

// cellOf returns the budget's cell of pass, and fails when none is drawn for it.
function cellOf(root: ParentNode, pass: "discovery" | "closure"): HTMLElement {
  const found = root.querySelector<HTMLElement>(`[data-cell="${pass}"]`);
  assert.ok(found, `the ${pass} cell is drawn`);
  return found;
}

// findingOf returns the finding with the given id, and fails when none is drawn for it.
function findingOf(root: ParentNode, id: string): HTMLElement {
  const found = root.querySelector<HTMLElement>(`.finding[data-item="${id}"]`);
  assert.ok(found, `the finding ${id} is drawn`);
  return found;
}

// click presses an element and lets what it changed draw.
async function click(element: HTMLElement): Promise<void> {
  await act(() => {
    element.click();
  });
}

// returnedStep is a steelman pass that returned, counted, with its kept return and no report text: the page draws the
// typed return alone. It ended at the time given, 14:20 when none is given.
function returnedStep(kind: "discovery" | "closure", verdict: string, steelman: ReturnInit, ended = "@14:20"): DesignStep {
  return create(DesignStepSchema, {
    step: `step-${kind}`,
    kind,
    subject: "lockkeeper",
    status: "done",
    verdict,
    counted: true,
    created: at("@14:08"),
    ended: at(ended),
    report: "",
    steelman: create(DesignSteelmanReturnSchema, steelman),
  });
}

// blockedStep is a discovery pass that came back blocked: not counted, ended at 14:19, with its kept return and no report.
function blockedStep(steelman: ReturnInit): DesignStep {
  return create(DesignStepSchema, {
    step: "step-discovery",
    kind: "discovery",
    subject: "lockkeeper",
    status: "blocked",
    verdict: "BLOCKED",
    counted: false,
    created: at("@14:08"),
    ended: at("@14:19"),
    report: "",
    steelman: create(DesignSteelmanReturnSchema, steelman),
  });
}

// director is the Director's maker, with the reason given; owner is yours, made in Orrery.
const director = (reason: string) => create(RecordMakerSchema, { kind: "conversation", reason });
const owner = create(RecordMakerSchema, { kind: "owner_serve" });

// item is a ledger item of the discovery pass, open unless the fields say otherwise.
function item(init: ItemInit) {
  return create(DesignLedgerItemSchema, { origin: "discovery", disposition: "open", ...init });
}

test("SteelmanReturnWeb: a returned pass draws its strongest case, its alternative and its evidence and coverage from its typed return", () =>
  withSteelman(
    {
      steps: [
        returnedStep("discovery", "REVISE", {
          status: "done",
          pass: "discovery",
          verdict: "REVISE",
          strongestCase: "A berth list copied from the gate schedule can never disagree with it.",
          strongestAlternative: "A printed board at the gate wins if the schedule cannot be shared.",
          evidenceAndCoverage: "Read lockkeeper/schedule.go and the two drafts.",
        }),
      ],
    },
    (container) => {
      const blocks = [...container.querySelectorAll(".brief.plainb")].map((block) => [
        textOf(block.querySelector(".lbl")),
        textOf(block.querySelector("p")),
      ]);
      assert.deepEqual(blocks, [
        ["Strongest case for this design", "A berth list copied from the gate schedule can never disagree with it."],
        ["Strongest alternative, and when it wins", "A printed board at the gate wins if the schedule cannot be shared."],
      ]);
      assert.equal(textOf(valueOf(container, "Evidence and coverage")), "Read lockkeeper/schedule.go and the two drafts.");
    },
  ));

test("SteelmanReturnWeb: a pass that names what it did not inspect draws that row after its evidence and coverage", () =>
  withSteelman(
    {
      steps: [
        returnedStep("discovery", "REVISE", {
          status: "done",
          pass: "discovery",
          verdict: "REVISE",
          evidenceAndCoverage: "Read lockkeeper/schedule.go.",
          notInspected: "The gate controller’s firmware, which is another repository.",
        }),
      ],
    },
    (container) => {
      assert.deepEqual([...container.querySelectorAll(".checks-list .k")].map(textOf), ["Evidence and coverage", "Not inspected"]);
      assert.equal(textOf(valueOf(container, "Not inspected")), "The gate controller’s firmware, which is another repository.");
    },
  ));

test("SteelmanReturnWeb: closure's asks for is drawn in the closure block, under What it asks for", () =>
  withSteelman(
    {
      steps: [
        returnedStep("discovery", "REVISE", {
          status: "done",
          pass: "discovery",
          verdict: "REVISE",
          evidenceAndCoverage: "Read the drafts.",
        }),
        returnedStep(
          "closure",
          "STILL_OPEN",
          {
            status: "done",
            pass: "closure",
            verdict: "STILL_OPEN",
            evidenceAndCoverage: "Read the drafts as revised.",
            asksFor: "Whether a missed change is sent late, or reported and not sent.",
          },
          "@14:50",
        ),
      ],
    },
    (container) => {
      const closure = container.querySelector<HTMLElement>('[aria-label="Closure"]');
      assert.ok(closure !== null, "closure is not drawn");
      assert.equal(textOf(valueOf(closure, "What it asks for")), "Whether a missed change is sent late, or reported and not sent.");
    },
  ));

test("SteelmanReturnWeb: a blocked pass keeps its red cell with when it came back and what is still left, and its note says what it is blocked on", () =>
  withSteelman(
    {
      steps: [
        blockedStep({
          status: "blocked",
          pass: "discovery",
          verdict: "BLOCKED",
          blockedOn: "The gate’s own log has no rows under “What it sends”.",
        }),
      ],
    },
    (container) => {
      const cell = cellOf(container, "discovery");
      assert.ok(cell.classList.contains("bad"), "a blocked cell is not red");
      assert.equal(textOf(cell.querySelector(".ds")), `came back blocked ${noticeClock(at("@14:19"))} · still 1 left`);
      assert.equal(textOf(container.querySelector(".inote.error")), "Blocked on: The gate’s own log has no rows under “What it sends”.");
    },
  ));

test("SteelmanReturnWeb: a blocked pass with no blocked_on, as an older return gives it, says it examined nothing", () =>
  withSteelman({ steps: [blockedStep({ status: "blocked", pass: "discovery", verdict: "BLOCKED" })] }, (container) => {
    assert.equal(textOf(container.querySelector(".inote.error")), "Discovery came back blocked: it examined nothing.");
  }));

test("SteelmanReturnWeb: a finding's affects draws each contract as its doc chip with its row ids after it, grouped by contract", () =>
  withSteelman(
    {
      steps: [returnedStep("discovery", "REVISE", { status: "done", pass: "discovery", verdict: "REVISE" })],
      ledger: [
        item({
          id: "S1",
          contract: "R1",
          impact: "A berth that the schedule moves is still shown on the gate.",
          affects: [
            { contract: "lockkeeper/lock-schedule", row: "R1" },
            { contract: "lockkeeper/gate-alarm", row: "R3" },
            { contract: "lockkeeper/lock-schedule", row: "R2" },
          ],
        }),
      ],
    },
    (container) => {
      const affects = valueOf(findingOf(container, "S1"), "Affects");
      assert.ok(affects !== null, "the finding does not draw what it affects");
      assert.deepEqual(
        [...affects.children].map((group) => [textOf(group.querySelector(".chip")), [...group.querySelectorAll(".idc")].map(textOf)]),
        [
          ["lock-schedule", ["R1", "R2"]],
          ["gate-alarm", ["R3"]],
        ],
      );
    },
  ));

test("SteelmanReturnWeb: a finding that names no row affects its contract by the contract's short name", () =>
  withSteelman(
    {
      steps: [returnedStep("discovery", "REVISE", { status: "done", pass: "discovery", verdict: "REVISE" })],
      ledger: [item({ id: "S1", contract: "lockkeeper/lock-schedule", impact: "The schedule has no rule for a berth that is closed." })],
    },
    (container) => {
      const affects = valueOf(findingOf(container, "S1"), "Affects");
      assert.equal(textOf(affects?.querySelector(".chip")), "lock-schedule");
      assertNone(affects?.querySelector(".idc") ?? null, "a finding with no row draws a row id");
    },
  ));

test("SteelmanReturnWeb: an open finding with a question waits on that question, which has its own box and the Director's recommendation", () =>
  withSteelman(
    {
      steps: [returnedStep("discovery", "NEEDS_DECISION", { status: "done", pass: "discovery", verdict: "NEEDS_DECISION" })],
      ledger: [item({ id: "S2", contract: "R2", impact: "Whether a closed berth is shown at all.", question: 3n })],
    },
    (container) => {
      const wait = findingOf(container, "S2").querySelector(".fwho .why");
      assert.equal(
        textOf(wait),
        "Waits on Q3, which has its own box under Questions and in the conversation. The Director recommends an answer.",
      );
      assert.equal(textOf(wait?.querySelector(".idc")), "Q3");
    },
  ));

test("SteelmanReturnWeb: a settled finding's by-line takes its time from when it was disposed, not from the log", () =>
  withSteelman(
    {
      steps: [returnedStep("discovery", "REVISE", { status: "done", pass: "discovery", verdict: "REVISE" })],
      ledger: [
        item({
          id: "S1",
          contract: "R1",
          impact: "Two berths share one gate light.",
          disposition: "adopted",
          maker: director("It needs only the text changed."),
          disposed: at("@14:33"),
          dispositions: [{ disposition: "adopted", maker: director("It needs only the text changed."), time: at("@14:33") }],
        }),
      ],
    },
    (container) => {
      assert.equal(textOf(findingOf(container, "S1").querySelector(".fwho .by")), `Adopted by the Director · ${noticeClock(at("@14:33"))}`);
    },
  ));

test("SteelmanReturnWeb: a settled finding's revision note is drawn with the edit icon", () =>
  withSteelman(
    {
      steps: [returnedStep("discovery", "REVISE", { status: "done", pass: "discovery", verdict: "REVISE" })],
      ledger: [
        item({
          id: "S1",
          contract: "R1",
          impact: "Two berths share one gate light.",
          disposition: "adopted",
          maker: director("It needs only the text changed."),
          revised: "The schedule gives each berth its own light.",
          disposed: at("@14:33"),
          dispositions: [
            {
              disposition: "adopted",
              maker: director("It needs only the text changed."),
              revised: "The schedule gives each berth its own light.",
              time: at("@14:33"),
            },
          ],
        }),
      ],
    },
    (container) => {
      const note = [...findingOf(container, "S1").querySelectorAll(".fwho .why")].find(
        (why) => textOf(why) === "The schedule gives each berth its own light.",
      );
      assert.ok(note !== undefined, "the revision note is not drawn");
      assert.equal(note.querySelector("svg path")?.getAttribute("d"), iconPath("edit"), "the revision note has no edit icon");
    },
  ));

test("SteelmanReturnWeb: a settled finding lists the dispositions before its newest under its by-line, oldest first, each with its verb, who and time", () =>
  withSteelman(
    {
      steps: [returnedStep("discovery", "REVISE", { status: "done", pass: "discovery", verdict: "REVISE" })],
      ledger: [
        item({
          id: "S1",
          contract: "R1",
          impact: "Two berths share one gate light.",
          disposition: "adopted",
          maker: director("It needs only the text changed."),
          disposed: at("@14:40"),
          dispositions: [
            { disposition: "rejected", reason: "The gate has one light by design.", maker: owner, time: at("@14:10") },
            { disposition: "deferred", boundary: "the gate is rebuilt", maker: director("Wait for the rebuild."), time: at("@14:20") },
            { disposition: "adopted", maker: director("It needs only the text changed."), time: at("@14:40") },
          ],
        }),
      ],
    },
    (container) => {
      assert.deepEqual([...findingOf(container, "S1").querySelectorAll(".fwho .by")].map(textOf), [
        `Adopted by the Director · ${noticeClock(at("@14:40"))}`,
        `Rejected by you · ${noticeClock(at("@14:10"))}`,
        `Deferred by the Director · ${noticeClock(at("@14:20"))}`,
      ]);
    },
  ));

test("SteelmanReturnWeb: an item settled after closure says so in its head chip and in an after-closure row with who and why", async () => {
  const cases = [
    {
      disposition: "revised_after_closure",
      word: "revised; no pass read it",
      maker: director("The contract now marks the late send."),
      reason: "The contract now marks the late send.",
      who: "by the Director",
    },
    {
      disposition: "accepted_as_risk",
      word: "accepted as a risk",
      maker: owner,
      reason: "A late send once a month is acceptable.",
      who: "by you",
    },
  ];
  for (const { disposition, word, maker, reason, who } of cases) {
    await withSteelman(
      {
        steps: [
          returnedStep("discovery", "REVISE", { status: "done", pass: "discovery", verdict: "REVISE" }),
          returnedStep("closure", "READY", { status: "done", pass: "closure", verdict: "READY" }, "@15:00"),
        ],
        frozen: true,
        ledger: [
          item({
            id: "S4",
            contract: "R4",
            impact: "A missed change is sent late.",
            disposition,
            maker,
            reason,
            disposed: at("@15:02"),
            dispositions: [{ disposition, reason, maker, time: at("@15:02") }],
          }),
        ],
      },
      async (container) => {
        const finding = findingOf(container, "S4");
        assert.equal(textOf(finding.querySelector(".fh .chip")), word, `the head of a ${disposition} item does not say it`);
        await click(finding.querySelector<HTMLButtonElement>("button.fh") as HTMLButtonElement);
        assert.equal(textOf(valueOf(finding, "After closure")), `${word} ${who} ${reason}`);
      },
    );
  }
});

test("SteelmanReturnWeb: a closure concern draws the evidence and the smallest change its closure pass returned for it", () =>
  withSteelman(
    {
      steps: [
        returnedStep("discovery", "REVISE", { status: "done", pass: "discovery", verdict: "REVISE" }),
        returnedStep(
          "closure",
          "CHANGE_INDUCED_CONCERN",
          {
            status: "done",
            pass: "closure",
            verdict: "CHANGE_INDUCED_CONCERN",
            evidenceAndCoverage: "Read the drafts as revised.",
            concerns: [
              {
                id: "C1",
                contract: "R2",
                text: "A late send after a long outage comes all at once.",
                evidence: "lockkeeper/send.go:44 sends every held change in one batch",
                change: "Send each held change in its own message, in order.",
              },
            ],
          },
          "@14:50",
        ),
      ],
      ledger: [
        item({
          id: "C1",
          contract: "R2",
          origin: "closure",
          impact: "A late send after a long outage comes all at once.",
          disposition: "adopted",
          maker: director("It needs only the text changed."),
          disposed: at("@14:55"),
          dispositions: [{ disposition: "adopted", maker: director("It needs only the text changed."), time: at("@14:55") }],
        }),
      ],
      frozen: true,
    },
    (container) => {
      const concerns = container.querySelector<HTMLElement>('[aria-label="Concerns the changes raised"]');
      assert.ok(concerns !== null, "the concerns have no head of their own");
      const concern = findingOf(concerns, "C1");
      assert.equal(textOf(valueOf(concern, "Evidence")), "lockkeeper/send.go:44 sends every held change in one batch");
      assert.equal(textOf(valueOf(concern, "Smallest change")), "Send each held change in its own message, in order.");
    },
  ));
