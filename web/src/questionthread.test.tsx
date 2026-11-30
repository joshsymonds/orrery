import assert from "node:assert/strict";
import { test } from "node:test";

import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { render } from "preact";
import { act } from "preact/test-utils";

import { at } from "./fixtures/clock";
import {
  DesignLogLineSchema,
  DesignQuestionSchema,
  RecordMakerSchema,
  type DesignLogLine,
  type DesignQuestion,
  type RecordMaker,
} from "./gen/orrery/v1/designs_pb";
import { noticeClock } from "./noticewords";
import { QuestionThread, type QuestionAnswer } from "./questionthread";
import { assertNone, installTestDom, removeTestDom } from "./testdom";
import { turn } from "./testwait";

type ThreadProps = Parameters<typeof QuestionThread>[0];

// question is the open question Q3 of an epic's contract, with three options, the first recommended.
function question(init: MessageInitShape<typeof DesignQuestionSchema> = {}): DesignQuestion {
  return create(DesignQuestionSchema, {
    id: 3n,
    contract: "rota/rota-export",
    text: "Which index should the backfill add?",
    options: ["partial", "composite", "none"],
    recommendation: "partial",
    asked: at("@13:50"),
    ...init,
  });
}

// settled is question Q3 answered by a maker, and accepted when accepted is set, at 14:02.
function settled(maker: RecordMaker, init: MessageInitShape<typeof DesignQuestionSchema> = {}): DesignQuestion {
  return question({ answer: "Keep the pin", accepted: false, answered: at("@14:02"), maker, ...init });
}

// asked is the conversation's line that asked Q3, whose words are the question itself.
const asked: DesignLogLine = create(DesignLogLineSchema, {
  seq: 1n,
  time: at("@13:50"),
  maker: create(RecordMakerSchema, { kind: "conversation" }),
  session: "director-session",
  what: "asked",
  ids: ["Q3"],
  words: "Which index should the backfill add?",
});

// said is the owner's message in Q3's thread, said in Orrery, which logs it with no session.
const said: DesignLogLine = create(DesignLogLineSchema, {
  seq: 2n,
  time: at("@13:52"),
  maker: create(RecordMakerSchema, { kind: "owner" }),
  what: "said",
  ids: ["Q3"],
  words: "Which of the two keeps the Lisbon case?",
});

// replied is the Director's answer to what the owner said, in Q3's thread.
const replied: DesignLogLine = create(DesignLogLineSchema, {
  seq: 3n,
  time: at("@13:54"),
  maker: create(RecordMakerSchema, { kind: "conversation" }),
  session: "director-session",
  what: "said",
  ids: ["Q3"],
  words: "The partial index keeps it: Lisbon's rows are the only ones it skips.",
});

// recorded is orreryd's line about Q3, which has no words.
const recorded: DesignLogLine = create(DesignLogLineSchema, {
  seq: 4n,
  time: at("@13:55"),
  maker: create(RecordMakerSchema, { kind: "orreryd" }),
  what: "recorded",
  ids: ["Q3"],
});

// saidThere is the owner's message in Q3's thread as he said it in the conversation, which logs it from his session.
const saidThere: DesignLogLine = create(DesignLogLineSchema, {
  seq: 5n,
  time: at("@13:56"),
  maker: create(RecordMakerSchema, { kind: "owner" }),
  session: "director-session",
  what: "said",
  ids: ["Q3"],
  words: "Then partial.",
});

// baseProps is an open question Q3 in its design, with no thread and an onAnswer that resolves.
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

// recorder returns an onAnswer that records each answer it is given, and resolves.
function recorder(): { answers: QuestionAnswer[]; onAnswer: (answer: QuestionAnswer) => Promise<void> } {
  const answers: QuestionAnswer[] = [];
  return {
    answers,
    onAnswer: async (answer) => {
      answers.push(answer);
    },
  };
}

// block returns the question's section, which is labelled with its id.
function block(root: ParentNode): HTMLElement {
  const found = root.querySelector<HTMLElement>('[aria-label="question Q3"]');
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

// buttonNamed returns the button whose text is name, and fails when none is drawn for it.
function buttonNamed(root: ParentNode, name: string): HTMLButtonElement {
  const found = [...root.querySelectorAll<HTMLButtonElement>("button")].find((button) => textOf(button) === name);
  assert.ok(found, `a button "${name}" is drawn`);
  return found;
}

// sendOf is the icon-only Send, named by its label.
function sendOf(root: ParentNode): HTMLButtonElement {
  const found = root.querySelector<HTMLButtonElement>('button[aria-label="Send"]');
  assert.ok(found, "Send is drawn");
  return found;
}

// acceptOf is the Accept that names the recommendation.
function acceptOf(root: ParentNode): HTMLButtonElement {
  return buttonNamed(root, "Accept: partial");
}

// boxOf returns the one-line answer box, and fails when none is drawn.
function boxOf(root: ParentNode): HTMLInputElement {
  const found = root.querySelector<HTMLInputElement>('input[aria-label="answer"]');
  assert.ok(found, "the answer box is drawn");
  return found;
}

// click presses button, then lets the call it makes settle and its state render.
async function click(button: HTMLButtonElement): Promise<void> {
  await act(async () => {
    button.click();
    await turn();
  });
}

// typeInto sets the answer box's text as a typist does: its value, then its input event.
async function typeInto(root: ParentNode, text: string): Promise<void> {
  const box = boxOf(root);
  await act(() => {
    box.value = text;
    box.dispatchEvent(new Event("input", { bubbles: true }));
  });
}

test("QuestionThread: the open question's head says it asks you, its id chip, the Director, when it asked and the contract", () =>
  withThread({}, async (container) => {
    const head = block(container).querySelector(".head");
    assert.equal(textOf(head?.querySelector(".lbl")), "Asks you", "the head does not say it asks you");
    assert.equal(textOf(head?.querySelector(".idc")), "Q3", "the head does not draw the id as an id chip");
    assert.equal(head?.querySelector(".idc")?.getAttribute("data-k"), "Q", "the id chip is not of a question's kind");
    assert.equal(
      textOf(head?.querySelector(".cut")),
      `the Director · ${noticeClock(at("@13:50"))} · rota-export`,
      "the head does not name the Director, when it asked and the contract by its short name",
    );
  }));

test("QuestionThread: the open question draws its text, and each option as its own row with its key cap and the recommended one marked", () =>
  withThread({}, async (container) => {
    const section = block(container);
    assert.equal(textOf(section.querySelector(".q")), "Which index should the backfill add?");
    const rows = optionRows(section);
    assert.deepEqual(
      rows.map((row) => textOf(row.querySelector(".nm"))),
      ["partial", "composite", "none"],
      "the options are not each drawn as a row",
    );
    assert.deepEqual(
      rows.map((row) => textOf(row.querySelector("kbd.attn"))),
      ["a", "b", "c"],
      "each option does not lead with its key cap in the attention colour",
    );
    assert.deepEqual(
      rows.map((row) => textOf(row.querySelector(".chip"))),
      ["recommended", null, null],
      "the recommended option is not the one marked",
    );
  }));

test("QuestionThread: pressing an option's row puts that option in the box", () =>
  withThread({}, async (container) => {
    const rows = optionRows(block(container));
    assert.equal(boxOf(container).value, "", "the box does not start empty");
    await act(() => {
      rows[1].click();
    });
    assert.equal(boxOf(container).value, "composite", "pressing composite did not put it in the box");
    await act(() => {
      rows[0].click();
    });
    assert.equal(boxOf(container).value, "partial", "pressing partial did not put it in the box");
  }));

test("QuestionThread: the box is one line that says it answers the question or asks about it", () =>
  withThread({}, async (container) => {
    assertNone(block(container).querySelector("textarea"), "the box is a text area, not one line");
    assert.equal(
      boxOf(container).placeholder,
      "Answer Q3, or ask about it",
      "the box does not offer asking back about the question",
    );
  }));

test("QuestionThread: Send answers once with the box's words, trimmed", () => {
  const { answers, onAnswer } = recorder();
  return withThread({ onAnswer }, async (container) => {
    await typeInto(container, "  Allow the bump, and say so.  ");
    await click(sendOf(container));
    assert.deepEqual(answers, [{ words: "Allow the bump, and say so." }], "Send did not answer once with its words");
  });
});

test("QuestionThread: Enter in the box answers once with its words, and does nothing while the box is empty", () => {
  const { answers, onAnswer } = recorder();
  return withThread({ onAnswer }, async (container) => {
    const enter = async () => {
      await act(async () => {
        boxOf(container).dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true }));
        await turn();
      });
    };
    await enter();
    assert.deepEqual(answers, [], "Enter in an empty box answered");
    await typeInto(container, "composite");
    await enter();
    assert.deepEqual(answers, [{ words: "composite" }], "Enter did not answer once with the box's words");
  });
});

test("QuestionThread: Send is icon-only and primary only with a draft; Accept names the recommendation and is primary while the box is empty", () =>
  withThread({}, async (container) => {
    const send = sendOf(container);
    assert.ok(send.classList.contains("icon-only"), "Send is not icon-only");
    assert.equal(textOf(send), "", "Send draws a word beside its icon");
    assert.equal(send.disabled, true, "Send is offered with nothing to send");
    assert.ok(!send.classList.contains("primary"), "Send is primary with no draft");
    assert.ok(acceptOf(container).classList.contains("primary"), "Accept is not primary while the box is empty");
    await typeInto(container, "composite");
    assert.ok(sendOf(container).classList.contains("primary"), "Send is not primary with a draft");
    assert.equal(sendOf(container).disabled, false, "Send is not offered with a draft");
    assert.ok(!acceptOf(container).classList.contains("primary"), "Accept is still primary beside a draft");
  }));

test("QuestionThread: a question with no recommendation draws no Accept", () =>
  withThread({ question: question({ recommendation: "" }) }, async (container) => {
    assert.equal(
      [...block(container).querySelectorAll("button")].filter((button) => textOf(button)?.startsWith("Accept")).length,
      0,
      "an Accept is drawn with nothing to accept",
    );
  }));

test("QuestionThread: Accept answers once with accept, whatever the box holds", () => {
  const { answers, onAnswer } = recorder();
  return withThread({ onAnswer }, async (container) => {
    await typeInto(container, "Something else");
    await click(acceptOf(container));
    assert.deepEqual(answers, [{ accept: true }], "Accept did not answer once with accept");
    assert.equal(boxOf(container).value, "Something else", "Accept cleared the box");
  });
});

test("QuestionThread: a refused answer shows its message in the block, and the box keeps its words", () =>
  withThread(
    { onAnswer: () => Promise.reject(new Error("Not answered: Q3 is already settled.")) },
    async (container) => {
      await typeInto(container, "Allow the bump.");
      await click(sendOf(container));
      assert.equal(
        textOf(block(container).querySelector('[role="alert"]')),
        "Not answered: Q3 is already settled.",
        "the refusal's message is not shown in the block",
      );
      assert.equal(boxOf(container).value, "Allow the bump.", "the refused answer's words left the box");
      assert.equal(sendOf(container).disabled, false, "Send is still held after the refusal");
    },
  ));

test("QuestionThread: a refusal with no message says the answer is kept", () =>
  withThread({ onAnswer: () => Promise.reject(new Error("")) }, async (container) => {
    await click(acceptOf(container));
    assert.equal(textOf(block(container).querySelector('[role="alert"]')), "Not answered. Your answer is kept.");
  }));

test("QuestionThread: Send and Accept are disabled while a call is in flight, and a press sends nothing more", () => {
  const answers: QuestionAnswer[] = [];
  let release: () => void = () => {};
  const pending = new Promise<void>((resolve) => {
    release = resolve;
  });
  return withThread(
    {
      onAnswer: (answer) => {
        answers.push(answer);
        return pending;
      },
    },
    async (container) => {
      await typeInto(container, "Allow the bump.");
      await click(sendOf(container));
      assert.equal(sendOf(container).disabled, true, "Send is not disabled while its call is in flight");
      const accept = buttonNamed(container, "Accept: partial");
      assert.equal(accept.disabled, true, "Accept is not disabled while a call is in flight");
      assert.equal(textOf(block(container).querySelector(".qt-foot .inote")), "sending…", "the foot does not say it is sending");
      await click(accept);
      assert.deepEqual(answers, [{ words: "Allow the bump." }], "a press while a call was in flight sent an answer");
      await act(async () => {
        release();
        await turn();
      });
      await typeInto(container, "Allow the bump, again.");
      assert.equal(sendOf(container).disabled, false, "Send is still disabled once the call settled");
    },
  );
});

test("QuestionThread: the thread draws each message but the asking line, with its who tag, time, where and words, oldest first", () =>
  withThread({ lines: [asked, said, replied, recorded, saidThere] }, async (container) => {
    const messages = [...block(container).querySelectorAll<HTMLElement>(".qt-thread > .qt-msg")];
    assert.equal(messages.length, 4, "the thread does not draw each line but the one that asked");
    assert.deepEqual(
      messages.map((message) => textOf(message.querySelector(".whotag"))),
      ["you", "the Director", "orreryd", "you"],
      "a message's who tag is not named from its maker",
    );
    assert.deepEqual(
      messages.map((message) => [...(message.querySelector(".whotag")?.classList ?? [])].join(" ")),
      ["whotag you", "whotag director", "whotag orreryd", "whotag you"],
      "a who tag does not carry its maker's look",
    );
    assert.deepEqual(
      messages.map((message) => textOf(message.querySelector(".at"))),
      [
        `${noticeClock(said.time)} · in Orrery`,
        noticeClock(replied.time),
        noticeClock(recorded.time),
        `${noticeClock(saidThere.time)} · in the conversation`,
      ],
      "a message's time, and where he said it, are not drawn",
    );
    assert.deepEqual(
      messages.map((message) => textOf(message.querySelector(".tx"))),
      ["Which of the two keeps the Lisbon case?", replied.words, "recorded", "Then partial."],
      "a message's words, or its what when it has none, are not drawn",
    );
    assert.deepEqual(
      messages.map((message) => message.classList.contains("you")),
      [true, false, false, true],
      "his messages are not on his rail",
    );
  }));

test("QuestionThread: the head says the Director answered you when it has the last word, and is reading your answer when you have", async () => {
  await withThread({ lines: [asked, said, replied] }, async (container) => {
    const chip = block(container).querySelector(".head .chip");
    assert.equal(textOf(chip), "the Director answered you");
    assert.ok(chip?.classList.contains("attention"), "the Director's answer is not in attention");
  });
  await withThread({ lines: [asked, said, replied, saidThere] }, async (container) => {
    const chip = block(container).querySelector(".head .chip");
    assert.equal(textOf(chip), "the Director is reading your answer");
    assert.ok(chip?.classList.contains("live"), "the Director reading is not live");
  });
  await withThread({ lines: [asked] }, async (container) => {
    assertNone(block(container).querySelector(".head .chip"), "a thread with no message says how it stands");
  });
});

test("QuestionThread: the head links to the other place only when the link is carried out, and a press shows it there", async () => {
  await withThread({}, async (container) => {
    assertNone(block(container).querySelector(".qt-other"), "a link is drawn that goes nowhere");
  });
  let shown = 0;
  await withThread({ onOther: () => (shown += 1) }, async (container) => {
    const link = block(container).querySelector<HTMLButtonElement>("button.qt-other");
    assert.ok(link !== null, "the link is not drawn");
    assert.equal(textOf(link), "also in the conversation");
    await click(link);
    assert.equal(shown, 1, "the link did not show the question in the conversation");
  });
  await withThread({ place: "conversation", onOther: () => undefined }, async (container) => {
    assert.equal(textOf(block(container).querySelector(".qt-other")), "also in the design");
  });
});

test("QuestionThread: a settled question is one line on the ok rail: you settled, its id, its question, the answer and when, and no box, option or Accept", () =>
  withThread(
    { question: settled(create(RecordMakerSchema, { kind: "owner_serve" }), { accepted: true, place: "design" }), lines: [asked] },
    async (container) => {
      const section = block(container);
      assert.ok(section.classList.contains("folded") && section.classList.contains("qline"), "the settled block is not one line");
      assert.ok(!section.classList.contains("convo"), "a question you settled is on the engine's rail");
      assertNone(section.querySelector("input"), "a box is drawn after the question settled");
      assertNone(section.querySelector(".opts"), "an option is drawn after the question settled");
      assert.equal(section.querySelectorAll("button").length, 0, "a button is drawn for a thread with no message");
      assert.equal(textOf(section.querySelector(".lbl")), "You settled");
      assert.equal(textOf(section.querySelector(".idc")), "Q3");
      assert.equal(textOf(section.querySelector(".qq")), "Which index should the backfill add?");
      assert.equal(textOf(section.querySelector("b.qa")), "Keep the pin", "the answer is not drawn in bold");
      assert.equal(textOf(section.querySelector(".ink-3")), `· ${noticeClock(at("@14:02"))}`, "when it settled is not drawn");
      assert.equal(
        textOf(section.querySelector(".why")),
        "you accepted the recommendation, in the design",
        "how it settled is not said",
      );
    },
  ));

test("QuestionThread: a settled question names it by its first line", () =>
  withThread(
    {
      question: settled(create(RecordMakerSchema, { kind: "owner_serve" }), {
        text: "Bump the embedded tz database?\n\nThe pinned database lacks the 2026 Lisbon rule.",
      }),
    },
    async (container) => {
      assert.equal(textOf(block(container).querySelector(".qq")), "Bump the embedded tz database?");
    },
  ));

test("QuestionThread: how a settled question settled, for each maker: your answer quoted and where, your reply, your accept, the Director's reason", async () => {
  const cases: [string, RecordMaker, boolean, string, string][] = [
    [
      "an answer in the design",
      create(RecordMakerSchema, { kind: "owner_serve" }),
      false,
      "design",
      "from your answer in the design: “Keep the pin”",
    ],
    [
      "a reply in the conversation",
      create(RecordMakerSchema, { kind: "owner_conversation", quote: "Keep the pin, it is fine." }),
      false,
      "",
      "from your reply in the conversation: “Keep the pin, it is fine.”",
    ],
    [
      "an accept in the conversation",
      create(RecordMakerSchema, { kind: "owner_conversation", quote: "Yes." }),
      true,
      "",
      "you accepted the recommendation, in the conversation",
    ],
    [
      "the Director under a delegation",
      create(RecordMakerSchema, {
        kind: "conversation",
        reason: "the Lisbon rule is not on any rota until March",
        delegation: "decide the small ones",
      }),
      false,
      "",
      "the Lisbon rule is not on any rota until March",
    ],
  ];
  for (const [words, maker, accepted, place, how] of cases) {
    await withThread({ question: settled(maker, { accepted, place }) }, async (container) => {
      assert.equal(textOf(block(container).querySelector(".why")), how, `${words} is not said as it settled`);
    });
  }
});

test("QuestionThread: a question the Director settled says so in the engine's colour", () =>
  withThread(
    { question: settled(create(RecordMakerSchema, { kind: "conversation", reason: "the pin is enough" })) },
    async (container) => {
      const section = block(container);
      assert.equal(textOf(section.querySelector(".lbl")), "The Director settled");
      assert.ok(section.classList.contains("convo"), "the Director's settled line is not on the engine's rail");
    },
  ));

test("QuestionThread: a settled question's thread folds behind N messages about it, which opens and shuts it", () =>
  withThread(
    { question: settled(create(RecordMakerSchema, { kind: "owner_serve" })), lines: [asked, said, replied] },
    async (container) => {
      const section = block(container);
      const fold = section.querySelector<HTMLButtonElement>("button.fold-line");
      assert.ok(fold, "the thread is not folded behind a line");
      assert.equal(textOf(fold), "2 messages about it", "the fold does not count the messages but the asking line");
      assert.equal(fold.getAttribute("aria-expanded"), "false", "the thread is open by default");
      assertNone(section.querySelector(".qt-thread"), "the folded thread is drawn");
      await click(fold);
      assert.equal(section.querySelectorAll(".qt-thread > .qt-msg").length, 2, "the opened thread does not hold each message");
      assert.equal(fold.getAttribute("aria-expanded"), "true");
      await click(fold);
      assertNone(section.querySelector(".qt-thread"), "the thread does not fold again");
    },
  ));

test("QuestionThread: in its design the block carries its id as its anchor, and in the conversation it carries none", async () => {
  await withThread({ place: "design" }, async (container) => {
    assert.equal(block(container).id, "Q3", "the design's block is not anchored by its id");
  });
  await withThread({ place: "conversation" }, async (container) => {
    assert.equal(block(container).id, "", "the conversation's block is anchored");
  });
});
