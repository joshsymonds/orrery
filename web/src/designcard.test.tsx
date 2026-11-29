import assert from "node:assert/strict";
import { test } from "node:test";

import { create } from "@bufbuild/protobuf";
import { render } from "preact";
import { act } from "preact/test-utils";

import { DesignCard, type DesignCardProps } from "./designcard";
import { blockOf } from "./epics";
import { acceptedAll, contractGet, designOf, feed, history, listedContracts, office, pilots, proposedAll, proposedGets } from "./fixtures/design";
import { EpicSchema, EpicsGetResponseSchema } from "./gen/orrery/v1/epics_pb";
import { assertNone, installTestDom, removeTestDom } from "./testdom";
import type { EpicNode } from "./tree";

// listed are the four contracts as the list holds them, with their versions and levels of care.
const listed = listedContracts();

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

// textOf is an element's text with its runs of space made one, or null for no element.
function textOf(element: Element | null | undefined): string | null {
  return element === null || element === undefined ? null : (element.textContent ?? "").replace(/\s+/g, " ").trim();
}

// rowOf is the contract's row, which must be drawn.
function rowOf(root: ParentNode, id: string): HTMLElement {
  const found = root.querySelector<HTMLElement>(`button.tr.design-contract[data-contract="${id}"]`);
  assert.ok(found, `${id}'s row is drawn`);
  return found;
}

// epicNodeOf is the inbox tree's node of an epic of the id given, with one proven requirement.
function epicNodeOf(id: string): EpicNode {
  const epic = create(EpicSchema, { id, slug: id.slice(id.indexOf("/") + 1), outcome: "", live: true, phaseAt: 1000n });
  const detail = create(EpicsGetResponseSchema, { epic, requirements: [{ id: "R1", state: "proven" }, { id: "R2", state: "" }] });
  return { kind: "epic", key: `epic:${id}`, block: blockOf(epic, detail), listed: epic, contract: null };
}

test("DesignCard: the order map draws each contract as a node by when it can start, toned by its state, and a line to each that starts after it", () =>
  withCard({ design: designOf(proposedAll), contracts: listed, gets: proposedGets(), onOpenContract: () => undefined }, (container) => {
    const map = container.querySelector('svg.omap[aria-label="the order the contracts start in"]');
    assert.ok(map, "the order map is not drawn");
    const nodes = [...map.querySelectorAll<SVGGElement>("g.node")];
    assert.deepEqual(nodes.map((node) => node.getAttribute("data-contract")), [feed, office, pilots, history]);
    assert.deepEqual(nodes.map((node) => textOf(node.querySelector(".ns"))), ["proposed · nothing left", "proposed", "proposed", "proposed"]);
    assert.ok(nodes.every((node) => node.classList.contains("attention")), "a proposed node is not in attention");
    const x = (id: string) => Number(map.querySelector(`g.node[data-contract="${id}"] rect`)?.getAttribute("x"));
    assert.ok(x(feed) < x(office) && x(office) === x(pilots) && x(pilots) < x(history), "the nodes are not laid out by when each can start");
    assert.deepEqual(
      [...map.querySelectorAll("g.edge")].map((edge) => `${edge.getAttribute("data-from")}>${edge.getAttribute("data-to")}`),
      [`${feed}>${office}`, `${feed}>${pilots}`, `${office}>${history}`, `${pilots}>${history}`],
    );
  }));

test("DesignCard: a line from a released contract is met, and one from a contract that will not release is broken", () =>
  withCard(
    { design: designOf(acceptedAll(["released", "built", "ended_with_gaps", "held"])), onOpenContract: () => undefined },
    (container) => {
      const edge = (from: string, to: string) => container.querySelector(`g.edge[data-from="${from}"][data-to="${to}"]`);
      assert.ok(edge(feed, office)?.classList.contains("met"), "a released predecessor's line is not met");
      assert.ok(edge(pilots, history)?.classList.contains("broken"), "a predecessor that ended with gaps does not break its line");
      assert.ok(!edge(office, history)?.classList.contains("met") && !edge(office, history)?.classList.contains("broken"));
    },
  ));

test("DesignCard: a node opens its contract, and one contract draws no map", async () => {
  const opened: string[] = [];
  await withCard({ design: designOf(proposedAll), onOpenContract: (id) => opened.push(id) }, async (container) => {
    await act(() => {
      container.querySelector<SVGGElement>(`g.node[data-contract="${pilots}"]`)?.dispatchEvent(new Event("click", { bubbles: true }));
    });
    assert.deepEqual(opened, [pilots], "a node does not open its contract");
  });
  await withCard({ design: designOf({ [office]: { state: "proposed" } }), onOpenContract: () => undefined }, (container) => {
    assertNone(container.querySelector("svg.omap"), "one contract draws a map");
  });
});

test("DesignCard: the table's heads are contract, care and starts, and each row is the contract's mark, name and version, title and blocker", () =>
  withCard({ design: designOf(proposedAll), contracts: listed, gets: proposedGets(), onOpenContract: () => undefined }, (container) => {
    assert.deepEqual([...container.querySelectorAll(".tr.head > span")].map(textOf), ["", "contract", "care", "starts", ""]);
    const row = rowOf(container, office);
    assert.ok(row.querySelector(".cmark2.attention") !== null, "a proposed contract's mark is not in attention");
    assert.equal(textOf(row.querySelector(".rq .strong")), "office-alerts v1");
    assert.equal(textOf(row.querySelector(".rq .ans")), "The harbour office hears within a minute when a published tide table changes.");
    assert.equal(textOf(row.querySelector(".rq .l3.is-attention")), "1 decision · 1 added row · read “can’t be undone”");
    assert.equal(textOf(rowOf(container, pilots).querySelector(".rq .strong .id")), "v2");
    assertNone(rowOf(container, feed).querySelector(".l3"), "a contract with nothing left draws a blocker");
  }));

test("DesignCard: care is a chip, severe red and serious yellow, with the length meter when the contract runs long", async () => {
  await withCard({ design: designOf(proposedAll), contracts: listed, gets: proposedGets(), onOpenContract: () => undefined }, (container) => {
    assert.ok(rowOf(container, office).querySelector(".chip.care.bad") !== null, "severe care is not red");
    assert.ok(rowOf(container, feed).querySelector(".chip.care.live") !== null, "serious care is not yellow");
    const limited = rowOf(container, history).querySelector(".chip.care");
    assert.ok(limited !== null && !limited.classList.contains("bad") && !limited.classList.contains("live"), "limited care is toned");
    const meter = rowOf(container, office).querySelector(".lenmeter");
    assert.equal(textOf(meter?.querySelector(".value")), "52 lines · long");
    assert.ok(meter?.querySelector(".meter.level-warn") !== null, "a long contract's meter does not warn");
    assert.equal(
      meter?.getAttribute("title"),
      "52 lines of rows and prose above the checks. Long from 41, very long from 61; never refused.",
    );
    assertNone(rowOf(container, feed).querySelector(".lenmeter"), "a contract of ordinary length draws the meter");
  });
  await withCard({ design: designOf(proposedAll), gets: new Map([[office, contractGet(office, [], 70)]]), onOpenContract: () => undefined }, (container) => {
    assert.equal(textOf(rowOf(container, office).querySelector(".lenmeter .value")), "70 lines · very long");
    assert.equal(textOf(rowOf(container, feed).querySelector(".cares")), "not yet rated", "a contract with no listed care is rated");
  });
});

test("DesignCard: what a contract starts after is starts first, or after and a chip each, met with a check and broken in attention", () =>
  withCard({ design: designOf(acceptedAll(["released", "built", "ended_with_gaps", "held"])), onOpenContract: () => undefined }, (container) => {
    assert.equal(textOf(rowOf(container, feed).querySelector(".afters")), "starts first");
    assert.equal(textOf(rowOf(container, history).querySelector(".afters .ink-3")), "after");
    assert.deepEqual([...rowOf(container, history).querySelectorAll(".afters .chip.after")].map(textOf), ["office-alerts", "pilot-push"]);
    assert.ok(rowOf(container, office).querySelector(".chip.after.ok") !== null, "a met chip is not ok");
    assert.ok(rowOf(container, history).querySelector(".chip.after.attention") !== null, "a broken chip is not in attention");
  }));

test("DesignCard: the state is a toned pill, and a set-aside contract's row is quieter", () =>
  withCard(
    {
      design: designOf({ [feed]: { state: "accepted", phase: "built" }, [office]: { state: "accepted", phase: "held" }, [pilots]: { state: "set_aside" }, [history]: { state: "proposed" } }),
      gets: proposedGets(),
      onOpenContract: () => undefined,
    },
    (container) => {
      const pill = (id: string) => rowOf(container, id).querySelector(".end .pill");
      assert.deepEqual([feed, office, pilots, history].map((id) => [textOf(pill(id)), pill(id)?.getAttribute("data-tone")]), [
        ["building", "live"],
        ["waits for change-feed", ""],
        ["set aside", ""],
        ["proposed", "attention"],
      ]);
      assert.ok(rowOf(container, pilots).classList.contains("asided"), "a set-aside row is not quieter");
      assert.equal(textOf(rowOf(container, history).querySelector(".l3")), "starts after pilot-push, which is set aside");
    },
  ));

test("DesignCard: a row opens its contract", async () => {
  const opened: string[] = [];
  await withCard({ design: designOf(proposedAll), onOpenContract: (id) => opened.push(id) }, async (container) => {
    await act(() => {
      rowOf(container, history).click();
    });
    assert.deepEqual(opened, [history]);
  });
});

test("DesignCard: after acceptance a row heads its epic, led by the epic's rim, with the epic's row in a well that opens it through the tree", async () => {
  const design = designOf(acceptedAll(["released", "built", "built", "held"]));
  const selected: string[] = [];
  const nodes = new Map([[office, epicNodeOf(office)]]);
  await withCard(
    { design, onOpenContract: () => undefined, epicOf: (id) => nodes.get(id), onSelect: (key) => selected.push(key), now: 2000 },
    async (container) => {
      const row = rowOf(container, office);
      assert.ok(row.classList.contains("heads"), "an accepted contract's row does not head its epic");
      assert.ok(row.querySelector("svg.epicmark") !== null, "the row is not led by the epic's rim");
      const well = row.nextElementSibling;
      assert.ok(well?.classList.contains("under"), "the epic is not in the row's well");
      const epicRow = well?.querySelector<HTMLElement>('.kidwell .row.epic[data-key="epic:tidepool/office-alerts"]');
      assert.ok(epicRow, "the epic's row is not drawn in the well");
      await act(() => {
        epicRow.click();
      });
      assert.deepEqual(selected, ["epic:tidepool/office-alerts"], "the epic's row does not open through the tree");
      assert.ok(!rowOf(container, pilots).classList.contains("heads"), "a row whose epic the tree does not hold heads a well");
      assert.ok(rowOf(container, pilots).querySelector(".cmark2") !== null);
    },
  );
  const held: string[] = [];
  await withCard({ design, onOpenContract: () => undefined, epicOf: (id) => nodes.get(id), onOpenEpic: (id) => held.push(id) }, async (container) => {
    await act(() => {
      container.querySelector<HTMLElement>(".kidwell .row.epic")?.click();
    });
    assert.deepEqual(held, [office], "with no tree press the epic's row does not hold the epic");
  });
});
