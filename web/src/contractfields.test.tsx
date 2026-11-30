import assert from "node:assert/strict";
import { test } from "node:test";

import { create } from "@bufbuild/protobuf";
import { type VNode, render } from "preact";
import { act } from "preact/test-utils";

import { ContractBody } from "./contract";
import { AfterChips } from "./contractline";
import { afterChipsOf as contractAfterChips } from "./contracts";
import { DesignCard } from "./designcard";
import { DecidedForYou } from "./designdelegated";
import { afterChipsOf as designAfterChips } from "./designwords";
import { at } from "./fixtures/clock";
import { officeBody, officeRequirements } from "./fixtures/contractdesign";
import { feed, history, office, pilots, proposedAll, recordOf, designOf } from "./fixtures/design";
import {
  type Design,
  DesignContractSchema,
  DesignDecisionSchema,
  DesignDelegationSchema,
  DesignSchema,
  DesignStartAfterSchema,
} from "./gen/orrery/v1/designs_pb";
import { EpicFailureSchema, EpicPremiseSchema, type EpicRequirement, EpicRequirementSchema } from "./gen/orrery/v1/epics_pb";
import { installTestDom, removeTestDom } from "./testdom";

// drawn renders node into a fresh container, runs check on it, and removes it however the check ends.
async function drawn(node: VNode, check: (container: HTMLElement) => Promise<void> | void): Promise<void> {
  const window = installTestDom();
  const container = document.createElement("div");
  document.body.append(container);
  try {
    await act(() => {
      render(node, container);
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

// one returns the first element under root that matches selector, which must be there.
function one(root: ParentNode, selector: string): HTMLElement {
  const found = root.querySelector<HTMLElement>(selector);
  assert.ok(found !== null, `no element matches ${selector}`);
  return found;
}

// startOrder is an invented design of four contracts in start order. The feed starts first; the office and the pilots
// start after it, the office with a reason and the pilots with none; the history starts after both, with a reason for each.
function startOrder(): Design {
  return create(DesignSchema, {
    id: "tidepool/tide-alerts",
    title: "Why a pilot saw yesterday’s tide table",
    contracts: [
      create(DesignContractSchema, {
        id: feed,
        title: "A published tide table that changes is recorded as a change.",
        repository: "tidepool",
        state: "proposed",
        position: 1n,
      }),
      create(DesignContractSchema, {
        id: office,
        title: "The harbour office hears within a minute when a tide table changes.",
        repository: "tidepool",
        state: "proposed",
        position: 2n,
        after: [feed],
        startsAfter: [create(DesignStartAfterSchema, { after: feed, reason: "The office reads the change record." })],
      }),
      create(DesignContractSchema, {
        id: pilots,
        title: "Pilots on shift get the change on their phones.",
        repository: "tidepool",
        state: "proposed",
        position: 3n,
        after: [feed],
        startsAfter: [create(DesignStartAfterSchema, { after: feed, reason: "" })],
      }),
      create(DesignContractSchema, {
        id: history,
        title: "The office can look back at every alert that was sent.",
        repository: "tidepool",
        state: "proposed",
        position: 4n,
        after: [office, pilots],
        startsAfter: [
          create(DesignStartAfterSchema, { after: office, reason: "It lists what the office was sent." }),
          create(DesignStartAfterSchema, { after: pilots, reason: "It lists the pushes to pilots too." }),
        ],
      }),
    ],
  });
}

test("ContractFieldsWeb: an after chip carries its reason as its tip, in the design's row and in a contract's line, and a chip with none has no tip", async () => {
  const design = startOrder();
  await drawn(<DesignCard design={design} onOpenContract={() => undefined} />, (container) => {
    const chipsOf = (id: string) => [...container.querySelectorAll<HTMLElement>(`button.design-contract[data-contract="${id}"] .afters .chip`)];
    assert.equal(chipsOf(office)[0]?.getAttribute("title"), "The office reads the change record.");
    assert.deepEqual(
      chipsOf(history).map((chip) => chip.getAttribute("title")),
      ["It lists what the office was sent.", "It lists the pushes to pilots too."],
    );
    assert.equal(chipsOf(pilots)[0]?.hasAttribute("title"), false, "a chip with no reason has a tip");
  });
  await drawn(
    <AfterChips
      chips={[
        { id: feed, name: "change-feed", reason: "The feed is the source.", met: false, broken: false },
        { id: pilots, name: "pilot-push", reason: "", met: true, broken: false },
      ]}
    />,
    (container) => {
      const chips = [...container.querySelectorAll<HTMLElement>(".afters .chip")];
      assert.equal(chips[0]?.getAttribute("title"), "The feed is the source.");
      assert.equal(chips[1]?.hasAttribute("title"), false, "a chip with no reason has a tip");
    },
  );
});

test("ContractFieldsWeb: what a contract starts after carries the reason its startsAfter gives each after, and none for an after given none", () => {
  const design = startOrder();
  const officeContract = design.contracts[1];
  const pilotsContract = design.contracts[2];
  const historyContract = design.contracts[3];
  assert.ok(officeContract !== undefined && pilotsContract !== undefined && historyContract !== undefined, "the design holds its four contracts");
  const reasons = (chips: { reason: string }[]) => chips.map((chip) => chip.reason);
  assert.deepEqual(
    reasons(designAfterChips(historyContract, design.contracts, new Map())),
    ["It lists what the office was sent.", "It lists the pushes to pilots too."],
  );
  assert.deepEqual(reasons(designAfterChips(pilotsContract, design.contracts, new Map())), [""]);
  assert.deepEqual(reasons(contractAfterChips(officeContract, design)), ["The office reads the change record."]);
  assert.deepEqual(reasons(contractAfterChips(pilotsContract, design)), [""]);
});

test("ContractFieldsWeb: a failure with a verb leads its response with the verb in bold, and a failure without one draws its response as today", () => {
  const body = officeBody({
    failures: [
      create(EpicFailureSchema, { id: "F1", text: "An alert named the wrong port.", rating: "severe", response: "the port is read from the table.", verb: "prevent" }),
      create(EpicFailureSchema, { id: "F2", text: "The office received the same alert twice.", rating: "serious", response: "repeats are dropped.", verb: "reduce" }),
      create(EpicFailureSchema, { id: "F3", text: "A table was withdrawn.", rating: "limited", response: "watch: the logs.", verb: "" }),
    ],
  });
  return drawn(<ContractBody contract={body} requirements={officeRequirements()} />, (container) => {
    const responseOf = (id: string) => {
      const cells = [...one(container, `.tr[data-row="${id}"]`).querySelectorAll<HTMLElement>(":scope > span")];
      return cells.at(-1);
    };
    const f1 = responseOf("F1");
    assert.equal(f1?.firstElementChild?.tagName, "B", "the verb is not in bold");
    assert.equal(textOf(f1?.firstElementChild), "prevent:");
    assert.equal(textOf(f1), "prevent: the port is read from the table.");
    assert.equal(textOf(responseOf("F2")?.firstElementChild), "reduce:");
    const f3 = responseOf("F3");
    assert.equal(f3?.querySelector("b"), null, "a failure with no verb draws a bold lead");
    assert.equal(textOf(f3), "watch: the logs.");
  });
});

test("ContractFieldsWeb: a premise that survives draws the chip what you asked for survives, and not the bad one", () => {
  const body = officeBody({
    premises: [create(EpicPremiseSchema, { id: "P1", text: "The endpoint answers.", ifWrong: "Sends queue.", survives: true })],
  });
  return drawn(<ContractBody contract={body} requirements={officeRequirements()} />, (container) => {
    const row = one(container, '.tr[data-row="P1"]');
    assert.equal(textOf(one(row, ".chip.ok")), "what you asked for survives");
    assert.equal(row.querySelector(".chip.bad"), null, "a premise that survives draws the bad chip");
  });
});

test("ContractFieldsWeb: a premise that cannot survive draws cannot survive in the bad role, and a premise the contract does not say draws no chip", () => {
  const body = officeBody({
    premises: [
      create(EpicPremiseSchema, { id: "P2", text: "The endpoint answers.", ifWrong: "The office gets nothing.", survives: false }),
      create(EpicPremiseSchema, { id: "P3", text: "The table is well formed.", ifWrong: "A port is misread." }),
    ],
  });
  return drawn(<ContractBody contract={body} requirements={officeRequirements()} />, (container) => {
    const cannot = one(container, '.tr[data-row="P2"] .chip.bad');
    assert.equal(textOf(cannot), "cannot survive");
    assert.equal(one(container, '.tr[data-row="P2"]').querySelector(".chip.ok"), null, "a premise that cannot survive draws the good chip");
    assert.equal(container.querySelector('.tr[data-row="P3"] .chip'), null, "a premise the contract does not say draws a chip");
  });
});

test("ContractFieldsWeb: a requirement's test files and its command draw in code, in that order, before its conclusion", () => {
  const requirements: EpicRequirement[] = [
    create(EpicRequirementSchema, {
      id: "R1",
      text: "A changed table alerts the office within a minute.",
      kind: "check",
      tests: ["alerts/sender_test.go", "alerts/port_test.go"],
      capture: ["go", "test", "./alerts", "-run", "AlertWithinMinute"],
      conclusion: "The send follows the change record.",
    }),
    create(EpicRequirementSchema, {
      id: "R2",
      text: "One table makes one alert.",
      kind: "check",
      tests: ["alerts/dedupe_test.go"],
      conclusion: "A repeat of the same change sends nothing.",
    }),
  ];
  return drawn(<ContractBody contract={officeBody()} requirements={requirements} />, (container) => {
    const evidenceOf = (id: string) =>
      [...one(container, `.tr[data-row="${id}"]`).querySelectorAll<HTMLElement>(":scope > span > code, :scope > span > .proves")].map(
        (element) => ({ tag: element.tagName, text: element.textContent }),
      );
    assert.deepEqual(evidenceOf("R1"), [
      { tag: "CODE", text: "alerts/sender_test.go" },
      { tag: "CODE", text: "alerts/port_test.go" },
      { tag: "CODE", text: "go test ./alerts -run AlertWithinMinute" },
      { tag: "SPAN", text: "The send follows the change record." },
    ]);
    assert.deepEqual(evidenceOf("R2"), [
      { tag: "CODE", text: "alerts/dedupe_test.go" },
      { tag: "SPAN", text: "A repeat of the same change sends nothing." },
    ]);
  });
});

test("ContractFieldsWeb: the Decided for you table names the contract of a kept or struck added row, and a row with no contract names none", () => {
  const delegation = create(DesignDelegationSchema, {
    seq: 1n,
    kinds: ["keep", "strike"],
    message: "Decide the added rows the way I would.",
    time: at("@13:58"),
    decisions: [
      create(DesignDecisionSchema, { kind: "keep", ref: "A1", text: "Keep the retry.", reason: "A dropped send would lose an alert.", contract: office, time: at("@14:58") }),
      create(DesignDecisionSchema, { kind: "strike", ref: "A2", text: "Strike the banner.", reason: "Nobody reads it.", contract: office, time: at("@15:02") }),
      create(DesignDecisionSchema, { kind: "keep", ref: "A3", text: "Keep the log line.", reason: "It helps a reader.", contract: "", time: at("@15:04") }),
    ],
  });
  const record = recordOf(designOf(proposedAll), { delegations: [delegation] });
  return drawn(<DecidedForYou record={record} onOpenContract={() => undefined} onGo={() => undefined} />, (container) => {
    const rows = [...one(container, '[aria-label="Added rows it kept or struck"]').querySelectorAll<HTMLElement>(".tr.decidedrow")];
    assert.deepEqual(rows.map((row) => textOf(row.querySelector(".ink-3"))), ["· office-alerts", "· office-alerts", null]);
  });
});
