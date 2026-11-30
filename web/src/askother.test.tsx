import assert from "node:assert/strict";
import { test } from "node:test";

import { create, type MessageInitShape } from "@bufbuild/protobuf";
import type { JSX } from "preact";
import { render } from "preact";
import { act } from "preact/test-utils";

import { Ask, type AskProps } from "./ask";
import { epicAsk } from "./askmodel";
import { EpicQuestionSchema, EpicSchema, type Epic, type EpicQuestion } from "./gen/orrery/v1/epics_pb";
import { assertNone, installTestDom, removeTestDom } from "./testdom";

// now is the instant every Ask in these tests is drawn at.
const now = 1_794_700_000;

const epic: Epic = create(EpicSchema, {
  id: "harbour-rota/rota-export",
  repository: "harbour-rota",
  path: "/home/owner/Code/harbour",
  slug: "rota-export",
  phaseAt: 1794700000n,
  parked: "tz-fixtures failed twice",
});

// question is an epic's question with two invented choices, which offers other only when its init says so.
function question(init: MessageInitShape<typeof EpicQuestionSchema> = {}): EpicQuestion {
  return create(EpicQuestionSchema, {
    id: "Q5",
    text: "Which index should the backfill add?",
    asked: 1794700000n,
    choices: [
      { id: "partial", does: "Add a partial index on open shifts only." },
      { id: "composite", does: "Add a composite index on keeper and shift." },
    ],
    ...init,
  });
}

function baseProps(init: Partial<AskProps>): AskProps {
  return {
    model: epicAsk(epic, question()),
    now,
    phase: "open",
    picked: null,
    note: "",
    keyCaps: true,
    narrow: false,
    numberKeys: false,
    ...init,
  };
}

// withTree renders a tree into a fresh container, runs check on it, and removes it.
async function withTree(tree: JSX.Element, check: (container: HTMLElement) => Promise<void>): Promise<void> {
  const window = installTestDom();
  const container = document.createElement("div");
  document.body.append(container);
  try {
    await act(() => {
      render(tree, container);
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

// optionNames returns the names of the options the Ask draws, in order, Something else included when it is drawn.
function optionNames(container: ParentNode): string[] {
  return Array.from(container.querySelectorAll(".ask .opts .opt .nm"), (name) => name.textContent ?? "");
}

test("OtherWhereRead: an epic question that offers other draws the Something else words choice after its choices", async () => {
  await withTree(<Ask {...baseProps({ model: epicAsk(epic, question({ offersOther: true })) })} />, async (container) => {
    assert.deepEqual(optionNames(container), ["partial", "composite", "Something else"]);
    assert.ok(container.querySelector(".ask .opts .opt[role='button']"), "Something else is not drawn as a role button");
  });
});

test("OtherWhereRead: an epic question that does not offer other draws no Something else words choice", async () => {
  await withTree(<Ask {...baseProps({ model: epicAsk(epic, question({ offersOther: false })) })} />, async (container) => {
    assert.deepEqual(optionNames(container), ["partial", "composite"]);
    assertNone(container.querySelector('textarea[aria-label="answer"]'), "a text box is drawn with no Something else");
  });
});

test("OtherWhereRead: a given pick of other on a question that does not offer other picks nothing", async () => {
  const pick = { choice: "other", text: "Use main" };
  await withTree(<Ask {...baseProps({ model: epicAsk(epic, question()), pick })} />, async (container) => {
    assert.deepEqual(optionNames(container), ["partial", "composite"]);
    assert.equal(container.querySelectorAll(".ask .opts .opt.picked").length, 0, "a pick of other was kept with no Something else");
  });
});

test("OtherWhereRead: a choice picked on a question that does not offer other still records its words", async () => {
  await withTree(<Ask {...baseProps({ model: epicAsk(epic, question()) })} />, async (container) => {
    const first = container.querySelector<HTMLElement>(".ask .opts > .opt");
    assert.ok(first, "the first choice is not drawn");
    await act(() => {
      first.click();
    });
    assert.equal(container.querySelector(".record code")?.textContent, "owner: Add a partial index on open shifts only.");
  });
});

test("OtherWhereRead: epicAsk carries offersOther from the question, and leaves it absent when the question does not offer other", () => {
  assert.equal(epicAsk(epic, question({ offersOther: true })).offersOther, true);
  assert.equal(epicAsk(epic, question({ offersOther: false })).offersOther, undefined);
});
