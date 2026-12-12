import assert from "node:assert/strict";
import { test, type TestContext } from "node:test";

import { create } from "@bufbuild/protobuf";
import { createClient, createRouterTransport } from "@connectrpc/connect";
import { type JSX, render } from "preact";
import { act } from "preact/test-utils";

import { ContractRecord, type ContractRecordProps } from "./contractrecord";
import { ContractWork, type ContractWorkEpic, workSentence } from "./contractwork";
import { at } from "./fixtures/clock";
import { accepting, inTheApp, officeEpic, officeGet, officeId, officeWork } from "./fixtures/contractdesign";
import {
  ContractRequirementTaskSchema,
  ContractRequirementWorkSchema,
  Contracts,
  type ContractsGetResponse,
} from "./gen/orrery/v1/contracts_pb";
import { EvidenceRunSchema } from "./gen/orrery/v1/epics_pb";
import { assertNone, installTestDom, removeTestDom } from "./testdom";
import { turn, until } from "./testwait";

// withWork renders the element into a fresh test DOM, runs the check on its container, and removes the DOM.
async function withWork(element: JSX.Element, check: (container: HTMLElement) => void): Promise<void> {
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

// all returns the elements under root that match selector, in document order.
function all(root: ParentNode, selector: string): HTMLElement[] {
  return Array.from(root.querySelectorAll<HTMLElement>(selector));
}

// textOf returns the text of the first element under root that matches selector, which must be there.
function textOf(root: ParentNode, selector: string): string {
  const found = root.querySelector(selector);
  assert.ok(found !== null, `no element matches ${selector}`);
  return found.textContent.trim();
}

// requirementOf returns the drawn requirement whose id is id, which must be there.
function requirementOf(root: ParentNode, id: string): HTMLElement {
  const found = root.querySelector<HTMLElement>(`[data-requirement="${id}"]`);
  assert.ok(found !== null, `no requirement ${id}`);
  return found;
}

// cellsOf is a requirement row's red and green proof cells' words and tones.
function cellsOf(row: HTMLElement): string[][] {
  return all(row, ".cell").map((cell) => [cell.textContent.trim(), [...cell.classList].filter((name) => name !== "cell").join(" ")]);
}

// greenRun is a green evidence run that passed, as serve gives the proof of a proven requirement.
function greenRun(id: string) {
  return create(EvidenceRunSchema, { id, phase: "green", state: "ended", passed: true, verdict: "holds", exit: 0 });
}

// task is a task that covers a requirement, with the status and place serve gives it.
function task(id: string, title: string, status: string, place: string) {
  return create(ContractRequirementTaskSchema, { id, title, status, place });
}

// The requirements of the tests: one in each state serve names, served in an order that is not their id order, so the
// check is that the work is drawn in the order it is served.
const requirements = [
  create(ContractRequirementWorkSchema, { id: "R3", text: "One table makes one alert.", state: "not started" }),
  create(ContractRequirementWorkSchema, {
    id: "R1",
    text: "A changed table alerts the office within a minute.",
    state: "proven",
    tasks: [task("T1", "watch-publish", "done", "integrated")],
    proof: greenRun("E1"),
  }),
  create(ContractRequirementWorkSchema, {
    id: "R2",
    text: "An unchanged table sends nothing.",
    state: "being worked",
    tasks: [task("T2", "compare-hash", "open", "implement")],
  }),
  create(ContractRequirementWorkSchema, {
    id: "R4",
    text: "The alert names the table’s own port.",
    state: "failed",
    tasks: [task("T4", "port-from-table", "gap", "green")],
  }),
];

// door is the epic's door the tests give, building, whose press counts.
function door(onOpen?: () => void): ContractWorkEpic {
  return { name: "office-alerts", words: "building · 16 min", tone: "live", onOpen };
}

test("ContractWork: the work is headed with how many requirements are proven", async () => {
  await withWork(<ContractWork work={requirements} epic={null} />, (container) => {
    const head = container.querySelector<HTMLElement>(".contract-work > .sec");
    assert.ok(head !== null);
    assert.equal(head.getAttribute("data-hue"), "live");
    assert.ok(head.querySelector("svg.icon") !== null, "the head leads with the pools mark");
    assert.equal(textOf(head, ".name"), "The work");
    assert.equal(textOf(head, ".n"), "1 of 4 requirements proven");
  });
});

test("ContractWork: each requirement draws its id, text and state with its icon and tone, in the order served", async () => {
  await withWork(<ContractWork work={requirements} epic={null} />, (container) => {
    assert.deepEqual(
      all(container, "[data-requirement]").map((row) => row.getAttribute("data-requirement")),
      ["R3", "R1", "R2", "R4"],
    );
    const expected = [
      { id: "R3", text: "One table makes one alert.", state: "not reached", tone: "", icon: false },
      { id: "R1", text: "A changed table alerts the office within a minute.", state: "proven", tone: "ok", icon: true },
      { id: "R2", text: "An unchanged table sends nothing.", state: "being worked", tone: "live", icon: false },
      { id: "R4", text: "The alert names the table’s own port.", state: "failed", tone: "bad", icon: true },
    ];
    for (const want of expected) {
      const row = requirementOf(container, want.id);
      assert.equal(textOf(row, ".idc"), want.id);
      assert.equal(textOf(row, ".strong"), want.text);
      const chip = row.querySelector(".chip");
      assert.ok(chip !== null);
      assert.equal(chip.textContent.trim(), want.state);
      assert.deepEqual([...chip.classList].filter((name) => name !== "chip"), want.tone === "" ? [] : [want.tone]);
      assert.equal(chip.querySelector("svg") !== null, want.icon, `the ${want.state} chip's icon`);
    }
  });
});

test("ContractWork: with the epic's detail each requirement reads its state from the epic, held on the owner with its wait", async () => {
  await withWork(
    <ContractWork work={officeWork()} epic={door()} detail={officeEpic(true)} now={Number(at("@16:10"))} />,
    (container) => {
      const held = requirementOf(container, "R2");
      assert.equal(held.getAttribute("data-state"), "held");
      assert.ok(held.classList.contains("attention"));
      assert.equal(textOf(held, ".chip"), "held on you");
      assert.ok(held.querySelector(".chip.attention svg") !== null, "held carries its question mark");
      assert.equal(textOf(held, ".proves.is-attention"), "waits on your answer · 5 min");
      assert.equal(requirementOf(container, "R4").getAttribute("data-state"), "not_reached");
    },
  );
});

test("ContractWork: each task working a requirement is a line of its pips, its title and what it is doing", async () => {
  await withWork(<ContractWork work={officeWork()} epic={door()} detail={officeEpic()} />, (container) => {
    const line = (id: string) => {
      const found = container.querySelector<HTMLElement>(`.wtask[data-task="${id}"]`);
      assert.ok(found !== null, `no task ${id}`);
      return found;
    };
    assert.equal(all(line("T1"), ".pips i").length, 5);
    assert.deepEqual(all(line("T1"), ".pips i").map((pip) => pip.getAttribute("data-tone")), ["ok", "ok", "ok", "ok", "ok"]);
    assert.equal(line("T1").textContent?.includes("sender"), true);
    assert.equal(textOf(line("T1"), ".ink-3"), "done");
    assert.deepEqual(all(line("T2"), ".pips i").map((pip) => pip.getAttribute("data-tone")), ["ok", "run", "none", "none", "none"]);
    assert.equal(textOf(line("T2"), ".ink-3"), "implement");
    assert.equal(textOf(line("T4"), ".ink-3"), "not started");
  });
});

test("ContractWork: without the epic's detail a task draws its title and place, and a requirement with none says so", async () => {
  await withWork(<ContractWork work={requirements} epic={null} />, (container) => {
    const r2 = requirementOf(container, "R2");
    assertNone(r2.querySelector(".pips"), "no detail, no pips");
    assert.equal(textOf(r2, ".wtask"), "compare-hashimplement");
    assert.equal(textOf(requirementOf(container, "R3"), ".tasks"), "no task yet");
  });
});

test("ContractWork: red and green proof are separate cells, read from the epic's runs", async () => {
  await withWork(<ContractWork work={officeWork()} epic={door()} detail={officeEpic()} />, (container) => {
    assert.deepEqual(cellsOf(requirementOf(container, "R1")), [
      ["fails at base", "ok"],
      ["passes", "ok"],
    ]);
    assert.deepEqual(cellsOf(requirementOf(container, "R2")), [
      ["fails at base", "ok"],
      ["running", "live"],
    ]);
    assert.deepEqual(cellsOf(requirementOf(container, "R3")), [
      ["running", "live"],
      ["not yet", "none"],
    ]);
    assert.deepEqual(cellsOf(requirementOf(container, "R4")), [
      ["no test yet", "none"],
      ["not yet", "none"],
    ]);
  });
});

test("ContractWork: without the epic's detail the green cell reads the work's proof, and red has no test yet", async () => {
  await withWork(<ContractWork work={requirements} epic={null} />, (container) => {
    assert.deepEqual(cellsOf(requirementOf(container, "R1")), [
      ["no test yet", "none"],
      ["passes", "ok"],
    ]);
    assert.deepEqual(cellsOf(requirementOf(container, "R2")), [
      ["no test yet", "none"],
      ["not yet", "none"],
    ]);
  });
});

test("ContractWork: the epic's door draws its rim large, its name, pill and sentence, and a press opens it once", async () => {
  let opened = 0;
  await withWork(
    <ContractWork work={officeWork()} epic={door(() => (opened += 1))} detail={officeEpic()} />,
    (container) => {
      const head = container.querySelector<HTMLButtonElement>(".contract-work > button.workhead");
      assert.ok(head !== null, "the door follows the head");
      assert.ok(head.querySelector(".epicmark") !== null, "the door leads with the epic's rim");
      assert.equal(head.querySelectorAll(".epicmark circle.rim").length, 4);
      assert.equal(textOf(head, ".wt b"), "office-alerts");
      assert.equal(textOf(head, ".pill"), "building · 16 min");
      assert.equal(head.querySelector(".pill")?.getAttribute("data-tone"), "live");
      assert.equal(textOf(head, ".ws"), "One requirement is proven, two are being worked on, and one has not started.");
      assert.equal(textOf(head, ".end"), "open the Change");
      head.click();
      assert.equal(opened, 1);
    },
  );
});

test("ContractWork: a door with nothing to open says nothing of opening, and no epic draws no door", async () => {
  await withWork(<ContractWork work={requirements} epic={door()} />, (container) => {
    const head = container.querySelector<HTMLButtonElement>("button.workhead");
    assert.ok(head !== null);
    assert.equal(head.disabled, true);
    assertNone(head.querySelector(".end"), "no open the Change");
  });
  await withWork(<ContractWork work={requirements} epic={null} />, (container) => {
    assertNone(container.querySelector(".workhead"), "no epic, no door");
    assertNone(container.querySelector("button"), "no epic, no button");
    assert.equal(all(container, "[data-requirement]").length, 4);
  });
});

test("ContractWork: the sentence counts each state in words, the states with none left out", () => {
  assert.equal(workSentence(["proven", "flight", "flight", ""]), "One requirement is proven, two are being worked on, and one has not started.");
  assert.equal(workSentence(["proven", "proven"]), "Two requirements are proven.");
  assert.equal(workSentence(["held", "failed"]), "One requirement waits on you, and one failed.");
  assert.equal(workSentence([]), "No requirement yet.");
});

// accepted is office-alerts accepted at v1 in the app, its Get carrying the work given.
function accepted(work = officeWork()): ContractsGetResponse {
  return officeGet({ state: "accepted", states: [accepting(1n, "@15:04", inTheApp())], work });
}

// drawRecord draws the record of office-alerts, its Contracts.Get answering with response, with the props given over the
// record's defaults. It waits until the contract is drawn, runs check on the record's element, and removes the DOM however
// check ends.
async function drawRecord(
  t: TestContext,
  response: ContractsGetResponse,
  props: Partial<ContractRecordProps>,
  check: (container: HTMLElement) => void | Promise<void>,
): Promise<void> {
  const window = installTestDom();
  const container = document.createElement("div");
  const transport = createRouterTransport(({ service }) => {
    service(Contracts, {
      get: async () => response,
    });
  });
  const defaults: ContractRecordProps = {
    id: officeId,
    clients: { contracts: createClient(Contracts, transport) },
    writer: (session) => `writer ${session}`,
    hasEpic: false,
    live: true,
  };
  try {
    await act(() => {
      render(<ContractRecord {...defaults} {...props} />, container);
    });
    await until(t.signal, () => container.querySelector(".dline") !== null, "the contract to be drawn", {
      step: () => act(turn),
    });
    await check(container);
  } finally {
    await act(() => {
      render(null, container);
    });
    await removeTestDom(window);
  }
}

test("ContractWork: an accepted contract whose Get carries work draws it under the decision line, before its sections", async (t) => {
  await drawRecord(t, accepted(), { hasEpic: true, onOpenEpic: () => undefined, epic: { words: "building · 16 min", detail: officeEpic() } }, (container) => {
    const document = container.querySelector(".contract-record > article.contract");
    assert.ok(document !== null, "the contract document is drawn");
    const [first, second, third] = Array.from(document.children);
    assert.ok(first !== undefined && first.classList.contains("dline"), "the decision line comes first");
    assert.ok(second !== undefined && second.classList.contains("contract-work"), "the work follows it");
    assert.equal(third?.getAttribute("aria-label"), "What you asked for", "then the sections");
    assert.deepEqual(
      all(container, "[data-requirement]").map((row) => row.getAttribute("data-requirement")),
      ["R1", "R2", "R3", "R4"],
    );
    assert.equal(textOf(container, ".workhead .pill"), "building · 16 min");
  });
});

test("ContractWork: the work's door on the record opens the contract's epic by its id", async (t) => {
  const opened: string[] = [];
  const props = { hasEpic: true, onOpenEpic: (epic: string) => opened.push(epic) };
  await drawRecord(t, accepted(), props, async (container) => {
    const head = container.querySelector<HTMLButtonElement>(".contract-work .workhead");
    assert.ok(head !== null, "the work has its epic's door");
    assert.equal(textOf(head, ".wt b"), "office-alerts");
    await act(() => {
      head.click();
    });
    assert.deepEqual(opened, [officeId]);
  });
});

test("ContractWork: with no epic on the page the work draws no door, and its requirements still are drawn", async (t) => {
  await drawRecord(t, accepted(), { hasEpic: false, onOpenEpic: undefined }, (container) => {
    assert.ok(container.querySelector(".contract-work") !== null, "the work is drawn");
    assertNone(container.querySelector(".contract-work .workhead"), "no epic, no door");
    assert.equal(all(container, "[data-requirement]").length, 4);
  });
});

test("ContractWork: an accepted contract whose Get carries no work draws no work section", async (t) => {
  await drawRecord(t, accepted([]), { hasEpic: true, onOpenEpic: () => undefined }, (container) => {
    assertNone(container.querySelector(".contract-work"), "the record draws no work section");
    const document = container.querySelector(".contract-record > article.contract");
    assert.equal(document?.children[1]?.getAttribute("aria-label"), "What you asked for");
  });
});

test("ContractWork: a proposed contract draws no work section, even when its Get carries work", async (t) => {
  await drawRecord(t, officeGet({ work: officeWork() }), { hasEpic: true, onOpenEpic: () => undefined }, (container) => {
    assertNone(container.querySelector(".contract-work"), "the record draws no work section");
  });
});
