import assert from "node:assert/strict";
import { test, type TestContext } from "node:test";

import { create } from "@bufbuild/protobuf";
import { createClient, createRouterTransport } from "@connectrpc/connect";
import { render } from "preact";
import { act } from "preact/test-utils";

import { type ContractBandProps, ContractBand } from "./contractband";
import type { MarkDetail } from "./epicrow";
import {
  acceptedIn,
  feedId,
  historyId,
  leftItem,
  officeGet,
  officeId,
  pilotsId,
  tideDesign,
} from "./fixtures/contractdesign";
import { Contracts, type ContractsGetResponse } from "./gen/orrery/v1/contracts_pb";
import { EpicRequirementSchema } from "./gen/orrery/v1/epics_pb";
import { assertNone, installTestDom, removeTestDom } from "./testdom";
import { turn, until } from "./testwait";

// Each test's name carries the token ContractBand: the band under a held contract's head, its design's pin and a chip
// for each of the design's contracts (round 8, contract.js contractBand).

// Rig is the band drawn over a fake Contracts service: its DOM, the ids each Get asked for in order, and settle.
interface Rig {
  container: HTMLElement;
  asked: string[];
  settle: (check: () => boolean, what: string) => Promise<void>;
  rerender: (next: Partial<ContractBandProps>) => Promise<void>;
}

// withBand draws the band with props over a service that answers each Get from gets, and fails a Get it holds none for.
async function withBand(
  t: TestContext,
  props: Omit<ContractBandProps, "clients">,
  gets: Record<string, ContractsGetResponse>,
  check: (rig: Rig) => Promise<void>,
): Promise<void> {
  const window = installTestDom();
  const container = document.createElement("div");
  document.body.append(container);
  const asked: string[] = [];
  const transport = createRouterTransport(({ service }) => {
    service(Contracts, {
      get: (request) => {
        asked.push(request.id);
        const answer = gets[request.id];
        if (answer === undefined) {
          throw new Error(`no contract ${request.id}`);
        }
        return answer;
      },
    });
  });
  const full: ContractBandProps = { ...props, clients: { contracts: createClient(Contracts, transport) } };
  try {
    await act(() => {
      render(<ContractBand {...full} />, container);
    });
    await check({
      container,
      asked,
      settle: (done, what) => until(t.signal, done, what, { step: () => act(turn) }),
      rerender: (next) =>
        act(() => {
          render(<ContractBand {...full} {...next} />, container);
        }),
    });
  } finally {
    await act(() => {
      render(null, container);
    });
    container.remove();
    await removeTestDom(window);
  }
}

// chips is each chip's name and state words, in the strip's order.
function chips(root: ParentNode): string[] {
  return Array.from(root.querySelectorAll(".tchip")).map(
    (chip) => `${chip.querySelector(".nm")?.textContent ?? ""} · ${chip.querySelector(".st")?.textContent ?? ""}`,
  );
}

// chip is the chip of the contract id.
function chip(root: ParentNode, id: string): HTMLButtonElement {
  const found = root.querySelector<HTMLButtonElement>(`.tchip[data-contract="${id}"]`);
  assert.ok(found !== null, `no chip for ${id}`);
  return found;
}

const noop = () => undefined;

// proposedGet is a proposed contract's Get with left as what it leaves, or nothing.
function proposedGet(left = officeGet().left): ContractsGetResponse {
  return officeGet({ left });
}

test("ContractBand: the pin names the design, where its contracts stand and what waits on the owner, and opens the design", async (t) => {
  let opened = 0;
  await withBand(
    t,
    { design: tideDesign(), current: officeId, onOpenDesign: () => (opened += 1), onOpenContract: noop },
    {},
    async (rig) => {
      const pin = rig.container.querySelector<HTMLButtonElement>(".epic-pin");
      assert.ok(pin !== null);
      assert.equal(pin.querySelector(".slug")?.textContent, "tide-alerts");
      assert.equal(pin.querySelector(".words")?.textContent, "proposed · 0 of 4 accepted");
      assert.equal(pin.querySelector(".blocker")?.textContent, "each contract has something for you");
      assert.equal(pin.querySelector(".end")?.textContent, "open the design");
      await act(() => pin.click());
      assert.equal(opened, 1);
    },
  );
});

test("ContractBand: one chip a contract in start order, the held one marked, and a press on another opens it", async (t) => {
  const pressed: string[] = [];
  const design = tideDesign();
  // The design lists its contracts out of order; the strip draws them by position.
  design.contracts.reverse();
  await withBand(
    t,
    { design, current: officeId, onOpenDesign: noop, onOpenContract: (id) => pressed.push(id) },
    {},
    async (rig) => {
      assert.deepEqual(
        Array.from(rig.container.querySelectorAll(".tchip .nm")).map((name) => name.textContent),
        ["change-feed", "office-alerts", "pilot-push", "alert-history"],
      );
      assert.equal(chip(rig.container, officeId).getAttribute("aria-current"), "page");
      assert.equal(chip(rig.container, feedId).getAttribute("aria-current"), null);
      await act(() => chip(rig.container, officeId).click());
      await act(() => chip(rig.container, pilotsId).click());
      assert.deepEqual(pressed, [pilotsId], "the held contract's chip opens nothing");
    },
  );
});

test("ContractBand: each proposed contract is read, so its chip says whether it is ready, being revised or refused", async (t) => {
  const gets = {
    [feedId]: proposedGet([]),
    [officeId]: proposedGet(),
    [pilotsId]: officeGet({ working: { version: 2n, contract: undefined }, left: [leftItem("revising", pilotsId)] }),
    [historyId]: officeGet({ refusals: [{ seq: 1n, version: 2n, field: "R2", text: "it names no evidence" }] }),
  };
  await withBand(t, { design: tideDesign(), current: officeId, onOpenDesign: noop, onOpenContract: noop }, gets, async (rig) => {
    await rig.settle(() => rig.asked.length === 4 && chips(rig.container)[0].endsWith("nothing left"), "the reads to land");
    assert.deepEqual(chips(rig.container), [
      "change-feed · proposed · nothing left",
      "office-alerts · proposed",
      "pilot-push · being revised",
      "alert-history · refused by the checks",
    ]);
    assert.equal(chip(rig.container, feedId).querySelector(".st")?.getAttribute("data-tone"), "attention");
    assert.equal(chip(rig.container, pilotsId).querySelector(".st")?.getAttribute("data-tone"), "live");
    assert.equal(chip(rig.container, historyId).querySelector(".st")?.getAttribute("data-tone"), "bad");
    // Two contracts wait on the owner, neither revised nor refused.
    assert.equal(rig.container.querySelector(".epic-pin .blocker")?.textContent, "2 contracts wait for you");
  });
});

test("ContractBand: after acceptance a chip leads with its epic's rim and says where its epic stands", async (t) => {
  const design = tideDesign({
    feed: acceptedIn("released", feedId),
    office: acceptedIn("built", officeId),
    pilots: acceptedIn("reviewing", pilotsId),
    history: acceptedIn("held", historyId),
  });
  const marks: Record<string, MarkDetail> = {
    [officeId]: {
      requirements: ["proven", "in_flight", "in_flight", "not_reached"].map((state, index) =>
        create(EpicRequirementSchema, { id: `R${index + 1}`, state }),
      ),
      centre: "running",
    },
  };
  await withBand(
    t,
    { design, current: officeId, epicMarkOf: (id) => marks[id], onOpenDesign: noop, onOpenContract: noop },
    {},
    async (rig) => {
      assert.deepEqual(chips(rig.container), [
        "change-feed · released",
        "office-alerts · building",
        "pilot-push · building",
        "alert-history · waits for two",
      ]);
      assert.equal(rig.asked.length, 0, "no accepted contract is read");
      const rim = chip(rig.container, officeId).querySelector(".epicmark");
      assert.ok(rim !== null, "the chip leads with its epic's rim");
      assert.equal(rim.querySelectorAll("circle.rim").length, 4, "the rim has a segment a requirement");
      assert.ok(chip(rig.container, feedId).querySelector(".epicmark") !== null, "an epic with no detail draws its planned ring");
      assert.equal(rig.container.querySelector(".epic-pin .words")?.textContent, "1 released · 2 building · 1 waits");
      assertNone(rig.container.querySelector(".epic-pin .blocker"), "nothing waits on the owner");
    },
  );
});

test("ContractBand: a held epic waits for the one contract it starts after, and cannot start once that will not ship", async (t) => {
  const waiting = tideDesign({ feed: acceptedIn("built", feedId), office: acceptedIn("held", officeId) });
  await withBand(t, { design: waiting, current: officeId, onOpenDesign: noop, onOpenContract: noop }, {}, async (rig) => {
    assert.equal(chip(rig.container, officeId).querySelector(".st")?.textContent, "waits for change-feed");
    await rig.rerender({ design: tideDesign({ feed: { state: "set_aside" }, office: acceptedIn("held", officeId) }) });
    assert.equal(chip(rig.container, officeId).querySelector(".st")?.textContent, "cannot start");
    assert.equal(chip(rig.container, feedId).querySelector(".st")?.textContent, "set aside");
  });
});

test("ContractBand: the band reads its proposed contracts again when its stamp changes", async (t) => {
  const gets = { [feedId]: proposedGet(), [officeId]: proposedGet(), [pilotsId]: proposedGet(), [historyId]: proposedGet() };
  await withBand(
    t,
    { design: tideDesign(), current: officeId, stamp: "a", onOpenDesign: noop, onOpenContract: noop },
    gets,
    async (rig) => {
      await rig.settle(() => rig.asked.length === 4, "the first reads");
      gets[feedId] = proposedGet([]);
      await rig.rerender({ stamp: "b" });
      await rig.settle(() => chips(rig.container)[0] === "change-feed · proposed · nothing left", "the second reads");
      assert.equal(rig.asked.length, 8);
    },
  );
});
