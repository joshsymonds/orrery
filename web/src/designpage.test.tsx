import assert from "node:assert/strict";
import { test } from "node:test";

import { create } from "@bufbuild/protobuf";
import { render } from "preact";
import { act } from "preact/test-utils";

import { DesignPage, type DesignPageProps } from "./designpage";
import { at } from "./fixtures/clock";
import {
  acceptedAll,
  approaches,
  chosen,
  delegation,
  designOf,
  directorOnly,
  discoveryStep,
  feed,
  ledgerOf,
  logLines,
  office,
  proposedAll,
  proposedGets,
  questionsOf,
  recordOf,
  researchSteps,
} from "./fixtures/design";
import { DesignChoiceSchema, DesignLogLineSchema, RecordMakerSchema } from "./gen/orrery/v1/designs_pb";
import { noticeClock } from "./noticewords";
import type { RowAbout } from "./contracts";
import type { QuestionAnswer } from "./questionthread";
import { assertNone, installTestDom, removeTestDom } from "./testdom";
import { turn } from "./testwait";

// now is 14:41, the fixtures' instant.
const now = Number(at("@14:41"));

// noAnswer is the answer a press that is not under test sends: it resolves and records nothing.
const noAnswer = async () => {};

const asked = questionsOf({ Q1: {}, Q2: {}, Q3: {}, Q4: {} });
const back = [researchSteps.hash, researchSteps.office, researchSteps.shift, researchSteps.stale];

// withPage renders DesignPage with the props given into a fresh container, runs check on it, and removes it. The props not
// given are a design with no contracts, no record, no error, and presses that do nothing.
async function withPage(props: Partial<DesignPageProps>, check: (container: HTMLElement) => Promise<void> | void): Promise<void> {
  const window = installTestDom();
  const container = document.createElement("div");
  document.body.append(container);
  try {
    await act(() => {
      render(
        <DesignPage design={designOf()} get={null} error="" now={now} onOpenContract={() => undefined} onAnswer={noAnswer} {...props} />,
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

// sectionNamed returns the section labelled name, and fails when none is drawn for it.
function sectionNamed(root: ParentNode, name: string): HTMLElement {
  const found = root.querySelector<HTMLElement>(`section[aria-label="${name}"]`);
  assert.ok(found, `the section "${name}" is drawn`);
  return found;
}

// stageNodes returns the stages of the design's strip, in order.
function stageNodes(root: ParentNode): HTMLElement[] {
  return [...root.querySelectorAll<HTMLElement>('nav[aria-label="where this design is"] > [data-stage]')];
}

// click presses an element, then lets the call it makes settle and its state render.
async function click(element: Element | null | undefined): Promise<void> {
  assert.ok(element instanceof HTMLElement, "the element to press is drawn");
  await act(async () => {
    element.click();
    await turn();
  });
}

// buttonNamed returns the button under root whose text is name.
function buttonNamed(root: ParentNode, name: string): HTMLButtonElement {
  const found = [...root.querySelectorAll<HTMLButtonElement>("button")].find((button) => textOf(button) === name);
  assert.ok(found, `a button "${name}" is drawn`);
  return found;
}

test("DesignPage: while the record loads the card says Loading with the design's short name, alone", () =>
  withPage({ design: designOf(proposedAll) }, (container) => {
    assert.equal(textOf(container.querySelector(".design-page .blank .inote")), "Loading tide-alerts…");
    assertNone(container.querySelector("section"), "a section is drawn while the record loads");
    assertNone(container.querySelector("nav"), "the strip is drawn while the record loads");
  }));

test("DesignPage: a record that could not be read says so, that nothing was lost, and Try again reads it again", async () => {
  let retried = 0;
  await withPage({ error: "The server could not read this design.", onRetry: () => (retried += 1) }, async (container) => {
    assert.equal(
      textOf(container.querySelector('.blank .inote.error[role="alert"]')),
      "The server could not read this design’s record. Nothing was lost; it is the reading that failed.",
    );
    assertNone(container.querySelector("section"), "a section is drawn beside the failed read");
    await click(buttonNamed(container, "Try again"));
    assert.equal(retried, 1, "Try again does not read the record again");
  });
  await withPage({ error: "x" }, (container) => {
    assert.equal(container.querySelectorAll("button").length, 0, "Try again is offered with nothing to try");
  });
});

test("DesignPage: a record with no stage draws a line in the strip's place, and the log it holds", () => {
  const design = designOf();
  return withPage({ design, get: recordOf(design, { stage: undefined, log: [logLines.started] }) }, (container) => {
    assert.ok([...container.querySelectorAll("p.inote")].some((line) => textOf(line) === "the stage record is unavailable"));
    assertNone(container.querySelector("nav"), "the strip is drawn without a stage");
    assertNone(container.querySelector('section[aria-label="Now"]'), "Now is drawn without a stage");
    assert.ok(container.querySelector('section[aria-label="Log"]'), "the log is not drawn, though the record holds it");
  });
});

test("DesignPage: the parts are drawn newest first: lede, strip, Now, Decided for you, contracts, steelman, approach, questions, research, log", () => {
  const design = designOf(proposedAll);
  const get = recordOf(design, {
    stage: { steps: [...back, discoveryStep("NEEDS_DECISION")], questions: asked, ledger: ledgerOf(directorOnly) },
    approaches,
    delegations: [delegation],
    log: [logLines.started],
  });
  return withPage({ design, get, contractGets: proposedGets() }, (container) => {
    const parts = [...(container.querySelector(".design-page")?.children ?? [])].map(
      (part) => part.getAttribute("aria-label") ?? part.querySelector("[aria-label]")?.getAttribute("aria-label") ?? part.tagName,
    );
    assert.deepEqual(parts, [
      "what you asked for",
      "where this design is",
      "Now",
      "Decided for you",
      "Contracts",
      "Steelman",
      "Approach",
      "Questions",
      "Research",
      "Log",
    ]);
  });
});

test("DesignPage: each section head has its icon and hue, and counts in words", () => {
  const design = designOf(proposedAll);
  const get = recordOf(design, {
    stage: { steps: [...back, researchSteps.push, discoveryStep("NEEDS_DECISION")], questions: asked, ledger: ledgerOf(directorOnly) },
    approaches,
    delegations: [delegation],
    log: [logLines.started],
  });
  return withPage({ design, get, contractGets: proposedGets() }, (container) => {
    const head = (name: string) => sectionNamed(container, name).querySelector(":scope > .sec");
    const look = (name: string) => [head(name)?.getAttribute("data-hue"), textOf(head(name)?.querySelector(".n")), head(name)?.classList.contains("attention")];
    assert.deepEqual(look("Now"), ["live", null, false]);
    assert.deepEqual(look("Contracts"), ["4", "4 proposed · 0 accepted", false]);
    assert.deepEqual(look("Approach"), ["5", "3 compared", false]);
    assert.deepEqual(look("Questions"), ["3", "0 of 4 settled", true]);
    assert.deepEqual(look("Research"), ["1", "3 returned · 1 running · 1 blocked", false]);
    assert.deepEqual(look("Log"), ["1", null, false]);
    assert.deepEqual(look("Decided for you"), ["engine", "4", false]);
    for (const name of ["Now", "Contracts", "Approach", "Questions", "Research", "Log", "Decided for you"]) {
      assert.ok(head(name)?.querySelector("svg.icon") !== null, `${name}'s head has no icon`);
    }
  });
});

test("DesignPage: the strip marks the stages done before the current one, words every reached stage, and tones the current one", async () => {
  const design = designOf();
  const get = recordOf(design, { stage: { steps: [...back, researchSteps.push], questions: asked } });
  await withPage({ design, get }, (container) => {
    const nodes = stageNodes(container);
    assert.deepEqual(
      nodes.map((node) => node.getAttribute("data-stage")),
      ["Research", "Questions", "Design", "Steelman", "Closure", "Proposed"],
    );
    assert.deepEqual(nodes.map((node) => textOf(node.querySelector(".ds"))), [
      "3 back · 1 running · 1 blocked",
      "4 asked · 0 settled",
      "not reached",
      "not reached",
      "not reached",
      "not reached",
    ]);
    const current = container.querySelector('[aria-current="step"]');
    assert.equal(current?.getAttribute("data-stage"), "Research", "Research is not current while a scout runs with questions out");
    assert.ok(current?.classList.contains("attention"), "the current stage is not in attention while questions wait");
    assert.equal(textOf(container.querySelector(".design-stage-line")), "Research · 3 back · 1 running · 1 blocked");
  });
  await withPage({ design, get: recordOf(design, { stage: { steps: [researchSteps.push] } }) }, (container) => {
    assert.ok(container.querySelector('[aria-current="step"]')?.classList.contains("live"), "the current stage is not live");
  });
  const done = designOf(acceptedAll(["released", "built", "built", "held"]));
  await withPage({ design: done, get: recordOf(done) }, (container) => {
    assertNone(container.querySelector('[aria-current="step"]'), "a done design marks a current stage");
    assert.ok(stageNodes(container).every((node) => node.classList.contains("done")), "a done design's stages are not all done");
    assert.ok(stageNodes(container)[0]?.querySelector("svg.icon") !== null, "a done stage has no check");
    assertNone(container.querySelector(".design-stage-line"), "a done design draws the phone's line");
  });
});

test("DesignPage: Now has its sentence and what waits on you; a need goes to its row of the page, or opens its contract", async () => {
  const design = designOf(proposedAll);
  const opened: string[] = [];
  const scrolled: string[] = [];
  const get = recordOf(design, { stage: { questions: questionsOf({ Q1: { answer: "As guessed" }, Q3: {} }) } });
  await withPage({ design, get, contractGets: proposedGets(), onOpenContract: (id) => opened.push(id) }, async (container) => {
    const scrolls = Element.prototype.scrollIntoView;
    Element.prototype.scrollIntoView = function scrollIntoView(this: Element) {
      scrolled.push(this.id);
    };
    try {
      const now = sectionNamed(container, "Now");
      assert.equal(
        textOf(now.querySelector(".now-sentence")),
        "All four contracts are proposed. Each is accepted on its own: here, or by saying so in the conversation.",
      );
      const needs = [...now.querySelectorAll<HTMLButtonElement>(".needs > button.need")];
      assert.deepEqual(needs.map((need) => textOf(need.querySelector(".end"))), ["Go to it", "Read", "Read and decide", "Read", "Decide"]);
      assert.equal(textOf(needs[1]?.querySelector(".t b")), "change-feed", "a need does not name its contract in bold");
      assert.deepEqual([...(needs[2]?.querySelectorAll(".t .idc") ?? [])].map(textOf), ["Q3"], "a need does not carry its ids");
      await click(needs[0]);
      assert.deepEqual(scrolled, ["Q3"], "the open question's need does not go to its thread");
      await click(needs[1]);
      assert.deepEqual(opened, [feed], "a contract's need does not open the contract");
    } finally {
      Element.prototype.scrollIntoView = scrolls;
    }
  });
});

test("DesignPage: the door names the conversation that works the design and opens it, and says when it ended", async () => {
  let opened = 0;
  const design = designOf();
  const get = recordOf(design);
  await withPage({ design, get, conversation: { label: "tidepool · Stale tables", endedAt: null, onOpen: () => (opened += 1) } }, async (container) => {
    const door = container.querySelector<HTMLButtonElement>('section[aria-label="what you asked for"] button.door');
    assert.equal(textOf(door?.querySelector("b")), "Worked in");
    assert.equal(textOf(door?.querySelector("span")), "tidepool · Stale tables");
    await click(door);
    assert.equal(opened, 1, "the door does not open the conversation");
  });
  await withPage(
    { design, get, conversation: { label: "tidepool · Stale tables", endedAt: Number(at("@-2d 14:41")), onOpen: () => undefined } },
    (container) => {
      assert.equal(textOf(container.querySelector("button.door span")), "tidepool · Stale tables · ended 2d ago");
    },
  );
  await withPage({ design, get }, (container) => {
    assertNone(container.querySelector("button.door"), "a door is drawn with no conversation to open");
  });
});

test("DesignPage: with its conversation ended, Now says so, says what can still be done, and Continue continues it, here and in the foot bar", async () => {
  const design = designOf(proposedAll);
  const conversation = { label: "tidepool · Stale tables", endedAt: Number(at("@-2d 14:41")), onOpen: () => undefined };
  let continued = 0;
  await withPage({ design, get: recordOf(design), conversation, onContinue: async () => void (continued += 1) }, async (container) => {
    const now = sectionNamed(container, "Now");
    assert.ok(textOf(now.querySelector(".now-sentence"))?.endsWith("The conversation that worked this design ended two days ago."));
    assert.equal(
      textOf(now.querySelector(".hintrow .inote")),
      "You can still accept a contract or set it aside. Nothing can be answered or revised until a conversation works the design again.",
    );
    const primary = now.querySelector<HTMLButtonElement>(".hintrow button.btn.primary");
    assert.equal(textOf(primary), "Continue in a new conversation");
    await click(primary);
    assert.equal(continued, 1, "Continue does not continue the design");
    await click(container.querySelector(".design-cmdbar button"));
    assert.equal(continued, 2, "the foot bar's Continue does not continue the design");
  });
  await withPage(
    { design, get: recordOf(design), conversation, onContinue: () => Promise.reject(new Error("the design is not open")) },
    async (container) => {
      await click(container.querySelector(".hintrow button"));
      assert.equal(textOf(sectionNamed(container, "Now").querySelector('[role="alert"]')), "the design is not open");
    },
  );
  await withPage({ design, get: recordOf(design), conversation: { ...conversation, endedAt: null }, onContinue: noAnswer }, (container) => {
    assertNone(container.querySelector(".hintrow"), "a running conversation offers to continue the design");
    assertNone(container.querySelector(".design-cmdbar"));
  });
});

test("DesignPage: research is a row per step; one opens at a time, lit, to its report, and a press on the open row shuts it", () => {
  const design = designOf();
  const get = recordOf(design, { stage: { steps: [researchSteps.push, ...back, researchSteps.replay] } });
  return withPage({ design, get }, async (container) => {
    const research = sectionNamed(container, "Research");
    const row = (step: string) => research.querySelector<HTMLButtonElement>(`button.tr[data-step="${step}"]`);
    assert.equal(textOf(row("step-push")?.querySelector(".strong")), "How do pilots’ phones get pushes today?");
    assert.equal(textOf(row("step-push")?.querySelector(".ans")), "reading");
    // The scout started at 13:10; read at 14:41 its clock is an hour and a half.
    assert.equal(textOf(row("step-push")?.querySelector(".end .id")), "1:31:00", "a running step does not draw its clock");
    assert.equal(textOf(row("step-stale")?.querySelector(".ans")), "Blocked: the reproduction writes fixtures, so it was not run");
    assert.ok(row("step-stale")?.querySelector(".ans .is-attention") !== null, "a blocked step's line is not in attention");
    assert.equal(textOf(row("step-shift")?.querySelector(".ans")), "NOT FOUND. No rota is stored in this repository.");
    assert.equal(textOf(row("step-shift")?.querySelector(".end .chip")), "not found");
    assert.equal(textOf(row("step-office")?.querySelector(".end .chip")), "1 not found");
    assert.equal(textOf(row("step-hash")?.querySelector(".end .id")), noticeClock(researchSteps.hash.created));
    assert.equal(textOf(row("step-replay")?.querySelector(".strong code")), "go test ./tables -run StaleAfterPublish", "a reproduction's command is not code");
    assert.equal(textOf(row("step-replay")?.querySelector(".ans")), "exit 1: FAIL TestStaleAfterPublish");
    assertNone(research.querySelector(".tr-detail"), "a report is open before any row is pressed");
    await click(row("step-hash"));
    assert.ok(row("step-hash")?.classList.contains("cur"), "the open row is not lit");
    assert.equal(research.querySelectorAll(".tr-detail").length, 1);
    await click(row("step-shift"));
    assert.ok(!row("step-hash")?.classList.contains("cur"), "two rows are open at once");
    assert.equal(research.querySelectorAll(".tr-detail").length, 1, "two reports are open at once");
    await click(row("step-shift"));
    assertNone(research.querySelector(".tr-detail"), "a press on the open row does not shut it");
  });
});

test("DesignPage: an opened report draws the answer, each evidence line as file and line or NOT FOUND with what was checked, and the rest", () => {
  const design = designOf();
  const get = recordOf(design, { stage: { steps: [...back, researchSteps.replay, researchSteps.failed] } });
  return withPage({ design, get }, async (container) => {
    const research = sectionNamed(container, "Research");
    const open = async (step: string) => {
      await click(research.querySelector(`button.tr[data-step="${step}"]`));
      const report = research.querySelector<HTMLElement>(".tr-detail .report");
      assert.ok(report, `${step}'s report is drawn`);
      return report;
    };
    const field = (report: HTMLElement, label: string) => {
      const key = [...report.querySelectorAll(".k")].find((candidate) => textOf(candidate) === label);
      return key?.nextElementSibling ?? null;
    };
    const hash = await open("step-hash");
    assert.equal(textOf(field(hash, "Answer")), "tables/publish.go writes the table, then one content hash per table.");
    assert.ok(field(hash, "Answer")?.querySelector("code") !== null, "a path in the answer is not code");
    assert.deepEqual([...hash.querySelectorAll(".ev code.at")].map(textOf), ["tables/publish.go:41", "tables/publish.go:58"]);
    assert.equal(textOf(field(hash, "Not inspected")), "tools/legacy, the importer that predates publish.go.");
    const office = await open("step-office");
    const notFound = office.querySelectorAll(".ev")[1];
    assert.equal(textOf(notFound?.querySelector(".chip.attention")), "NOT FOUND");
    assert.equal(textOf(notFound?.querySelector(".ck")), "checked: rg -n 'office' ./internal ./cmd");
    assert.ok(notFound?.querySelector(".ck code") !== null, "what was checked is not code");
    const shift = await open("step-shift");
    assert.ok(field(shift, "Answer")?.classList.contains("is-attention"), "a NOT FOUND answer is not in attention");
    const stale = await open("step-stale");
    assert.equal(textOf(field(stale, "Reproduction")), "go test ./tables -run StaleAfterPublish");
    assert.equal(textOf(field(stale, "Blocked")), "A required action was not performed.");
    const replay = await open("step-replay");
    assert.equal(textOf(field(replay, "Reproduction")), "go test ./tables -run StaleAfterPublish exit 1: FAIL TestStaleAfterPublish");
    assert.ok(field(replay, "Output")?.querySelector("pre") !== null, "a reproduction's output is not drawn");
    const failed = await open("step-volume");
    assert.equal(textOf(field(failed, "Failed")), "The step ended with no report.");
    assert.ok(field(failed, "Failed")?.classList.contains("is-bad"));
  });
});

test("DesignPage: a step run again after one that failed says started again", () => {
  const design = designOf();
  const again = { ...researchSteps.push, step: "step-again", subject: researchSteps.failed.subject };
  const get = recordOf(design, { stage: { steps: [researchSteps.failed, again] } });
  return withPage({ design, get }, (container) => {
    const research = sectionNamed(container, "Research");
    assert.equal(textOf(research.querySelector('button.tr[data-step="step-volume"] .ans')), "The step failed: no report");
    assert.equal(textOf(research.querySelector('button.tr[data-step="step-again"] .chip.live')), "started again");
  });
});

test("DesignPage: approaches are cards with their facts and research by subject; before a choice they were put to you, after it who chose", async () => {
  const design = designOf();
  const get = recordOf(design, { stage: { steps: back }, approaches });
  await withPage({ design, get }, (container) => {
    const section = sectionNamed(container, "Approach");
    const cards = [...section.querySelectorAll<HTMLElement>(".appr-card")];
    assert.deepEqual(cards.map((card) => [card.classList.contains("rec"), card.classList.contains("chosen"), card.classList.contains("lost")]), [
      [true, false, false],
      [false, false, false],
      [false, false, false],
    ]);
    assert.deepEqual([...cards[0].querySelectorAll(".ak")].map(textOf), ["Shape", "Costs", "Why this one", "From research"]);
    assert.deepEqual([...cards[0].querySelectorAll(".av .chip")].map(textOf), [researchSteps.hash.subject, researchSteps.office.subject]);
    assert.equal(
      textOf(section.querySelector(":scope > .inote")),
      `Put to you in the conversation ${noticeClock(at("@13:28"))}. The Director goes on with the recommended one unless you say otherwise.`,
    );
  });
  await withPage({ design, get: recordOf(design, { approaches, choice: chosen }) }, (container) => {
    const section = sectionNamed(container, "Approach");
    const cards = [...section.querySelectorAll<HTMLElement>(".appr-card")];
    assert.deepEqual(cards.map((card) => card.classList.contains("chosen")), [true, false, false]);
    assert.deepEqual(cards.map((card) => card.classList.contains("lost")), [false, true, true]);
    assert.equal(textOf(section.querySelector(".design-choice .by")), `Chosen by you · ${noticeClock(chosen.time)}`);
    assert.equal(textOf(section.querySelector(".design-choice .why")), "“Yes, the sender.”");
    assertNone(section.querySelector(":scope > .sec .n"), "the head still counts the approaches after a choice");
  });
  const forYou = create(DesignChoiceSchema, {
    approach: 2n,
    words: "",
    maker: create(RecordMakerSchema, { kind: "conversation", reason: "It needs no change record." }),
    time: at("@13:31"),
  });
  await withPage({ design, get: recordOf(design, { approaches, choice: forYou }) }, (container) => {
    const mark = sectionNamed(container, "Approach").querySelector(".design-choice");
    assert.equal(textOf(mark?.querySelector(".by")), `Chosen by the Director · ${noticeClock(at("@13:31"))}`);
    assert.equal(textOf(mark?.querySelector(".why")), "It needs no change record.");
  });
});

test("DesignPage: questions are drawn open first and then settled, and a thread links to the conversation only where it asks it", () => {
  const design = designOf();
  const questions = questionsOf({ Q1: { answer: "As guessed" }, Q2: {}, Q3: {}, Q4: { answer: "Let the research decide" } });
  const answers: { question: bigint; answer: QuestionAnswer }[] = [];
  const shown: bigint[] = [];
  return withPage(
    {
      design,
      get: recordOf(design, { stage: { questions } }),
      onAnswer: async (question, answer) => void answers.push({ question, answer }),
      inConversation: (question) => (question === 2n ? () => shown.push(question) : undefined),
    },
    async (container) => {
      const section = sectionNamed(container, "Questions");
      assert.deepEqual(
        [...section.querySelectorAll("section.ask")].map((thread) => thread.getAttribute("aria-label")),
        ["question Q2", "question Q3", "question Q1", "question Q4"],
      );
      await click(section.querySelector('[aria-label="question Q2"] button.qt-other'));
      assert.deepEqual(shown, [2n], "the link does not show Q2 in the conversation");
      assertNone(section.querySelector('[aria-label="question Q3"] .qt-other'), "a question the conversation does not draw links there");
      await click(buttonNamed(section.querySelector('[aria-label="question Q3"]') as HTMLElement, "Accept: The next two days only"));
      assert.deepEqual(answers, [{ question: 3n, answer: { accept: true } }], "Accept does not answer Q3 by its id");
    },
  );
});

test("DesignPage: the log is newest first, each line its time, who, a sentence with bold ids and its reason on his rail", () => {
  const design = designOf();
  const get = recordOf(design, {
    stage: { questions: questionsOf({ Q1: { answer: "As guessed" } }) },
    log: [logLines.started, logLines.answered1, logLines.disposed],
  });
  return withPage({ design, get }, (container) => {
    const lines = [...sectionNamed(container, "Log").querySelectorAll<HTMLElement>(".dlog > .lg")];
    assert.deepEqual(lines.map((line) => textOf(line.querySelector(".at"))), [logLines.disposed, logLines.answered1, logLines.started].map((line) => noticeClock(line.time)));
    assert.deepEqual(lines.map((line) => textOf(line.querySelector(".whotag"))), ["the Director", "you", "the Director"]);
    assert.deepEqual(lines.map((line) => textOf(line.querySelector(".what"))), [
      "Decided S1 for you.",
      "Settled Q1: As guessed. You accepted the recommendation.",
      "Sent a scout: How is a table published, and what identifies one?",
    ]);
    assert.deepEqual([...lines[1].querySelectorAll(".what b")].map(textOf), ["Q1"], "an id is not bold");
    assert.equal(textOf(lines[0].querySelector(".lwhy")), "The evidence is a line of code and the change is one row.");
    assert.ok(!lines[0].querySelector(".lwhy")?.classList.contains("said"), "the Director's reason is on his rail");
  });
});

test("DesignPage: his words in the log are quoted on his rail", () => {
  const design = designOf();
  const said = create(DesignLogLineSchema, {
    seq: 1n,
    time: at("@13:58"),
    maker: create(RecordMakerSchema, { kind: "owner" }),
    what: "delegated",
    ids: ["G1"],
    words: "Decide the small ones.",
  });
  return withPage({ design, get: recordOf(design, { log: [said] }) }, (container) => {
    const why = sectionNamed(container, "Log").querySelector(".lwhy");
    assert.equal(textOf(why), "“Decide the small ones.”");
    assert.ok(why?.classList.contains("said"), "his words are not on his rail");
  });
});

test("DesignPage: once the design is done its log shows the newest five lines and folds the rest behind N earlier, which opens them", () => {
  const design = designOf(acceptedAll(["released", "released", "released", "released"]));
  const log = Array.from({ length: 8 }, (_, index) =>
    create(DesignLogLineSchema, { seq: BigInt(index + 1), time: at("@15:00") + BigInt(index * 60), maker: create(RecordMakerSchema, { kind: "orreryd" }), what: "recorded" }),
  );
  return withPage({ design, get: recordOf(design, { log }) }, async (container) => {
    const section = sectionNamed(container, "Log");
    assert.equal(section.querySelectorAll(".lg").length, 5);
    const fold = section.querySelector<HTMLButtonElement>(":scope > button.fold-line");
    assert.equal(textOf(fold), "3 earlier");
    await click(fold);
    assert.equal(section.querySelectorAll(".lg").length, 8, "the fold does not open the earlier lines");
    assertNone(section.querySelector(":scope > button.fold-line"), "the fold stays after it opened");
  });
});

test("DesignPage: the contracts section is named for its epics once one has an epic, counts them, and notes who set the order", async () => {
  const proposed = designOf(proposedAll);
  await withPage({ design: proposed, get: recordOf(proposed) }, (container) => {
    const section = sectionNamed(container, "Contracts");
    assert.equal(textOf(section.querySelector(":scope > .sec .name")), "Contracts");
    assert.equal(
      textOf(section.querySelector(":scope > .inote")),
      "The Director set this division and this order. To change either, say so in the conversation.",
    );
  });
  const accepted = designOf(acceptedAll(["released", "built", "built", "held"]));
  await withPage({ design: accepted, get: recordOf(accepted) }, (container) => {
    assert.equal(textOf(sectionNamed(container, "Contracts").querySelector(":scope > .sec .name")), "Contracts and their Changes");
    assert.equal(textOf(sectionNamed(container, "Contracts").querySelector(":scope > .sec .n")), "4 accepted · 1 released · 2 building · 1 waits");
  });
});

test("DesignPage: Talk about this finding names it with its design, as a contract's row is named with its contract, and that name lights it", async () => {
  const design = designOf();
  const get = recordOf(design, { stage: { steps: [discoveryStep("NEEDS_DECISION")], ledger: ledgerOf(directorOnly) } });
  const abouts: RowAbout[] = [];
  await withPage({ design, get, onAbout: (about) => abouts.push(about) }, async (container) => {
    const finding = container.querySelector<HTMLElement>('.finding[data-item="S4"]');
    await click([...(finding?.querySelectorAll("button") ?? [])].find((button) => textOf(button) === "Talk about this finding"));
    assert.deepEqual(abouts.map((about) => about.id), ["tide-alerts S4"]);
  });
  await withPage({ design, get, onAbout: () => undefined, aboutId: "tide-alerts S4" }, (container) => {
    assert.ok(container.querySelector('.finding[data-item="S4"] .say.on') !== null, "the finding the About names is not lit");
    assertNone(container.querySelector('.finding[data-item="S5"] .say.on'), "a finding the About does not name is lit");
  });
});

test("DesignPage: a delegated design's banner is the page's first thing, and its link goes to what was decided", () => {
  const design = designOf({ ...proposedAll, [office]: { state: "accepted", phase: "built" } });
  const scrolled: string[] = [];
  return withPage({ design, get: recordOf(design, { delegations: [delegation] }) }, async (container) => {
    const lede = sectionNamed(container, "what you asked for");
    assert.ok(lede.firstElementChild?.classList.contains("delegated"), "the banner is not the lede's first thing");
    const scrolls = Element.prototype.scrollIntoView;
    Element.prototype.scrollIntoView = function scrollIntoView(this: Element) {
      scrolled.push(this.id);
    };
    try {
      await click(buttonNamed(lede, "What it decided, with its reasons ›"));
    } finally {
      Element.prototype.scrollIntoView = scrolls;
    }
    assert.deepEqual(scrolled, ["decided"], "the banner's link does not go to Decided for you");
  });
});
