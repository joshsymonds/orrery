import assert from "node:assert/strict";
import { test } from "node:test";

import { create } from "@bufbuild/protobuf";
import { render } from "preact";
import { act } from "preact/test-utils";

import { DesignCard, type DesignCardProps } from "./designcard";
import { DesignPage, type DesignPageProps } from "./designpage";
import { at } from "./fixtures/clock";
import {
  acceptedAll,
  designOf,
  draftsOf,
  feed,
  history,
  listedContracts,
  office,
  pilots,
  portNames,
  proposedAll,
  proposedGets,
  quietHours,
  recordOf,
} from "./fixtures/design";
import { DesignStartAfterSchema } from "./gen/orrery/v1/designs_pb";
import { noticeClock } from "./noticewords";
import { assertNone, installTestDom, removeTestDom } from "./testdom";

// listed are the four proposed contracts as the list holds them, with their versions and levels of care.
const listed = listedContracts();

// proposedWithDrafts is the design of the four proposed contracts with the two drafts beside them.
const proposedWithDrafts = designOf(proposedAll, draftsOf());

// now is 14:41, the fixtures' instant.
const now = Number(at("@14:41"));

// withCard renders DesignCard with the props given into a fresh container, runs check on it, and removes it.
async function withCard(props: DesignCardProps, check: (container: HTMLElement) => Promise<void> | void): Promise<void> {
  const window = installTestDom();
  const container = document.createElement("div");
  document.body.append(container);
  try {
    await act(() => {
      render(<DesignCard {...props} />, container);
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

// withPage renders DesignPage with the props given into a fresh container, runs check on it, and removes it.
async function withPage(props: Partial<DesignPageProps>, check: (container: HTMLElement) => Promise<void> | void): Promise<void> {
  const window = installTestDom();
  const container = document.createElement("div");
  document.body.append(container);
  try {
    await act(() => {
      render(
        <DesignPage
          design={designOf()}
          get={null}
          error=""
          now={now}
          onOpenContract={() => undefined}
          onAnswer={async () => {}}
          {...props}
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

// textOf is an element's text with its runs of space made one, or null for no element.
function textOf(element: Element | null | undefined): string | null {
  return element === null || element === undefined ? null : (element.textContent ?? "").replace(/\s+/g, " ").trim();
}

// draftRowOf is the row of the draft of the id given, which must be drawn as a design's contract row.
function draftRowOf(root: ParentNode, id: string): HTMLElement {
  const found = root.querySelector<HTMLElement>(`button.tr.design-contract[data-contract="${id}"]`);
  assert.ok(found, `${id}'s draft row is drawn`);
  return found;
}

// rowIds are the data-contract ids of the contract rows in the card, in the order drawn.
function rowIds(root: ParentNode): (string | undefined)[] {
  return [...root.querySelectorAll<HTMLElement>("button.design-contract")].map((row) => row.dataset.contract);
}

test("DraftRowWeb: a draft's row follows the proposed contracts, and the drafts follow in the order the design holds them", () =>
  withCard({ design: proposedWithDrafts, contracts: listed, gets: proposedGets(), onOpenContract: () => undefined }, (container) => {
    assert.deepEqual(rowIds(container), [feed, office, pilots, history, portNames, quietHours]);
  }));

test("DraftRowWeb: a draft's row is being drafted in the live tone, with a dashed mark, no start-order position and, ordered after nothing, no after-edges", () =>
  withCard({ design: proposedWithDrafts, contracts: listed, gets: proposedGets(), onOpenContract: () => undefined }, (container) => {
    const row = draftRowOf(container, portNames);
    assert.equal(textOf(row.querySelector(".pill")), "being drafted");
    assert.equal(row.querySelector(".pill")?.getAttribute("data-tone"), "live");
    assert.ok(row.querySelector(".cmark2.draft") !== null, "the draft's mark is not drawn dashed");
    assert.equal(textOf(row.querySelector(".wide")), "", "a draft's starts cell holds a start-order position");
    assertNone(row.querySelector(".afters"), "a draft's row holds after-edges");
    assertNone(container.querySelector(`svg.omap g.node[data-contract="${portNames}"]`), "a draft is drawn as a node of the order map");
    assert.equal(
      container.querySelectorAll("svg.omap g.node").length,
      4,
      "the order map does not hold exactly the four proposed contracts",
    );
  }));

test("DraftRowWeb: a draft ordered after a contract and a draft draws a chip for each in its starts cell, with the edge's reason as its tip", () => {
  const [ports, quiet] = draftsOf();
  quiet.after = [feed, portNames];
  quiet.startsAfter = [
    create(DesignStartAfterSchema, { after: feed, reason: "it holds the feed's changes overnight" }),
    create(DesignStartAfterSchema, { after: portNames }),
  ];
  return withCard(
    { design: designOf(acceptedAll(["released", "built", "built", "held"]), [ports, quiet]), onOpenContract: () => undefined },
    (container) => {
      const row = draftRowOf(container, quietHours);
      assert.equal(textOf(row.querySelector(".afters .ink-3")), "after");
      const chips = [...row.querySelectorAll<HTMLElement>(".afters .chip.after")];
      assert.deepEqual(chips.map(textOf), ["change-feed", "port-names"]);
      assert.equal(chips[0].title, "it holds the feed's changes overnight");
      assert.ok(chips[0].classList.contains("ok"), "a chip of a released contract is not met");
      assert.ok(!chips[1].classList.contains("ok") && !chips[1].classList.contains("attention"), "a chip of a draft is met or broken");
      assertNone(draftRowOf(container, portNames).querySelector(".afters"), "a draft ordered after nothing holds after-edges");
    },
  );
});

test("DraftRowWeb: a held contract that starts after a draft waits for it by name, and its chip is neither met nor broken", () => {
  const design = designOf(acceptedAll(["released", "released", "released", "held"]), draftsOf());
  const held = design.contracts.find((contract) => contract.id === history);
  assert.ok(held, "the fixture holds alert-history");
  held.after = [...held.after, portNames];
  return withCard({ design, onOpenContract: () => undefined }, (container) => {
    const row = draftRowOf(container, history);
    assert.equal(textOf(row.querySelector(".pill")), "waits for port-names");
    const chip = [...row.querySelectorAll<HTMLElement>(".afters .chip.after")].find((found) => textOf(found) === "port-names");
    assert.ok(chip, "the draft it starts after is not a chip");
    assert.ok(!chip.classList.contains("ok") && !chip.classList.contains("attention"), "a chip of a draft is met or broken");
  });
});

test("DraftRowWeb: a draft's foot reads being drafted since its time, formatted as the card's other times, and not proposed yet", () =>
  withCard({ design: designOf({}, draftsOf()), onOpenContract: () => undefined }, (container) => {
    assert.equal(
      textOf(draftRowOf(container, portNames).querySelector(".l3")),
      `being drafted since ${noticeClock(at("@13:33"))} · not proposed yet`,
    );
    assert.equal(
      textOf(draftRowOf(container, quietHours).querySelector(".l3")),
      `being drafted since ${noticeClock(at("@13:40"))} · not proposed yet`,
    );
  }));

test("DraftRowWeb: a draft's row names its short id and its title, and draws its level of care, or not yet rated", () =>
  withCard({ design: designOf({}, draftsOf()), onOpenContract: () => undefined }, (container) => {
    const rated = draftRowOf(container, portNames);
    assert.equal(textOf(rated.querySelector(".strong")), "port-names");
    assert.equal(textOf(rated.querySelector(".ans")), "Each port is named on an alert the way the harbour office spells it.");
    assert.equal(textOf(rated.querySelector(".cares .chip")), "limited");
    const unrated = draftRowOf(container, quietHours);
    assert.equal(textOf(unrated.querySelector(".strong")), "quiet-hours");
    assert.equal(textOf(unrated.querySelector(".cares")), "not yet rated");
  }));

test("DraftRowWeb: pressing a draft's row opens its contract, as pressing a proposed contract's row does", async () => {
  const opened: string[] = [];
  await withCard({ design: designOf({}, draftsOf()), onOpenContract: (id) => opened.push(id) }, async (container) => {
    await act(() => {
      draftRowOf(container, quietHours).click();
    });
    assert.deepEqual(opened, [quietHours]);
  });
});

test("DraftRowWeb: a design with drafts and no contract draws its drafts' rows alone, with no order map", () =>
  withCard({ design: designOf({}, draftsOf()), onOpenContract: () => undefined }, (container) => {
    assertNone(container.querySelector("svg.omap"), "an order map is drawn for drafts alone");
    assert.deepEqual(rowIds(container), [portNames, quietHours]);
  }));

test("DraftRowWeb: the contracts section is drawn for drafts alone, and its note counts them as being drafted", () =>
  withPage({ design: designOf({}, draftsOf()), get: recordOf(designOf({}, draftsOf())) }, (container) => {
    const section = container.querySelector<HTMLElement>('section[aria-label="Contracts"]');
    assert.ok(section, "the contracts section is not drawn for drafts alone");
    assert.equal(textOf(section.querySelector(":scope > .sec .n")), "2 being drafted");
    assert.deepEqual(rowIds(section), [portNames, quietHours]);
  }));

test("DraftRowWeb: the contracts note reads the proposed contracts' count, then the drafts as being drafted", () =>
  withPage({ design: proposedWithDrafts, get: recordOf(proposedWithDrafts), contractGets: proposedGets() }, (container) => {
    const section = container.querySelector<HTMLElement>('section[aria-label="Contracts"]');
    assert.equal(textOf(section?.querySelector(":scope > .sec .n")), "4 proposed · 0 accepted · 2 being drafted");
  }));
