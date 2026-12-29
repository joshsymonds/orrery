import assert from "node:assert/strict";
import { test } from "node:test";

import type { JSX } from "preact";
import { render } from "preact";
import { act } from "preact/test-utils";

import { Ask, AskLine } from "./ask";
import type { AskModel, AskOption } from "./askmodel";
import { Icon, type IconName } from "./glyphs";
import { assertNone, installTestDom, removeTestDom } from "./testdom";

type AskProps = Parameters<typeof Ask>[0];

// now is the instant every Ask in these tests is drawn at.
const now = 1_794_700_000;
const fourMinutes = 240;
const fiveDays = 5 * 86400;

const sessionOptions: AskOption[] = [
  { n: 1, name: "One query per week", does: "Join keepers in the week query.", answerable: true },
  { n: 2, name: "Cache keepers for the request", does: "Keeps the row code as it is.", answerable: true },
  { n: 3, name: "Paginate the page", does: "Twenty shifts a page.", answerable: true },
];

// sessionModel is a headless session's open question, which has waited four minutes and has an archive target.
function sessionModel(init: Partial<AskModel> = {}): AskModel {
  return {
    kind: "session",
    who: "tidepool · Why the roster page is slow",
    asked: now - fourMinutes,
    question: "Which fix should I make?",
    command: null,
    options: sessionOptions,
    putOff: false,
    archive: { kind: "headless", id: "s-1" },
    target: { kind: "headless", id: "s-1", requestId: "r-1", options: sessionOptions.map((option) => option.name) },
    ...init,
  };
}

function baseProps(init: Partial<AskProps>): AskProps {
  return {
    model: sessionModel(),
    now,
    phase: "open",
    picked: null,
    note: "",
    narrow: false,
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

async function withAsk(init: Partial<AskProps>, check: (container: HTMLElement) => Promise<void>): Promise<void> {
  return withTree(<Ask {...baseProps(init)} />, check);
}

// findButton returns the first button whose accessible name, or else its text, starts with text.
function findButton(root: ParentNode, text: string): HTMLButtonElement | undefined {
  return [...root.querySelectorAll<HTMLButtonElement>("button")].find((button) =>
    (button.getAttribute("aria-label") ?? button.textContent ?? "").startsWith(text),
  );
}

// press clicks the button that findButton finds for text, and fails when no button is drawn for it.
async function press(root: ParentNode, text: string): Promise<void> {
  const button = findButton(root, text);
  assert.ok(button, `a button "${text}" is drawn`);
  await act(() => {
    button.click();
  });
}

// options are the option cells of the question in order.
function options(root: ParentNode): HTMLElement[] {
  return [...root.querySelectorAll<HTMLElement>(".opts > .opt")];
}

// pickedOptions are the positions, from 0, of the options that hold the picked ring.
function pickedOptions(root: ParentNode): number[] {
  return options(root).flatMap((option, index) => (option.classList.contains("picked") ? [index] : []));
}

// clickOption clicks option n, counted from 1 as the keys number them.
async function clickOption(root: ParentNode, n: number): Promise<void> {
  const option = options(root)[n - 1];
  assert.ok(option, `option ${n} is drawn`);
  await act(() => {
    option.click();
  });
}

function textOf(root: ParentNode, selector: string): string | null {
  return root.querySelector(selector)?.textContent ?? null;
}

test("AskAnswer: the question's web address is drawn as a link, as the reader draws a reply", () =>
  withAsk({ model: sessionModel({ question: "Should I follow https://example.com/runbook first?" }) }, async (container) => {
    const link = container.querySelector<HTMLAnchorElement>(".ask .q a");
    assert.ok(link, "the address is not drawn as a link inside .ask .q");
    assert.equal(link.getAttribute("href"), "https://example.com/runbook");
    assert.equal(container.querySelector(".ask .q")?.textContent, "Should I follow https://example.com/runbook first?");
  }));

test("AskAnswer: a tap answers its own option once", () => {
  const answers: number[] = [];
  return withAsk(
    {
      onAnswer: (n) => {
        answers.push(n);
      },
    },
    async (container) => {
      assert.equal(options(container).length, 3, "the three options are not all drawn");
      await clickOption(container, 2);
      assert.deepEqual(answers, [2], "a tap on option 2 did not answer option 2 once");
    },
  );
});

test("AskAnswer: sending rings the pick, ignores presses, and draws no Not now or More", () => {
  const answers: number[] = [];
  return withAsk(
    {
      phase: "sending",
      picked: 2,
      onAnswer: (n) => {
        answers.push(n);
      },
      onNotNow: () => {},
      onDecline: () => {},
    },
    async (container) => {
      assert.deepEqual(pickedOptions(container), [1], "the picked option does not hold the ring");
      assert.equal(textOf(container, ".foot .inote"), "sending…");
      assert.equal(findButton(container, "Not now"), undefined, "Not now is drawn while sending");
      assert.equal(findButton(container, "More for this question"), undefined, "More is drawn while sending");
      await clickOption(container, 1);
      await clickOption(container, 3);
      assert.deepEqual(answers, [], "a press sent an answer while one was in flight");
    },
  );
});

test("AskAnswer: a refused answer draws its note under the options, and the options answer again", () => {
  const answers: number[] = [];
  return withAsk(
    {
      phase: "error",
      note: "Not answered: the question changed before your answer arrived. This is what it asks now.",
      onAnswer: (n) => {
        answers.push(n);
      },
    },
    async (container) => {
      assert.equal(
        textOf(container, ".inote.error"),
        "Not answered: the question changed before your answer arrived. This is what it asks now.",
      );
      await clickOption(container, 1);
      assert.deepEqual(answers, [1], "the Ask did not stay open after a refused answer");
    },
  );
});

test("AskAnswer: options have no key caps at either width", async () => {
  await withAsk({}, async (container) => {
    assertNone(container.querySelector("kbd"), "no option shortcuts");
  });
  await withAsk({ narrow: true }, async (container) => {
    assertNone(container.querySelector("kbd"), "a key cap is drawn under 760 px");
  });
});

test("AskAnswer: the answered line folds to one line, without a shortcut hint", async () => {
  await withTree(
    <AskLine name="One query per week" question="Which fix should I make?" />,
    async (container) => {
      assert.equal(textOf(container, ".ask.folded .lbl"), "You answered");
      assertNone(container.querySelector("kbd"), "no folded answer shortcut");
      assert.equal(textOf(container, ".ask.folded"), "You answeredOne query per week· Which fix should I make?");
    },
  );
});

test("NotNow: Not now and Bring it back call their callbacks", async () => {
  let notNows = 0;
  let backs = 0;
  await withAsk(
    {
      onNotNow: () => {
        notNows++;
      },
      onBringBack: () => {
        backs++;
      },
    },
    async (container) => {
      await press(container, "Not now");
      assert.equal(notNows, 1, "Not now did not call onNotNow once");
      assert.equal(backs, 0, "Not now called onBringBack");
    },
  );
  await withAsk(
    {
      model: sessionModel({ putOff: true }),
      onNotNow: () => {
        notNows++;
      },
      onBringBack: () => {
        backs++;
      },
    },
    async (container) => {
      await press(container, "Bring it back");
      assert.equal(backs, 1, "Bring it back did not call onBringBack once");
      assert.equal(notNows, 1, "Bring it back called onNotNow");
    },
  );
});

// iconPaths are the path data of the drawing in root, in order.
function iconPaths(root: ParentNode): string[] {
  return [...root.querySelectorAll("svg path")].map((path) => path.getAttribute("d") ?? "");
}

// buttonIcon is the drawing of the button that findButton finds for text.
function buttonIcon(root: ParentNode, text: string): string[] {
  const button = findButton(root, text);
  assert.ok(button, `a button "${text}" is drawn`);
  return iconPaths(button);
}

// glyphPaths is the drawing of a glyph as the web's Icon draws it, which a control's icon must match.
function glyphPaths(name: IconName): string[] {
  const drawing = document.createElement("div");
  render(<Icon name={name} />, drawing);
  return iconPaths(drawing);
}

test("NotNow: put off draws quiet with its asked age and no stale foot, and an open question draws its age", async () => {
  await withAsk({ model: sessionModel({ putOff: true }) }, async (container) => {
    assert.ok(container.querySelector(".ask.later"), "a put-off question is not drawn quiet");
    assert.equal(textOf(container, ".head .lbl"), "Put off");
    assert.equal(container.querySelectorAll(".age").length, 1, "a put-off question does not draw exactly one age");
    assert.equal(textOf(container, ".age"), "· 4m ago", "a put-off question does not draw its asked age");
  });
  await withAsk({ model: sessionModel({ putOff: true, asked: now - fiveDays }) }, async (container) => {
    assertNone(container.querySelector(".foot"), "a put-off question draws a stale foot at five days");
  });
  await withAsk({}, async (container) => {
    assertNone(container.querySelector(".ask.later"), "an open question is drawn quiet");
    assert.equal(textOf(container, ".head .lbl"), "Asks you");
    assert.equal(textOf(container, ".age"), "· 4m ago");
  });
});

test("NotNow: each control draws its icon: Not now the clock, Bring it back the retry, Archive this session the archive", async () => {
  await withAsk({ onNotNow: () => {} }, async (container) => {
    assert.deepEqual(buttonIcon(container, "Not now"), glyphPaths("clock"), "Not now does not draw the clock icon");
  });
  await withAsk({ model: sessionModel({ putOff: true }), onBringBack: () => {} }, async (container) => {
    assert.deepEqual(buttonIcon(container, "Bring it back"), glyphPaths("retry"), "Bring it back does not draw the retry icon");
  });
  await withAsk({ model: sessionModel({ asked: now - fiveDays }), onArchive: () => {} }, async (container) => {
    assert.deepEqual(
      buttonIcon(container, "Archive this session"),
      glyphPaths("archive"),
      "Archive this session does not draw the archive icon",
    );
  });
});

test("Decline: only inside More, a Sheet when narrow", async () => {
  let declines = 0;
  const onDecline = () => {
    declines++;
  };
  await withAsk({ onDecline }, async (container) => {
    assert.equal(findButton(container, "Decline and end the turn"), undefined, "Decline is drawn before More is pressed");
    await press(container, "More for this question");
    assertNone(container.querySelector("[role='dialog']"), "More at the desk is drawn as a Sheet");
    await press(container, "Decline and end the turn");
    assert.equal(declines, 1, "Decline did not call onDecline once");
  });
  declines = 0;
  await withAsk({ onDecline, narrow: true }, async (container) => {
    await press(container, "More for this question");
    const sheet = container.querySelector("[role='dialog']");
    assert.ok(sheet, "under 760 px More is not a Sheet");
    assert.ok(findButton(sheet, "Decline and end the turn"), "the Sheet does not hold Decline");
    await act(() => {
      findButton(sheet, "Decline and end the turn")?.click();
    });
    assert.equal(declines, 1, "Decline in the Sheet did not call onDecline once");
  });
});

test("Decline: its item is the danger item that denies the request", () =>
  withAsk({ onDecline: () => {} }, async (container) => {
    await press(container, "More for this question");
    const decline = findButton(container, "Decline and end the turn");
    assert.ok(decline, "More does not draw Decline");
    assert.equal(decline.className, "menu-item danger", "Decline is not the danger item");
    assert.equal(decline.querySelector(".sub")?.textContent, "denies the request", "Decline does not say it denies the request");
  }));

test("Decline: Archive this session only with an archive target", async () => {
  let archives = 0;
  await withAsk(
    {
      model: sessionModel({ asked: now - fiveDays }),
      onArchive: () => {
        archives++;
      },
    },
    async (container) => {
      assert.equal(textOf(container, ".foot .inote"), "Asked 5 days ago and still waiting.");
      await press(container, "Archive this session");
      assert.equal(archives, 1, "Archive this session did not call onArchive once");
    },
  );
  await withAsk(
    {
      model: sessionModel({ asked: now - fiveDays, archive: null }),
      onArchive: () => {
        archives++;
      },
    },
    async (container) => {
      assert.equal(findButton(container, "Archive this session"), undefined, "a pane with no session ID draws Archive");
      assert.equal(archives, 1);
    },
  );
});
