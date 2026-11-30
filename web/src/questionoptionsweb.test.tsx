import assert from "node:assert/strict";
import { test } from "node:test";

import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { render } from "preact";
import { act } from "preact/test-utils";

import { at } from "./fixtures/clock";
import {
  DesignQuestionSchema,
  DesignRowRefSchema,
  RecordMakerSchema,
  type DesignQuestion,
  type RecordMaker,
} from "./gen/orrery/v1/designs_pb";
import { QuestionThread } from "./questionthread";
import { assertNone, installTestDom, removeTestDom } from "./testdom";

type ThreadProps = Parameters<typeof QuestionThread>[0];

// choices are the options of the open question Q2 of the tide-table design, each with its description, the first
// recommended and the last given no description.
const choices = [
  { label: "Keep the pinned table", description: "Reads the table the pilot already has; nothing is downloaded." },
  { label: "Fetch the 2027 table", description: "Downloads the new table before the pilot reads it." },
  { label: "Read both, side by side", description: "" },
];

// question is the open question Q2 of an invented tide-table contract, asked with its choices and the planner's reason for
// its recommendation.
function question(init: MessageInitShape<typeof DesignQuestionSchema> = {}): DesignQuestion {
  return create(DesignQuestionSchema, {
    id: 2n,
    contract: "tidepool/pilot-tide-table",
    text: "Which tide table should the pilot read?",
    options: choices.map((choice) => choice.label),
    choices,
    recommendation: "Keep the pinned table",
    reason: "The 2027 table moves Lisbon's rules, and nothing schedules past March.",
    asked: at("@09:10"),
    ...init,
  });
}

// settled is question Q2 answered by a maker, at 09:40, with the words the pilot's session gave.
function settled(maker: RecordMaker, init: MessageInitShape<typeof DesignQuestionSchema> = {}): DesignQuestion {
  return question({ answer: "Keep the pinned table", accepted: false, answered: at("@09:40"), maker, ...init });
}

// baseProps is an open question Q2 in its design, with no thread and an onAnswer that resolves.
function baseProps(init: Partial<ThreadProps>): ThreadProps {
  return {
    question: question(),
    lines: [],
    place: "design",
    onAnswer: async () => {},
    ...init,
  };
}

// withThread renders a QuestionThread into a fresh container, runs check on it, and removes it.
async function withThread(init: Partial<ThreadProps>, check: (container: HTMLElement) => Promise<void>): Promise<void> {
  const window = installTestDom();
  const container = document.createElement("div");
  document.body.append(container);
  try {
    await act(() => {
      render(<QuestionThread {...baseProps(init)} />, container);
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

// block returns the question's section, which is labelled with its id.
function block(root: ParentNode): HTMLElement {
  const found = root.querySelector<HTMLElement>('[aria-label="question Q2"]');
  assert.ok(found, "the question's block is drawn");
  return found;
}

// textOf is an element's text with its runs of space made one, or null for no element.
function textOf(element: Element | null | undefined): string | null {
  return element === null || element === undefined ? null : (element.textContent ?? "").replace(/\s+/g, " ").trim();
}

// optionRows are the option rows of the question, in order.
function optionRows(root: ParentNode): HTMLButtonElement[] {
  return [...root.querySelectorAll<HTMLButtonElement>(".opts > button.opt")];
}

// descriptionsOf are the texts of the lines under a row's label, its description and its Why, in order.
function descriptionsOf(row: HTMLElement): (string | null)[] {
  return [...row.querySelectorAll(".ds")].map((line) => textOf(line));
}

// settledWhy is the settled line's how, the line under the answer that says where and by whom it was given.
function settledWhy(root: ParentNode): string | null {
  return textOf(block(root).querySelector(".why"));
}

test("QuestionOptionsWeb: an open question's choices draw as rows, each with its key cap, its label and its description under the label", () =>
  withThread({}, async (container) => {
    const rows = optionRows(block(container));
    assert.deepEqual(
      rows.map((row) => textOf(row.querySelector(".nm"))),
      ["Keep the pinned table", "Fetch the 2027 table", "Read both, side by side"],
      "the choices are not each drawn as a row, by their labels",
    );
    assert.deepEqual(
      rows.map((row) => textOf(row.querySelector("kbd.attn"))),
      ["a", "b", "c"],
      "a choice does not lead with its key cap",
    );
    assert.deepEqual(
      rows.map((row) => textOf(row.querySelector(".ds"))),
      [choices[0].description, choices[1].description, null],
      "a choice's description is not drawn under its label, or is drawn for one that has none",
    );
  }));

test('QuestionOptionsWeb: the recommended choice shows "Why:" under its description, no other row draws one, and none is drawn with no reason', async () => {
  await withThread({}, async (container) => {
    const rows = optionRows(block(container));
    assert.deepEqual(
      rows.map((row) => descriptionsOf(row)),
      [
        [choices[0].description, "Why: The 2027 table moves Lisbon's rules, and nothing schedules past March."],
        [choices[1].description],
        [],
      ],
      "the recommended choice does not show its reason as Why under its description, or another row shows one",
    );
  });
  await withThread({ question: question({ reason: "" }) }, async (container) => {
    const rows = optionRows(block(container));
    assert.deepEqual(
      rows.map((row) => descriptionsOf(row)),
      [[choices[0].description], [choices[1].description], []],
      "a recommendation with no reason does not keep its descriptions, or draws a Why with no reason to give",
    );
  });
});

test("QuestionOptionsWeb: bare options are still drawn as labels with no description, and the recommended one keeps its Why", () =>
  withThread(
    {
      question: question({
        options: ["Keep the pinned table", "Fetch the 2027 table"],
        choices: [],
      }),
    },
    async (container) => {
      const rows = optionRows(block(container));
      assert.deepEqual(
        rows.map((row) => textOf(row.querySelector(".nm"))),
        ["Keep the pinned table", "Fetch the 2027 table"],
        "the bare options are not each drawn as a row, by their labels",
      );
      assert.deepEqual(
        rows.map((row) => descriptionsOf(row)),
        [["Why: The 2027 table moves Lisbon's rules, and nothing schedules past March."], []],
        "a bare option draws a description, or the recommended one loses its Why",
      );
    },
  ));

test('QuestionOptionsWeb: a question concerning R1 and R2 draws a head chip reading "concerns R1" and one reading "concerns R2", and one concerning none draws none', async () => {
  const concerns = [
    create(DesignRowRefSchema, { contract: "tidepool/pilot-tide-table", row: "R1" }),
    create(DesignRowRefSchema, { contract: "tidepool/pilot-tide-table", row: "R2" }),
  ];
  await withThread({ question: question({ concerns }) }, async (container) => {
    const chips = [...block(container).querySelectorAll(".head .chip")].map((chip) => textOf(chip));
    assert.deepEqual(chips, ["concerns R1", "concerns R2"], "the head does not draw a chip for each concerned row");
  });
  await withThread({ question: question({ concerns: [] }) }, async (container) => {
    assertNone(block(container).querySelector(".head .chip"), "a chip is drawn for a question that concerns no row");
  });
});

test("QuestionOptionsWeb: an answer given in the design reads from your answer in the design", () =>
  withThread(
    {
      question: settled(create(RecordMakerSchema, { kind: "owner_serve" }), { place: "design" }),
    },
    async (container) => {
      assert.equal(settledWhy(container), "from your answer in the design: “Keep the pinned table”");
    },
  ));

test("QuestionOptionsWeb: an answer given on the contract reads from your answer on the contract", () =>
  withThread(
    {
      question: settled(create(RecordMakerSchema, { kind: "owner_serve" }), {
        answer: "Fetch the 2027 table",
        place: "contract",
      }),
    },
    async (container) => {
      assert.equal(settledWhy(container), "from your answer on the contract: “Fetch the 2027 table”");
    },
  ));

test("QuestionOptionsWeb: an accept reads you accepted the recommendation, and says where it was given, in the design or on the contract", async () => {
  for (const [place, where] of [
    ["design", "in the design"],
    ["contract", "on the contract"],
  ] as const) {
    await withThread(
      { question: settled(create(RecordMakerSchema, { kind: "owner_serve" }), { accepted: true, place }) },
      async (container) => {
        assert.equal(settledWhy(container), `you accepted the recommendation, ${where}`, `an accept ${where} is not said so`);
      },
    );
  }
});

test("QuestionOptionsWeb: a reply given by phone with a place reads from your answer in the conversation, with its quote", () =>
  withThread(
    {
      question: settled(create(RecordMakerSchema, { kind: "owner_conversation", quote: "Keep it." }), { place: "phone" }),
    },
    async (container) => {
      assert.equal(settledWhy(container), "from your answer in the conversation: “Keep it.”");
    },
  ));

test("QuestionOptionsWeb: an answer with no place, from a maker other than the conversation, reads in the conversation", () =>
  withThread({ question: settled(create(RecordMakerSchema, { kind: "owner_serve" }), { place: "" }) }, async (container) => {
    assert.equal(settledWhy(container), "from your answer in the conversation: “Keep the pinned table”");
  }));
