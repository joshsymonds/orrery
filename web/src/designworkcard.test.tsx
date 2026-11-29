import assert from "node:assert/strict";
import { test } from "node:test";

import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { render } from "preact";
import { act } from "preact/test-utils";

import { childState, designNowSentence, designStateWords, startWords } from "./designwords";
import { ContractSchema } from "./gen/orrery/v1/contracts_pb";
import { type Design, DesignSchema, DesignsGetResponseSchema } from "./gen/orrery/v1/designs_pb";
import { type Epic, EpicSchema, EpicsGetResponseSchema } from "./gen/orrery/v1/epics_pb";
import { ProjectPage } from "./projectpage";
import type { Row } from "./rows";
import { styleDeclaration } from "./teststyle";
import { assertNone, installTestDom, removeTestDom } from "./testdom";
import { buildTree, type Project, type TreeInput } from "./tree";
import { designWorkCardOf } from "./workcard";

// Each test's name carries the words ProjectPage DesignWorkCard: a design on its project's page is one card, its contracts
// and epics lines of it, and never a card of their own (round 8, section 4; D17, D18).

// now is the clock, in unix seconds; the design started 70 minutes before it.
const now = 1_800_000_000;
const conversation = "sess-tide";
const slugs = ["change-feed", "office-alerts", "pilot-push", "alert-history"];

// tideRow is the conversation that works the design, at rest.
const tideRow: Row = {
  key: "tide",
  id: "%16",
  archiveId: conversation,
  kind: "pane",
  label: "Why a pilot saw yesterday's tide table",
  project: "/srv/tide",
  host: "",
  state: "done",
  summary: "",
  question: "",
  questionHash: "",
  tool: "",
  changed: now - 60,
  seen: now - 60,
  unseen: false,
  archived: false,
  putOff: false,
  archiveKind: "session",
};

// tideDesign is the design with its four contracts in the states and epic phases given, change-feed first, the senders after
// it and the history after both.
function tideDesign(states: { state: string; phase?: string }[]): Design {
  const afters = [[], ["change-feed"], ["change-feed"], ["office-alerts", "pilot-push"]];
  return create(DesignSchema, {
    id: "orrery-0668c87/tide-alerts",
    title: "Tide alerts",
    conversation,
    created: BigInt(now - 70 * 60),
    contracts: slugs.map((slug, index) => ({
      id: `work/${slug}`,
      position: BigInt(index + 1),
      state: states[index].state,
      epic: states[index].phase === undefined ? "" : `work/${slug}`,
      epicPhase: states[index].phase ?? "",
      after: afters[index].map((after) => `work/${after}`),
    })),
  });
}

// epicOf is a listed epic of the conversation.
function epicOf(slug: string, init: MessageInitShape<typeof EpicSchema> = {}): Epic {
  return create(EpicSchema, { id: `work/${slug}`, repository: "work", slug, live: true, path: "/srv/tide", steering: conversation, ...init });
}

// projectOf is the one project of the tree over the tide row and the input given.
function projectOf(input: Partial<TreeInput>): Project {
  const projects = buildTree({ rows: [tideRow], epics: [], details: new Map(), contracts: [], host: "", view: "inbox", ...input });
  assert.equal(projects.length, 1);
  return projects[0];
}

// proposedProject is the design with every contract proposed, each a contract hung in the tree.
function proposedProject(record?: MessageInitShape<typeof DesignsGetResponseSchema>): Project {
  return projectOf({
    designs: [tideDesign(slugs.map(() => ({ state: "proposed" })))],
    contracts: slugs.map((slug) => create(ContractSchema, { id: `work/${slug}`, repository: "/srv/tide", title: slug, state: "proposed", conversation, version: 1n })),
    records: record === undefined ? undefined : new Map([["orrery-0668c87/tide-alerts", create(DesignsGetResponseSchema, record)]]),
  });
}

// buildingProject is the design after acceptance: change-feed released, the senders building, the history held.
function buildingProject(): Project {
  return projectOf({
    designs: [
      tideDesign([
        { state: "accepted", phase: "released" },
        { state: "accepted", phase: "building" },
        { state: "accepted", phase: "building" },
        { state: "accepted", phase: "held" },
      ]),
    ],
    epics: [
      epicOf("change-feed", { live: false, outcome: "released" }),
      epicOf("office-alerts"),
      epicOf("pilot-push"),
      epicOf("alert-history"),
    ],
    details: new Map([["work/alert-history", create(EpicsGetResponseSchema, { requirements: [{ id: "R1", state: "proven" }] })]]),
  });
}

// withPage draws the project's page, runs check on it and removes the DOM again, recording each open in opened.
async function withPage(project: Project, check: (container: HTMLElement, opened: string[]) => void): Promise<void> {
  const window = installTestDom();
  const container = document.createElement("div");
  document.body.append(container);
  const opened: string[] = [];
  try {
    act(() => {
      render(
        <ProjectPage project={project} now={now} narrow={false} onOpen={(key) => opened.push(key)} onNewHere={() => {}} onBack={() => {}} />,
        container,
      );
    });
    check(container, opened);
  } finally {
    render(null, container);
    container.remove();
    await removeTestDom(window);
  }
}

test("ProjectPage DesignWorkCard a contract's state, tone and start in its design's words", () => {
  const design = tideDesign([
    { state: "accepted", phase: "released" },
    { state: "accepted", phase: "ended_with_gaps" },
    { state: "set_aside" },
    { state: "accepted", phase: "held" },
  ]);
  assert.deepEqual(
    design.contracts.map((contract) => childState(design, contract)),
    [
      { words: "released", tone: "ok" },
      { words: "ended with gaps", tone: "attention" },
      { words: "set aside", tone: "quiet" },
      { words: "cannot start: office-alerts ended with gaps", tone: "attention" },
    ],
  );
  assert.deepEqual(design.contracts.map(startWords), [
    "starts first",
    "after change-feed",
    "after change-feed",
    "after office-alerts, pilot-push",
  ]);
});

test("ProjectPage DesignWorkCard the pill counts where the contracts stand, and the now sentence says it in words", () => {
  const proposed = tideDesign(slugs.map(() => ({ state: "proposed" })));
  assert.equal(designStateWords(proposed, undefined, now), "4 contracts proposed");
  assert.equal(designNowSentence(proposed, undefined), "4 contracts are proposed, and nothing is built until one is accepted.");
  const building = tideDesign([
    { state: "accepted", phase: "released" },
    { state: "accepted", phase: "building" },
    { state: "accepted", phase: "building" },
    { state: "accepted", phase: "held" },
  ]);
  assert.equal(designStateWords(building, undefined, now), "1 released · 2 building · 1 waits");
  assert.equal(
    designNowSentence(building, undefined),
    "change-feed released. office-alerts and pilot-push are building. alert-history waits for office-alerts and pilot-push.",
  );
  const running = create(DesignsGetResponseSchema, {
    stage: { steps: [{ step: "s1", kind: "research", status: "running" }, { step: "s2", kind: "research", status: "running" }] },
  });
  assert.equal(designNowSentence(create(DesignSchema, {}), running), "2 scouts are out.");
});

test("ProjectPage DesignWorkCard a design is one card under its conversation, with a line for each contract and no card of its own", () =>
  withPage(proposedProject({ stage: { questions: [{ id: 1n, text: "Who hears?" }] } }), (container, opened) => {
    const cards = container.querySelectorAll(".pc-kids .wcard");
    assert.equal(cards.length, 1, "the design is the one card; its contracts are not cards");
    const card = container.querySelector<HTMLElement>(".wcard.dcard");
    assert.ok(card !== null);
    assert.equal(card.getAttribute("data-key"), "design:orrery-0668c87/tide-alerts");
    assert.equal(card.querySelector(".dtab .slug")?.textContent, "tide-alerts", "the tab names the design by its short name");
    assert.ok(card.querySelector(".dtab svg.design-mark") !== null, "the tab leads with the design's mark");
    assert.equal(card.querySelector(".top .pill")?.textContent, "4 contracts proposed");
    assert.ok(card.classList.contains("attention"), "a design that asks is in attention");
    assert.equal(card.querySelector(".dkids > .now")?.textContent, "4 contracts are proposed, and nothing is built until one is accepted.");
    const lines = [...card.querySelectorAll<HTMLElement>(".dkid")];
    assert.deepEqual(lines.map((line) => line.querySelector(".nm")?.textContent), slugs);
    assert.deepEqual(lines.map((line) => line.querySelector(".st")?.textContent), ["proposed", "proposed", "proposed", "proposed"]);
    assert.equal(lines[3].querySelector(".af")?.textContent, "after office-alerts, pilot-push");
    assert.ok(lines[0].querySelector(".cmark") !== null, "a contract leads with its document");
    assert.equal(card.querySelector(".asks span")?.textContent, "1 question open · each contract has something for you");
    assert.match(card.querySelector(".foot span")?.textContent ?? "", /^started \d\d:\d\d · 4 contracts$/);
    act(() => {
      lines[1].click();
    });
    assert.deepEqual(opened, ["contract:work/office-alerts"], "a line opens its own thing, not the design");
    act(() => {
      [...card.querySelectorAll<HTMLButtonElement>("button")].find((button) => button.textContent === "Open the design")?.click();
    });
    assert.deepEqual(opened, ["contract:work/office-alerts", "design:orrery-0668c87/tide-alerts"]);
  }));

test("ProjectPage DesignWorkCard after acceptance each line leads with its epic's rim, toned as it stands", () =>
  withPage(buildingProject(), (container) => {
    const card = container.querySelector<HTMLElement>(".wcard.dcard");
    assert.ok(card?.classList.contains("live"), "a design whose contracts build is live");
    const lines = [...(card?.querySelectorAll<HTMLElement>(".dkid") ?? [])];
    assert.equal(lines.length, 4);
    assert.ok(lines.every((line) => line.querySelector(".epicmark") !== null), "each line leads with its epic's rim");
    assert.deepEqual(
      lines.map((line) => line.querySelector(".st")?.className),
      ["st is-ok", "st is-live", "st is-live", "st is-quiet"],
    );
    const held = [...lines[3].querySelectorAll(".epicmark .rim")].map((segment) => segment.getAttribute("data-state"));
    assert.deepEqual(held, ["not_reached"], "the epic the order holds draws its rim grey");
    assert.match(card?.querySelector(".foot span")?.textContent ?? "", /· 4 contracts, all accepted$/);
    assertNone(card?.querySelector(".asks"), "a design that asks nothing draws no asks");
    assert.equal(styleDeclaration(".dcard .dkid .st.is-live", "color"), "var(--o-role-live)");
  }));

test("ProjectPage DesignWorkCard a design with no conversation of its own is named for itself", () => {
  const archived = { ...tideRow, archived: true };
  const project = buildTree({
    rows: [archived],
    epics: [],
    details: new Map(),
    contracts: [],
    designs: [create(DesignSchema, { id: "orrery-0668c87/quiet-hours", title: "Quiet hours", conversation, created: BigInt(now - 60) })],
    records: new Map([["orrery-0668c87/quiet-hours", create(DesignsGetResponseSchema, { stage: { questions: [{ id: 1n }] } })]]),
    host: "",
    view: "inbox",
  })[0];
  return withPage(project, (container) => {
    const row = container.querySelector(".pc-row");
    assert.equal(row?.querySelector(".t")?.textContent, "quiet-hours");
    assert.equal(row?.querySelector(".glyph")?.getAttribute("data-state"), "waiting", "a design that asks is waiting");
    assert.equal(designWorkCardOf(project.convos[0].designs?.[0] ?? assert.fail("no design"), now).state, "1 question for you");
  });
});
