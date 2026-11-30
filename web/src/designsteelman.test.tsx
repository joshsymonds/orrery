import assert from "node:assert/strict";
import { test } from "node:test";

import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { render } from "preact";
import { act } from "preact/test-utils";

import type { RowAbout } from "./contracts";
import { DesignSteelman, type DesignSteelmanProps } from "./designsteelman";
import { at } from "./fixtures/clock";
import { allSettled, closureStep, directorOnly, discoveryStep, endedPass, ledgerOf, logLines, researchSteps } from "./fixtures/design";
import { DesignStageSchema, DesignStepReadSchema, DesignStepSchema, RecordMakerSchema, type DesignStage, type DesignStep } from "./gen/orrery/v1/designs_pb";
import { noticeClock } from "./noticewords";
import { assertNone, installTestDom, removeTestDom } from "./testdom";

// now is 14:41, the fixtures' instant; discovery started at 14:08.
const now = Number(at("@14:41"));

// log is the design's log: discovery started, S1 disposed, closure started with what it was told changed.
const log = [logLines.discovery, logLines.disposed, logLines.closure];

// stage is a design's stage with the parts given.
function stage(init: MessageInitShape<typeof DesignStageSchema> = {}): DesignStage {
  return create(DesignStageSchema, init);
}

// withSteelman renders a DesignSteelman with the props given into a fresh container, runs check on it, and removes it.
async function withSteelman(
  props: Partial<DesignSteelmanProps> & { stage: DesignStage },
  check: (container: HTMLElement) => Promise<void> | void,
): Promise<void> {
  const window = installTestDom();
  const container = document.createElement("div");
  document.body.append(container);
  try {
    await act(() => {
      render(<DesignSteelman log={log} now={now} {...props} />, container);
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

// cellOf returns the budget's cell of pass, and fails when none is drawn for it.
function cellOf(root: ParentNode, pass: "discovery" | "closure"): HTMLElement {
  const found = root.querySelector<HTMLElement>(`[data-cell="${pass}"]`);
  assert.ok(found, `the ${pass} cell is drawn`);
  return found;
}

// findingOf returns the finding with the given id, and fails when none is drawn for it.
function findingOf(root: ParentNode, id: string): HTMLElement {
  const found = root.querySelector<HTMLElement>(`.finding[data-item="${id}"]`);
  assert.ok(found, `the finding ${id} is drawn`);
  return found;
}

// fieldOf returns the text of a list's field with the given label, or null when none is drawn.
function fieldOf(root: ParentNode, label: string): string | null {
  const key = [...root.querySelectorAll(".k")].find((candidate) => textOf(candidate) === label.toUpperCase() || textOf(candidate) === label);
  return textOf(key?.nextElementSibling);
}

// click presses an element and lets what it changed draw.
async function click(element: HTMLElement): Promise<void> {
  await act(() => {
    element.click();
  });
}

test("Steelman: its head names the Steelman in its hue, counts the passes used and says in attention what waits on you", () =>
  withSteelman({ stage: stage({ steps: [discoveryStep("NEEDS_DECISION")], ledger: ledgerOf(directorOnly) }) }, (container) => {
    const head = container.querySelector('section[aria-label="Steelman"] > .sec');
    assert.equal(textOf(head?.querySelector(".name")), "Steelman");
    assert.equal(head?.getAttribute("data-hue"), "2");
    assert.ok(head?.querySelector("svg.icon") !== null, "the head has no icon");
    assert.equal(textOf(head?.querySelector(".n")), "discovery used · 2 findings wait on you");
    assert.ok(head?.classList.contains("attention"), "findings waiting do not turn the head to attention");
  }));

test("Steelman: the budget says left with when the Director runs each pass while none has run", () =>
  withSteelman({ stage: stage({ ledger: ledgerOf({}) }) }, (container) => {
    assert.equal(textOf(cellOf(container, "discovery").querySelector(".ds")), "1 left · the Director runs it when the drafts are whole");
    assert.equal(textOf(cellOf(container, "closure").querySelector(".ds")), "1 left · after discovery");
    assert.ok(cellOf(container, "discovery").classList.contains("ahead"));
    assert.equal(textOf(container.querySelector(".inote")), "The Director runs discovery when the drafts are whole.");
  }));

test("Steelman: a running pass's cell is live with its clock, and its pass line says what it reads and for how long", () =>
  withSteelman({ stage: stage({ steps: [discoveryStep(null)] }) }, (container) => {
    const cell = cellOf(container, "discovery");
    assert.ok(cell.classList.contains("now") && cell.classList.contains("live"), "the running cell is not live");
    assert.equal(textOf(cell.querySelector(".ds")), "running · 33:00");
    const line = container.querySelector('.passline[data-pass="discovery"]');
    assert.equal(textOf(line?.querySelector("b")), "Discovery");
    assert.equal(textOf(line?.querySelector(".is-live")), "is reading the drafts · 33:00");
    assert.ok(line?.querySelector('svg.glyph[data-state="working"]') !== null, "the pass line has no working glyph");
  }));

test("Steelman: a used pass's cell says used and its verdict, done when ready and spent otherwise, and closure is left after it", async () => {
  await withSteelman({ stage: stage({ steps: [discoveryStep("NEEDS_DECISION")] }) }, (container) => {
    const cell = cellOf(container, "discovery");
    assert.equal(textOf(cell.querySelector(".ds")), "used · needs your decision");
    assert.ok(cell.classList.contains("done") && cell.classList.contains("spent"), "a pass that is not ready is not spent");
    assert.ok(cell.querySelector("svg.icon") !== null, "a used cell has no check");
    assert.equal(textOf(cellOf(container, "closure").querySelector(".ds")), "1 left · the Director runs it after revising");
  });
  await withSteelman({ stage: stage({ steps: [discoveryStep("READY")] }) }, (container) => {
    assert.ok(!cellOf(container, "discovery").classList.contains("spent"), "a ready pass is spent");
  });
});

test("Steelman: a blocked or failed pass's cell is red and says the pass is still left, and the section says nothing was read", async () => {
  await withSteelman({ stage: stage({ steps: [discoveryStep("BLOCKED")] }) }, (container) => {
    const cell = cellOf(container, "discovery");
    assert.ok(cell.classList.contains("bad"), "a blocked cell is not red");
    assert.equal(textOf(cell.querySelector(".ds")), "came back blocked · still 1 left");
    assert.equal(
      textOf(container.querySelector(".inote.error")),
      "Blocked on: pilot-push has no rows under “What leaves this machine or can’t be undone”.",
      "a blocked pass does not say what blocked it",
    );
    assert.ok(
      [...container.querySelectorAll(".inote")].some((note) => textOf(note) === "Nothing was examined, so the pass is still left."),
      "it does not say the pass is still left",
    );
    assert.equal(textOf(container.querySelector('.passline[data-pass="discovery"] .chip')), "blocked");
  });
  await withSteelman({ stage: stage({ steps: [discoveryStep("")] }) }, (container) => {
    assert.equal(textOf(cellOf(container, "discovery").querySelector(".ds")), "the step failed · still 1 left");
    assert.equal(textOf(container.querySelector(".inote.error")), "The discovery step failed: it ended with no return.");
  });
  await withSteelman({ stage: stage({ steps: [discoveryStep("", "s0"), discoveryStep(null)] }) }, (container) => {
    assert.ok(cellOf(container, "discovery").classList.contains("live"), "a pass running again is not live");
    assert.equal(textOf(container.querySelector(".inote.error")), "The discovery step failed: it ended with no return.");
    assert.ok(
      [...container.querySelectorAll(".inote")].some(
        (note) => textOf(note) === "Nothing was examined, so the pass is still left. The Director has started it again.",
      ),
      "a pass running again does not say the Director started it again",
    );
  });
});

test("Steelman: closure skipped locks its cell with the reason the skip was recorded with, and the end says so", () =>
  withSteelman(
    { stage: stage({ steps: [discoveryStep("REVISE")], closureSkipped: true, frozen: true, ledger: ledgerOf(directorOnly) }), log: [logLines.skipped] },
    (container) => {
      const cell = cellOf(container, "closure");
      assert.equal(textOf(cell.querySelector(".ds")), "not used: nothing was left open");
      assert.ok(cell.querySelector("svg.icon") !== null, "the skipped cell has no lock");
      assert.equal(
        textOf([...container.querySelectorAll(".inote")].at(-1)),
        "Closure was skipped by the Director: “nothing was left open”. No pass read the revisions.",
      );
      assert.equal(
        textOf(container.querySelector(".ledger .sec .rest")),
        `frozen ${noticeClock(logLines.skipped.time)}, when the Director skipped closure`,
      );
    },
  ));

test("Steelman: discovery's return draws its verdict as a toned chip, the strongest case and alternative, and its evidence and coverage", () =>
  withSteelman({ stage: stage({ steps: [discoveryStep("NEEDS_DECISION")], ledger: ledgerOf(directorOnly) }) }, (container) => {
    const chip = container.querySelector('.passline[data-pass="discovery"] .chip');
    assert.equal(textOf(chip), "needs your decision");
    assert.ok(chip?.classList.contains("attention"), "the verdict chip is not toned");
    assert.equal(chip?.getAttribute("title"), "the steelman returned NEEDS_DECISION");
    const blocks = [...container.querySelectorAll(".brief.plainb")].map((block) => textOf(block.querySelector(".lbl")));
    assert.deepEqual(blocks, ["Strongest case for this design", "Strongest alternative, and when it wins"]);
    assert.equal(fieldOf(container, "Evidence and coverage"), "Read tables/, config/office.toml and push/send.go, and the four drafts.");
  }));

test("Steelman: a ready discovery with no findings says there is nothing to change", () =>
  withSteelman({ stage: stage({ steps: [discoveryStep("READY")] }) }, (container) => {
    assert.equal(textOf(container.querySelector(".inote.ok")), "No findings. Nothing to change, and closure has nothing to check.");
  }));

test("Steelman: the ledger's head counts the findings and their dispositions, and those that wait on you in attention", () =>
  withSteelman({ stage: stage({ steps: [discoveryStep("NEEDS_DECISION")], ledger: ledgerOf(directorOnly) }) }, (container) => {
    const head = container.querySelector(".ledger > .sec");
    assert.equal(textOf(head?.querySelector(".name")), "Ledger");
    assert.equal(textOf(head?.querySelector(".n")), "6 findings · 3 adopted · 1 deferred · 2 wait on you");
    assert.equal(textOf(head?.querySelector(".n b.is-attention")), "2 wait on you");
    assert.ok(head?.classList.contains("attention"));
  }));

test("Steelman: a frozen ledger says so with a lock, when and why it froze, and each finding carries the lock", () =>
  withSteelman(
    { stage: stage({ steps: [discoveryStep("NEEDS_DECISION"), closureStep(null)], ledger: ledgerOf(allSettled), frozen: true }) },
    (container) => {
      const head = container.querySelector(".ledger > .sec");
      assert.equal(textOf(head?.querySelector(".name")), "Ledger, frozen");
      assert.equal(textOf(head?.querySelector(".n")), "6 findings · 4 adopted · 1 rejected · 1 deferred · 2 decided by you");
      assert.equal(textOf(head?.querySelector(".rest")), `frozen ${noticeClock(logLines.closure.time)}, when closure started`);
      assert.ok(findingOf(container, "S1").querySelector('svg[aria-label="frozen"]') !== null, "a frozen finding has no lock");
    },
  ));

test("Steelman: a finding the Director decided is on the engine's rail, says who and when, why, and folds; its head opens it", () =>
  withSteelman({ stage: stage({ steps: [discoveryStep("NEEDS_DECISION")], ledger: ledgerOf(directorOnly) }), log }, async (container) => {
    const s1 = findingOf(container, "S1");
    assert.ok(s1.classList.contains("convo"), "the Director's finding is not on the engine's rail");
    assert.ok(s1.classList.contains("folded"), "a settled finding is not folded");
    assert.equal(textOf(s1.querySelector(".fh .chip")), "adopted");
    assert.equal(textOf(s1.querySelector(".fwho .by")), `Adopted by the Director · ${noticeClock(logLines.disposed.time)}`);
    assert.ok(s1.querySelector(".fwho .by")?.classList.contains("convo"), "the Director's mark is not in its colour");
    assert.deepEqual([...s1.querySelectorAll(".fwho .why")].map(textOf), ["The evidence is a line of code and the change is one row."]);
    assertNone(s1.querySelector(".fb"), "a folded finding draws its fields");
    const head = s1.querySelector<HTMLButtonElement>("button.fh");
    assert.ok(head !== null, "a settled finding's head does not open it");
    await click(head);
    assert.equal(fieldOf(s1, "Smallest change"), "change-feed R2 compares the content hash, not the publish time.");
    assert.equal(fieldOf(s1, "Evidence"), "tables/publish.go:58 writes published_at on every call");
    assert.equal(textOf(s1.querySelector(".fb .idc")), "R2", "what it affects is not its row's id chip");
    const s6 = findingOf(container, "S6");
    assert.deepEqual([...s6.querySelectorAll(".fwho .why")].map(textOf), ["Deferred until the history holds a year of rows", "It adds a row nobody asked for."]);
  }));

test("Steelman: an open finding is on the attention rail, open, and offers to talk about it in the composer, lit while it is the About", async () => {
  const abouts: RowAbout[] = [];
  await withSteelman(
    { stage: stage({ steps: [discoveryStep("NEEDS_DECISION")], ledger: ledgerOf(directorOnly) }), onAbout: (about) => abouts.push(about) },
    async (container) => {
      const s4 = findingOf(container, "S4");
      assert.ok(s4.classList.contains("open") && !s4.classList.contains("folded"), "an open finding is not open on its rail");
      assert.equal(textOf(s4.querySelector(".fh .chip")), "open");
      assert.ok(s4.querySelector(".fh .chip")?.classList.contains("attention"), "an open finding's chip is not in attention");
      assertNone(s4.querySelector(".fwho"), "an open finding names who settled it");
      const talk = [...s4.querySelectorAll<HTMLButtonElement>("button")].find((button) => textOf(button) === "Talk about this finding");
      assert.ok(talk !== undefined, "an open finding does not offer to talk about it");
      await click(talk);
      assert.deepEqual(abouts, [{ id: "S4", text: findingOf(container, "S4").querySelector(".imp")?.textContent ?? "" }]);
      assert.equal(
        [...findingOf(container, "S1").querySelectorAll("button")].filter((button) => textOf(button) === "Talk about this finding").length,
        0,
        "a settled finding offers to talk about it",
      );
    },
  );
  await withSteelman(
    { stage: stage({ steps: [discoveryStep("NEEDS_DECISION")], ledger: ledgerOf(directorOnly) }), onAbout: () => undefined, aboutId: "S4" },
    (container) => {
      assert.ok(findingOf(container, "S4").querySelector(".say.on") !== null, "the finding the About names is not lit");
    },
  );
  await withSteelman({ stage: stage({ steps: [discoveryStep("NEEDS_DECISION")], ledger: ledgerOf(directorOnly) }) }, (container) => {
    assertNone(findingOf(container, "S4").querySelector(".say"), "a finding offers to talk with no composer to take it");
  });
});

test("Steelman: a finding you decided names you with your words, and a rejection says why", () =>
  withSteelman({ stage: stage({ steps: [discoveryStep("NEEDS_DECISION")], ledger: ledgerOf(allSettled) }) }, (container) => {
    const s5 = findingOf(container, "S5");
    assert.ok(!s5.classList.contains("convo"), "your finding is on the engine's rail");
    assert.equal(textOf(s5.querySelector(".fwho .by")), "Rejected by you");
    assert.deepEqual([...s5.querySelectorAll(".fwho .why")].map(textOf), ["Rejected because: They asked for both devices.", "“Both, they asked for that.”"]);
  }));

test("Steelman: closure draws its head, its pass line, what it was told changed, its ready note and its coverage, and the end says it is finished", () =>
  withSteelman(
    {
      stage: stage({
        steps: [discoveryStep("NEEDS_DECISION"), closureStep("READY", [{ id: "S1", word: "satisfied", note: "R2 compares the hash." }])],
        ledger: ledgerOf({ ...allSettled, S1: { ...allSettled.S1, closure: "satisfied", note: "R2 compares the hash." } }),
        frozen: true,
      }),
    },
    async (container) => {
      const closure = container.querySelector<HTMLElement>('[aria-label="Closure"]');
      assert.ok(closure !== null, "closure is not drawn");
      assert.equal(textOf(closure.querySelector(".sec .name")), "Closure");
      assert.equal(textOf(closure.querySelector(".passline")), "Closure returned ready");
      assert.equal(fieldOf(closure, "What it was told changed"), logLines.closure.words);
      assert.equal(textOf(closure.querySelector(".inote.ok")), "Every adopted finding is satisfied, nothing is left open, and the changes raised no concern.");
      assert.equal(fieldOf(closure, "Evidence and coverage"), "Read the four drafts as revised, and the ledger as frozen.");
      const end = [...container.querySelectorAll<HTMLElement>(".inote.ok")].at(-1);
      assert.equal(textOf(end), "The steelman is finished. Both passes are used.");
      const s1 = findingOf(container, "S1");
      await click(s1.querySelector<HTMLButtonElement>("button.fh") as HTMLButtonElement);
      assert.equal(fieldOf(s1, "Closure"), "satisfied R2 compares the hash.");
      assert.ok(s1.querySelector(".fb .chip.ok") !== null, "a satisfied finding's closure chip is not ok");
    },
  ));

test("Steelman: closure that leaves a finding still open or raises a concern says so at the end, and draws the concerns under their own head", async () => {
  await withSteelman(
    {
      stage: stage({
        steps: [discoveryStep("NEEDS_DECISION"), closureStep("STILL_OPEN")],
        ledger: ledgerOf({ ...allSettled, S3: { ...allSettled.S3, closure: "not_satisfied" } }),
        frozen: true,
      }),
    },
    (container) => {
      assert.equal(textOf([...container.querySelectorAll(".inote")].at(-1)), "Both passes are used. Closure left S3 still open.");
    },
  );
  const concern = {
    id: "C1",
    contract: "R2",
    origin: "closure",
    impact: "Late alerts after a long outage come forty at once.",
    disposition: "adopted",
    maker: create(RecordMakerSchema, { kind: "conversation", reason: "It needs only the text changed." }),
  };
  await withSteelman(
    {
      stage: stage({
        steps: [discoveryStep("NEEDS_DECISION"), closureStep("CHANGE_INDUCED_CONCERN")],
        ledger: ledgerOf(allSettled, [concern]),
        frozen: true,
      }),
    },
    (container) => {
      const concerns = container.querySelector<HTMLElement>('[aria-label="Concerns the changes raised"]');
      assert.ok(concerns !== null, "the concerns have no head of their own");
      assert.equal(textOf(concerns.querySelector(".sec .n")), "1");
      const c1 = findingOf(concerns, "C1");
      assert.ok(!c1.classList.contains("folded"), "a concern is folded");
      assertNone(container.querySelector('.ledger .finding[data-item="C1"]'), "a concern is drawn in the ledger");
      assert.equal(textOf([...container.querySelectorAll(".inote")].at(-1)), "Both passes are used. Closure raised 1 concern about a revision.");
    },
  );
});

test("Steelman: with every finding decided and closure still to run, the end says the Director is revising first", () =>
  withSteelman({ stage: stage({ steps: [discoveryStep("NEEDS_DECISION")], ledger: ledgerOf(allSettled) }) }, (container) => {
    assert.equal(
      textOf([...container.querySelectorAll(".inote")].at(-1)),
      "Every finding has its disposition. The Director is revising the drafts; closure runs by itself when they are revised.",
    );
  }));

// readPass is a pass's step as the server holds it once it ended at the time given, with the records it read: each
// contract and the version of it read, 0 for a draft.
function readPass(step: DesignStep, ended: string, reads: [string, number][]): DesignStep {
  return create(DesignStepSchema, {
    ...endedPass(step, ended),
    reads: reads.map(([contract, version]) => create(DesignStepReadSchema, { contract, version: BigInt(version) })),
  });
}

test("Steelman: a returned pass says when it ended and the drafts it read", () => {
  const discovery = readPass(discoveryStep("READY"), "@14:20", [
    ["tidepool/change-feed", 0],
    ["tidepool/office-alerts", 0],
  ]);
  return withSteelman({ stage: stage({ steps: [discovery] }) }, (container) => {
    const line = container.querySelector('.passline[data-pass="discovery"]');
    assert.equal(textOf(line), `Discovery returned ready ${noticeClock(discovery.ended)} · read the two drafts: change-feed and office-alerts`);
    assert.equal(textOf(line?.querySelector(".ink-3")), `${noticeClock(discovery.ended)} · read the two drafts: change-feed and office-alerts`);
  });
});

test("Steelman: a returned pass names the version of each contract it read, and a draft by its name alone", () => {
  const closure = readPass(closureStep("READY"), "@15:02", [
    ["tidepool/change-feed", 2],
    ["tidepool/office-alerts", 0],
  ]);
  return withSteelman({ stage: stage({ steps: [discoveryStep("NEEDS_DECISION"), closure] }) }, (container) => {
    const line = container.querySelector('[aria-label="Closure"] .passline');
    assert.equal(textOf(line?.querySelector(".ink-3")), `${noticeClock(closure.ended)} · read change-feed v2 and office-alerts`);
  });
});

test("Steelman: a pass that came back blocked says what it was given", () => {
  const discovery = readPass(discoveryStep("BLOCKED"), "@14:20", [["tidepool/pilot-push", 0]]);
  return withSteelman({ stage: stage({ steps: [discovery] }) }, (container) => {
    const line = container.querySelector('.passline[data-pass="discovery"]');
    assert.equal(textOf(line), `Discovery returned blocked ${noticeClock(discovery.ended)} · was given the draft pilot-push`);
  });
});

test("Steelman: a returned pass whose record holds no reads says only its verdict", () =>
  withSteelman({ stage: stage({ steps: [endedPass(discoveryStep("READY"), "@14:20")] }) }, (container) => {
    const line = container.querySelector('.passline[data-pass="discovery"]');
    assert.ok(line !== null, "the pass line is not drawn");
    assert.equal(textOf(line), "Discovery returned ready");
    assertNone(line.querySelector(".ink-3"), "a pass with no reads says what it read");
  }));

test("Steelman: a stage with no pass, no ledger item and no skip draws nothing, and a research step is no pass", () =>
  withSteelman({ stage: stage({ steps: [researchSteps.hash] }) }, (container) => {
    assertNone(container.querySelector('section[aria-label="Steelman"]'), "the steelman is drawn for research alone");
  }));
