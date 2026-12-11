import assert from "node:assert/strict";
import { type TestContext, test } from "node:test";

import { Code, ConnectError, createClient } from "@connectrpc/connect";
import { render } from "preact";
import { act } from "preact/test-utils";

import { blueprintRecordOf, planetBeforeOffer } from "../../fixtures/magnum";
import { createFixtureTransport } from "../../fixtures/transport";
import type { BlueprintGoal } from "../../gen/orrery/v1/blueprint_pb";
import { Blueprints, OfferChoice } from "../../gen/orrery/v1/blueprints_pb";
import { installTestDom, removeTestDom } from "../../testdom";
import { turn, until } from "../../testwait";
import type { OfferClient } from "./blocked";
import type { SheetHeadClient } from "./head";
import { DesignSheets } from "./sheets";

// Each test's name carries the token MagnumSheetBlocked. The design is Common Frame's planet, as it stands while its goal has nothing
// to show it is done: its record from the fixtures, with the pin the goal's offer adds not yet on its sheet. The owner's calls on the
// goal go through the fixture transport, which answers each from the fixtures and records nothing of its own; the test records each
// call it makes. A test waits only for what the page draws, through until and a turn of act, and never on a timer.

// OfferCall is one call on a goal the page made, as the test heard it: the design, choice and offer number the request named.
interface OfferCall {
  design?: string;
  choice?: OfferChoice;
  offer?: number;
}

// Rig is the design's sheets drawn over the fixture transport: the container they are drawn in, the Offer calls made so far, and a
// wait for a condition on the page.
interface Rig {
  container: HTMLElement;
  calls: OfferCall[];
  settle: (check: () => boolean, what: string) => Promise<void>;
}

// withSheets draws the planet's sheets over the fixture transport, runs check on them, and removes them. The viewer last looked at the
// planet's ask sheet with the two pins it then had, so a pin the owner's offer adds makes that sheet new. refuse makes each Offer call
// fail as the engine refusing it.
async function withSheets(
  t: TestContext,
  options: { refuse?: boolean },
  check: (rig: Rig) => Promise<void>,
): Promise<void> {
  const client = createClient(Blueprints, createFixtureTransport().transport);
  const calls: OfferCall[] = [];
  const blueprints: SheetHeadClient & OfferClient = {
    picture: (request, callOptions) => client.picture(request, callOptions),
    offer: (request, callOptions) => {
      calls.push({ design: request.design, choice: request.choice, offer: request.offer });
      if (options.refuse === true) {
        return Promise.reject(new ConnectError("the engine did not take the answer", Code.Unavailable));
      }
      return client.offer(request, callOptions);
    },
  };
  const window = installTestDom();
  const container = document.createElement("div");
  document.body.append(container);
  try {
    await act(() => {
      render(
        <DesignSheets
          record={planetBeforeOffer()}
          looked={{ ask: { revision: 1, pins: 2 } }}
          roomWidth={640}
          blueprints={blueprints}
        />,
        container,
      );
    });
    await check({ container, calls, settle: (done, what) => until(t.signal, done, what, { step: () => act(turn) }) });
  } finally {
    await act(() => {
      render(null, container);
    });
    container.remove();
    await removeTestDom(window);
  }
}

// lonelyGoal is the goal of the planet's sheet with nothing to show it, as the fixture's record holds it.
function lonelyGoal(): BlueprintGoal {
  const goal = blueprintRecordOf("cf-planet").sheets.find((sheet) => sheet.id === "lonely")?.goal;
  if (goal === undefined) {
    throw new Error("the planet's record holds no goal with nothing to show it");
  }
  return goal;
}

// textOf is the words an element draws, or none.
function textOf(element: Element): string {
  return (element.textContent ?? "").trim();
}

// requireElement is the first element matching selector, for an element the page must draw.
function requireElement(container: ParentNode, selector: string): HTMLElement {
  const element = container.querySelector<HTMLElement>(selector);
  if (element === null) {
    throw new Error(`no element ${selector} on the page`);
  }
  return element;
}

// drawn reports whether the page draws an element that selector matches.
function drawn(container: ParentNode, selector: string): boolean {
  return container.querySelector(selector) !== null;
}

// buttonNamed is the button whose words are label, or undefined when the page draws none.
function buttonNamed(container: HTMLElement, label: string): HTMLButtonElement | undefined {
  return [...container.querySelectorAll("button")].find((button) => textOf(button) === label);
}

// press clicks an element inside act, so the renders it causes are applied before the next line.
async function press(element: HTMLElement): Promise<void> {
  await act(() => {
    element.click();
  });
}

test("MagnumSheetBlocked: a goal with nothing to show it is a dashed grey sheet that says NOTHING SHOWS THIS IS DONE, with his goal, the question and each offer", async (t) => {
  const goal = lonelyGoal();
  await withSheets(t, {}, async ({ container }) => {
    await press(requireElement(container, '[data-tab="lonely"]'));
    const sheet = requireElement(container, "[data-blocked]");
    assert.equal(sheet.classList.contains("bp-blocked"), true, "the goal is drawn as a sheet, with the dashed grey edge");
    assert.equal(textOf(requireElement(sheet, ".bp-blocked-tag")), "NOTHING SHOWS THIS IS DONE");
    assert.equal(textOf(requireElement(sheet, ".bp-blocked-goal")), goal.words, "the goal in his words");
    assert.equal(textOf(requireElement(sheet, ".bp-blocked-question")), goal.question, "the conversation's question");
    for (const offer of goal.offers) {
      assert.equal(textOf(requireElement(sheet, `[data-offer="${offer.number}"]`)), offer.words, "each offer's words");
      assert.equal(textOf(requireElement(sheet, `[data-offer="${offer.number}"] ~ em`)), offer.where, "where the offer lands");
    }
    assert.equal(textOf(requireElement(sheet, "[data-leave-out]")), "Leave this goal out");
  });
});

test("MagnumSheetBlocked: an offer's press calls Blueprints.Offer with accept and its number, and the answer draws the record it returned: the goal's sheet gone, the sheet it gained a pin on new, no Undo", async (t) => {
  await withSheets(t, {}, async ({ container, calls, settle }) => {
    await press(requireElement(container, '[data-tab="lonely"]'));
    await press(requireElement(container, '[data-offer="1"]'));
    await settle(() => !drawn(container, '[data-tab="lonely"]'), "the answer takes the goal's sheet away");
    assert.deepEqual(calls, [{ design: "cf-planet", choice: OfferChoice.ACCEPT, offer: 1 }], "one call, accepting the offer's number");
    const ask = requireElement(container, '[data-tab="ask"]');
    assert.equal(ask.dataset.new, "true", "the sheet that gained the pin is new");
    assert.equal(textOf(requireElement(ask, ".sheets-new")), "new");
    assert.equal(drawn(container, '.sheet-head[data-sheet="ask"]'), true, "the sheet it gained the pin on is the one drawn");
    assert.equal(textOf(requireElement(container, ".sheets-toast")), "Added to “Asking Bosun about it”.");
    assert.equal(buttonNamed(container, "Undo"), undefined, "the answer leaves no Undo");
  });
});

test("MagnumSheetBlocked: Leave this goal out calls Blueprints.Offer with leave goal out, takes the goal's sheet away with no pin added, and leaves no Undo", async (t) => {
  await withSheets(t, {}, async ({ container, calls, settle }) => {
    await press(requireElement(container, '[data-tab="lonely"]'));
    await press(requireElement(container, "[data-leave-out]"));
    await settle(() => !drawn(container, '[data-tab="lonely"]'), "the answer takes the goal's sheet away");
    assert.deepEqual(calls, [{ design: "cf-planet", choice: OfferChoice.LEAVE_GOAL_OUT, offer: 0 }], "one call, leaving the goal out");
    assert.equal(requireElement(container, '[data-tab="ask"]').dataset.new, "false", "no sheet gained a pin");
    assert.equal(textOf(requireElement(container, ".sheets-toast")), "Goal dropped.");
    assert.equal(buttonNamed(container, "Undo"), undefined, "the answer leaves no Undo");
  });
});

test("MagnumSheetBlocked: an answer the engine refuses says why, and the goal stays as it was", async (t) => {
  await withSheets(t, { refuse: true }, async ({ container, calls, settle }) => {
    await press(requireElement(container, '[data-tab="lonely"]'));
    await press(requireElement(container, '[data-offer="1"]'));
    await settle(() => drawn(container, ".bp-blocked-refused"), "the refusal is drawn");
    assert.equal(calls.length, 1, "the offer was asked once");
    assert.equal(
      textOf(requireElement(container, ".bp-blocked-refused")),
      "The answer could not be given: the engine did not take the answer",
    );
    assert.equal(drawn(container, '[data-tab="lonely"]'), true, "the goal's sheet stays");
    assert.equal((requireElement(container, '[data-offer="1"]') as HTMLButtonElement).disabled, false, "the offer can be pressed again");
    assert.equal(drawn(container, ".sheets-toast"), false, "nothing was answered, so the shell says nothing");
  });
});
