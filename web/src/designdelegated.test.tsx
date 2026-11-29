import assert from "node:assert/strict";
import { test } from "node:test";

import { create } from "@bufbuild/protobuf";
import { type VNode, render } from "preact";
import { act } from "preact/test-utils";

import { DecidedForYou, DelegatedBanner } from "./designdelegated";
import { at } from "./fixtures/clock";
import { allSettled, delegation, designOf, ledgerOf, office, proposedAll, questionsOf, recordOf } from "./fixtures/design";
import { DesignDecisionSchema, DesignDelegationSchema, type DesignsGetResponse } from "./gen/orrery/v1/designs_pb";
import { noticeClock } from "./noticewords";
import { assertNone, installTestDom, removeTestDom } from "./testdom";

// drawn renders node into a fresh container, runs check on it, and removes it.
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

// record is tide-alerts with Q3 carried by office-alerts and settled by the Director, its ledger, and the delegations given.
function record(delegations = [delegation]): DesignsGetResponse {
  return recordOf(designOf(proposedAll), {
    stage: {
      questions: questionsOf({ Q1: {}, Q3: { answer: "The next two days only", by: "director", reason: "The office plans two days out." } }),
      ledger: ledgerOf(allSettled),
    },
    delegations,
  });
}

test("DelegatedBanner: it heads the design on the engine's rail with his words, when, what the Director did, and the way to it", async () => {
  let shown = 0;
  await drawn(<DelegatedBanner record={record()} onDecided={() => (shown += 1)} />, async (container) => {
    const banner = container.querySelector(".brief.delegated");
    assert.equal(textOf(banner?.querySelector(".lbl")), "Decided for you by the Director");
    assert.equal(textOf(banner?.querySelector(".bymark")), `Delegated by you · ${noticeClock(at("@13:58"))}`);
    assert.equal(textOf(banner?.querySelector(".bymark-why")), `“${delegation.message}”`);
    assert.equal(
      textOf(banner?.querySelector(".delegated-did")),
      "Under it the Director settled one question, decided one finding, kept or struck one added row and accepted one contract.",
    );
    const go = banner?.querySelector<HTMLButtonElement>("button.delegated-go");
    assert.equal(textOf(go), "What it decided, with its reasons ›");
    await act(() => {
      go?.click();
    });
    assert.equal(shown, 1, "the link does not show what was decided");
  });
});

test("DelegatedBanner: with nothing decided yet it says so and offers no link, and a design with no delegation draws none", async () => {
  await drawn(<DelegatedBanner record={record([create(DesignDelegationSchema, { ...delegation, decisions: [] })])} onDecided={() => undefined} />, (container) => {
    assert.equal(textOf(container.querySelector(".delegated-did")), "Nothing is decided under it yet.");
    assertNone(container.querySelector("button.delegated-go"), "a link is drawn to nothing decided");
  });
  await drawn(<DelegatedBanner record={record([])} />, (container) => {
    assertNone(container.querySelector(".brief"), "a banner is drawn with no delegation");
  });
});

test("DelegatedBanner: on a contract it says what the Director did to that contract, and draws nothing on one it did not touch", async () => {
  await drawn(<DelegatedBanner record={record()} contract={office} />, (container) => {
    assert.equal(
      textOf(container.querySelector(".delegated-did")),
      `Under it the Director settled Q3 and accepted this contract at ${noticeClock(at("@15:08"))}.`,
    );
  });
  await drawn(<DelegatedBanner record={record()} contract="tidepool/change-feed" />, (container) => {
    assertNone(container.querySelector(".brief"), "a contract the delegation did not touch draws the banner");
  });
});

test("DecidedForYou: it counts the Director's decisions and lists them one table per kind, each what it touched, what it chose and why", () =>
  drawn(<DecidedForYou record={record()} onOpenContract={() => undefined} onGo={() => undefined} />, (container) => {
    const section = container.querySelector('section[aria-label="Decided for you"]');
    assert.equal(textOf(section?.querySelector(":scope > .sec .n")), "4");
    assert.equal(section?.querySelector(":scope > .sec")?.getAttribute("data-hue"), "engine");
    const kinds = [...(section?.querySelectorAll<HTMLElement>(".decided-kind") ?? [])];
    assert.deepEqual(kinds.map((kind) => kind.getAttribute("aria-label")), [
      "Questions it settled",
      "Findings it decided",
      "Added rows it kept or struck",
      "Contracts it accepted or set aside",
    ]);
    const row = (index: number) => kinds[index]?.querySelector(".tr.decidedrow");
    assert.equal(textOf(row(0)?.querySelector(".idc")), "Q3");
    assert.equal(textOf(row(0)?.querySelector(".strong")), "Alert on every change, or only on changes to the next two days’ tables?");
    assert.equal(textOf(row(0)?.querySelector(".ink-3")), "· office-alerts");
    assert.equal(textOf(row(0)?.querySelector("b.is-engine")), "The next two days only");
    assert.equal(textOf(row(0)?.querySelector(".why")), "The office plans two days out.");
    assert.equal(textOf(row(1)?.querySelector("b.is-engine")), "Adopted");
    assert.equal(textOf(row(2)?.querySelector("b.is-engine")), "Kept");
    assert.equal(textOf(row(3)?.querySelector(".strong")), "office-alerts");
    assert.equal(textOf(row(3)?.querySelector("b.is-engine")), `Accepted ${noticeClock(at("@15:08"))}`);
  }));

test("DecidedForYou: a row goes to the row it touched, a contract opens, and an added row whose contract is not known is no link", async () => {
  const went: string[] = [];
  const opened: string[] = [];
  await drawn(<DecidedForYou record={record()} onOpenContract={(id) => opened.push(id)} onGo={(anchor) => went.push(anchor)} />, async (container) => {
    const rows = [...container.querySelectorAll<HTMLElement>(".tr.decidedrow")];
    assert.deepEqual(rows.map((row) => row.tagName), ["BUTTON", "BUTTON", "DIV", "BUTTON"], "an added row with no known contract is a link");
    await act(() => {
      rows[0]?.click();
      rows[1]?.click();
      rows[3]?.click();
    });
    assert.deepEqual(went, ["Q3", "S4"]);
    assert.deepEqual(opened, [office]);
  });
});

test("DecidedForYou: an approach it chose and closure it skipped have tables of their own, and no decision draws nothing", async () => {
  const more = create(DesignDelegationSchema, {
    ...delegation,
    decisions: [
      create(DesignDecisionSchema, { kind: "choice", ref: "1", text: "the sender", reason: "It replays a missed change." }),
      create(DesignDecisionSchema, { kind: "closure_skip", text: "nothing was left open", reason: "" }),
    ],
  });
  await drawn(<DecidedForYou record={record([more])} onOpenContract={() => undefined} onGo={() => undefined} />, (container) => {
    assert.deepEqual([...container.querySelectorAll(".decided-kind")].map((kind) => kind.getAttribute("aria-label")), [
      "Approaches it chose",
      "Passes it skipped",
    ]);
    assert.equal(textOf(container.querySelectorAll(".tr.decidedrow")[1]?.querySelector(".why")), "nothing was left open");
  });
  await drawn(<DecidedForYou record={record([])} onOpenContract={() => undefined} onGo={() => undefined} />, (container) => {
    assertNone(container.querySelector("section"), "Decided for you is drawn with no decision");
  });
});
