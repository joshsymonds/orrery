import assert from "node:assert/strict";
import { test } from "node:test";

import { create } from "@bufbuild/protobuf";
import { render } from "preact";
import { act } from "preact/test-utils";

import { DesignsList, listOf, thingsCount } from "./designslist";
import { type Contract, ContractSchema } from "./gen/orrery/v1/contracts_pb";
import { type Design, DesignSchema, type DesignsGetResponse, DesignsGetResponseSchema, DesignStageSchema } from "./gen/orrery/v1/designs_pb";
import { type Epic, EpicSchema } from "./gen/orrery/v1/epics_pb";
import type { Row } from "./rows";
import { assertNone, installTestDom, removeTestDom } from "./testdom";
import { buildTree, type Convo } from "./tree";

// Each test draws the list of an invented conversation's designs into a container on a fresh DOM, from the inbox's tree, and
// reads the DOM. Nothing reads the clock.

const now = 100_000;
const repository = "invented-1234567";
const session = "invented-conversation";

// row is the invented conversation the designs belong to.
const row: Row = {
  key: `session:${session}`,
  id: session,
  archiveId: session,
  kind: "session",
  archiveKind: "session",
  label: "Invented backlog",
  project: "/work/invented",
  host: "",
  state: "working",
  summary: "",
  question: "",
  questionHash: "",
  tool: "",
  changed: now,
  seen: now,
  unseen: false,
  archived: false,
  putOff: false,
};

// epic is a live epic the conversation steers.
function epic(slug: string): Epic {
  return create(EpicSchema, { id: `${repository}/${slug}`, repository, slug, live: true, steering: session, outcome: "accepted" });
}

// built is a design whose two contracts are accepted: one released, one building.
const built = create(DesignSchema, {
  id: "invented-design/tide-alerts",
  title: "Tide alerts",
  conversation: session,
  created: BigInt(now - 3600),
  contracts: [
    { id: `${repository}/feed`, epic: `${repository}/feed`, state: "accepted", epicPhase: "released", position: 1n },
    { id: `${repository}/office`, epic: `${repository}/office`, state: "accepted", epicPhase: "accepted", position: 2n },
  ],
});

// asking is a design with no contracts yet.
const asking = create(DesignSchema, {
  id: "invented-design/quiet-hours",
  title: "Quiet hours",
  conversation: session,
  created: BigInt(now - 1800),
  state: "no contracts yet",
});

// convoOf is the conversation as the inbox's tree holds it, over the designs, epics and contracts given.
function convoOf(designs: Design[], epics: Epic[], contracts: Contract[] = []): Convo {
  const tree = buildTree({ rows: [row], epics, details: new Map(), contracts, designs, host: "", view: "inbox" });
  const found = tree.flatMap((project) => project.convos).find((candidate) => candidate.key === row.key);
  assert.ok(found !== undefined, "the tree draws the conversation");
  return found;
}

// withList draws the list of convo into a fresh DOM and runs check on its container.
async function withList(
  convo: Convo,
  recordOf: (id: string) => DesignsGetResponse | null,
  check: (container: HTMLElement, opened: string[]) => void | Promise<void>,
): Promise<void> {
  const window = installTestDom();
  const container = document.createElement("div");
  document.body.appendChild(container);
  const opened: string[] = [];
  try {
    render(<DesignsList convo={convo} now={now} recordOf={recordOf} onOpen={(key) => opened.push(key)} />, container);
    await check(container, opened);
  } finally {
    render(null, container);
    container.remove();
    await removeTestDom(window);
  }
}

// texts is the text of each element under root that matches selector, in order.
function texts(root: ParentNode, selector: string): string[] {
  return Array.from(root.querySelectorAll(selector)).map((element) => element.textContent ?? "");
}

test("DesignsList: each design is a block headed by its face and short name with the word design, its epics in a well, then what has no design", async () => {
  const convo = convoOf([built, asking], [epic("feed"), epic("office"), epic("loose")]);
  await withList(convo, () => null, (container) => {
    const groups = Array.from(container.querySelectorAll(".designs-list > .hgroup"));
    assert.equal(groups.length, 3, "two designs, then the group of what has no design");
    assert.deepEqual(texts(container, ".hgroup.nest > .hrow.design .dtab .nm"), ["tide-alerts", "quiet-hours"], "each by its short name");
    assert.deepEqual(texts(container, ".hgroup.nest > .hrow.design > .rlabel"), ["design", "design"]);
    assert.deepEqual(
      Array.from(groups[0].querySelectorAll(".dtab .dotgrid > i")).map((dot) => (dot as HTMLElement).dataset.tone),
      ["ok", "live"],
      "the design's face is its dots",
    );
    assert.deepEqual(texts(groups[0], ".hkids > .hrow.epic .nm"), ["feed", "office"], "its epics are in its well");
    assertNone(groups[1].querySelector(".hkids"), "a design with nothing has no well");
    assert.equal(groups[2].querySelector(":scope > .rlabel")?.textContent, "a Change with no design");
    assert.deepEqual(texts(groups[2], ".hrow.epic .nm"), ["loose"]);
  });
});

test("DesignsList: a design's line counts its contracts and says where they stand, and what it asks is under it in attention", async () => {
  const convo = convoOf([built, asking], [epic("feed"), epic("office")]);
  const record = create(DesignsGetResponseSchema, {
    design: asking,
    stage: create(DesignStageSchema, { steps: [{ kind: "research", status: "done", created: BigInt(now - 600) }], questions: [{ id: 1n }, { id: 2n }] }),
  });
  await withList(convo, (id) => (id === asking.id ? record : null), (container) => {
    const [first, second] = Array.from(container.querySelectorAll<HTMLElement>(".hrow.design"));
    assert.equal(first.querySelector(".st")?.textContent, "2 contracts · 1 of 2 released · office is building");
    assert.equal(first.dataset.tone, "live", "a design being built is live");
    assert.equal(second.querySelector(".sub")?.textContent, "2 questions for you", "what it asks, under its line");
    assert.equal(second.dataset.tone, "attention");
  });
});

test("DesignsList: a design with no contracts whose record is not read says the state the server gives it", async () => {
  await withList(convoOf([asking], []), () => null, (container) => {
    assert.equal(container.querySelector(".hrow.design .st")?.textContent, "no contracts yet");
  });
});

test("DesignsList: a press on a design's head opens the design, and on a row the thing it names", async () => {
  const lone = create(ContractSchema, { id: `${repository}/picker`, state: "proposed", conversation: session, version: 1n });
  const convo = convoOf([built], [epic("feed"), epic("office")], [lone]);
  await withList(convo, () => null, async (container, opened) => {
    await act(() => container.querySelector<HTMLElement>(".hrow.design")?.click());
    await act(() => container.querySelector<HTMLElement>(".hkids > .hrow.epic")?.click());
    await act(() => container.querySelector<HTMLElement>(".hgroup:not(.nest) > .hrow.contract")?.click());
    assert.deepEqual(opened, [`design:${built.id}`, `epic:${repository}/feed`, `contract:${lone.id}`]);
    assert.equal(container.querySelector(".hgroup:not(.nest) > .rlabel")?.textContent, "a contract with no design");
  });
});

test("DesignsList: listOf holds the designs and what no design holds, and the count is both", () => {
  const convo = convoOf([built, asking], [epic("feed"), epic("office"), epic("loose")]);
  const model = listOf(convo);
  assert.deepEqual(model.designs.map((node) => node.key), [`design:${built.id}`, `design:${asking.id}`]);
  assert.deepEqual(model.loose.map((hung) => hung.key), [`epic:${repository}/loose`]);
  assert.equal(thingsCount(model), 3);
});
