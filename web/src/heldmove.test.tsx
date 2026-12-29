import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";

import { render, type VNode } from "preact";

import { ConvoRow, type RunItem } from "./convorow";
import { sampleSlices } from "./fixtures/slices";
import { type HeldMove, type HeldThing, heldMove } from "./held";
import { HeldCard, type HeldPill, HeldSheet } from "./heldcard";
import { type Row, rowsFrom } from "./rows";
import { assertNone, installTestDom, removeTestDom } from "./testdom";
import { buildTree, type Convo } from "./tree";

// Each test's name carries the word PaneMotion. The move tests read the DOM the components draw; the CSS tests read
// style.css as text, with its comments removed. No test waits on the clock.

const noop = () => undefined;

const firstRun: HeldThing = { key: "running:one", convo: "convo:one" };
const secondRun: HeldThing = { key: "running:two", convo: "convo:one" };

test("PaneMotion heldMove gives open from null to a thing, and close from a thing to null", () => {
  assert.equal(heldMove(null, firstRun), "open", "null to a thing is open");
  assert.equal(heldMove(firstRun, null), "close", "a thing to null is close");
});

test("PaneMotion heldMove gives switch for two keys", () => {
  assert.equal(heldMove(firstRun, secondRun), "switch", "two keys are a switch");
});

test("PaneMotion heldMove gives \"\" for the same key, and for null to null", () => {
  assert.equal(heldMove(firstRun, { ...firstRun }), "", "the same key is no move");
  assert.equal(heldMove(null, null), "", "null to null is no move");
});

// withDom gives the check a container on a fresh DOM, and removes the container and the DOM however the check ends.
async function withDom(check: (container: HTMLElement) => void): Promise<void> {
  const window = installTestDom();
  const container = document.createElement("div");
  document.body.appendChild(container);
  try {
    check(container);
  } finally {
    render(null, container);
    container.remove();
    await removeTestDom(window);
  }
}

// one returns the first element under root that matches selector, which must be there.
function one(root: ParentNode, selector: string): HTMLElement {
  const found = root.querySelector<HTMLElement>(selector);
  assert.ok(found !== null, `no element matches ${selector}`);
  return found;
}

const moves: HeldMove[] = ["open", "switch", "close"];
const pill: HeldPill = { text: "running · 2:05", tone: "live" };

test("PaneMotion data-move HeldCard and HeldSheet carry their move, and none when it is empty", () =>
  withDom((container) => {
    for (const move of moves) {
      render(
        <HeldCard title="Explore · Find the caller" pill={pill} move={move} onFoldBack={noop}>
          <p>what it did</p>
        </HeldCard>,
        container,
      );
      assert.equal(one(container, ".held-card").getAttribute("data-move"), move, `the card carries ${move}`);

      render(
        <HeldSheet title="Explore · Find the caller" pill={pill} move={move} onClose={noop}>
          <p>what it did</p>
        </HeldSheet>,
        container,
      );
      assert.equal(one(container, ".held-sheet").getAttribute("data-move"), move, `the sheet carries ${move}`);
    }

    render(
      <HeldCard title="Explore · Find the caller" pill={pill} move="" onFoldBack={noop}>
        <p>what it did</p>
      </HeldCard>,
      container,
    );
    assertNone(container.querySelector("[data-move]"), "a card with no move carries no data-move");

    render(
      <HeldSheet title="Explore · Find the caller" pill={pill} move="" onClose={noop}>
        <p>what it did</p>
      </HeldSheet>,
      container,
    );
    assertNone(container.querySelector("[data-move]"), "a sheet with no move carries no data-move");
  }));

// The fixture tree of the inbox, as the page places it on the serving host. lampKey is the conversation the ConvoRow checks
// draw, and explore and dev the sub-agent and the shell running for it.
const tree = buildTree({
  rows: rowsFrom(sampleSlices.panes.panes, sampleSlices.sessions.sessions, sampleSlices.headless.sessions),
  host: sampleSlices.host.host,
  view: "inbox",
});
const lampKey = "pane:halyard:%11";
const explore: RunItem = { key: "running:t1", who: "Explore", what: "Find every caller of keeperFor", quiet: false };
const dev: RunItem = { key: "running:t2", who: "shell", what: "just dev", quiet: true };

// convoOf is the conversation the tree draws for the row key, which the fixtures must hold.
function convoOf(rowKey: string): Convo {
  const convo = tree.flatMap((project) => project.convos).find((candidate) => candidate.row.key === rowKey);
  if (convo === undefined) {
    throw new Error(`the fixture tree draws no conversation for ${rowKey}`);
  }
  return convo;
}

// callerRow draws the conversation's own row as the caller would, marked with its key so the test can find it.
function callerRow(row: Row): VNode {
  return <p class="caller" data-key={row.key} />;
}

// heldRun is the sub-agent, held open in the lamp's conversation.
const heldRun: HeldThing = { key: explore.key, convo: lampKey };

// drawConvo renders the conversation's ConvoRow with the sub-agent held and moved by move, runs check on the container, and removes
// the DOM again.
async function drawConvo(move: HeldMove, check: (container: HTMLElement) => void): Promise<void> {
  const window = installTestDom();
  const container = document.createElement("div");
  try {
    render(
      <ConvoRow
        convo={convoOf(lampKey)}
        renderRow={callerRow}
        onSelect={() => {}}
        held={heldRun}
        move={move}
        running={[explore, dev]}
      />,
      container,
    );
    check(container);
  } finally {
    render(null, container);
    await removeTestDom(window);
  }
}

test("PaneMotion data-move a held ConvoRow marks its tab, its conversation row and the open row with the move, and no other row", async () => {
  await drawConvo("switch", (container) => {
    assert.equal(one(container, ".convo-block").getAttribute("data-move"), "switch", "the held tab carries the move");
    assert.equal(one(container, '[data-held="convo"]').getAttribute("data-move"), "switch", "the held conversation row carries the move");
    assert.equal(
      one(container, `[data-key="${explore.key}"][data-held="open"]`).getAttribute("data-move"),
      "switch",
      "the open row carries the move",
    );
    assertNone(container.querySelector(`[data-key="${dev.key}"][data-move]`), "the row that is not held carries no data-move");
  });
  await drawConvo("", (container) => {
    assertNone(container.querySelector("[data-move]"), "a held ConvoRow with no move carries no data-move");
    one(container, `[data-key="${explore.key}"][data-held="open"]`);
  });
});

// Rule is one rule of the sheet: its selector, its declarations, and the at-rules it sits in, outermost first.
interface Rule {
  selector: string;
  body: string;
  within: string[];
}

// closeOf is the index of the brace that closes the block opened at open.
function closeOf(css: string, open: number): number {
  let depth = 0;
  for (let at = open; at < css.length; at++) {
    if (css[at] === "{") {
      depth++;
    } else if (css[at] === "}") {
      depth--;
      if (depth === 0) {
        return at;
      }
    }
  }
  throw new Error("style.css has a block that is not closed");
}

// rulesOf lists every rule in css, at any depth, with the at-rules around it.
function rulesOf(css: string, within: string[] = []): Rule[] {
  const rules: Rule[] = [];
  let head = "";
  let at = 0;
  while (at < css.length) {
    const char = css[at];
    if (char === ";") {
      head = "";
      at++;
    } else if (char === "{") {
      const close = closeOf(css, at);
      const body = css.slice(at + 1, close);
      const selector = head.trim();
      if (selector.startsWith("@")) {
        rules.push(...rulesOf(body, [...within, selector]));
      } else {
        rules.push({ selector, body, within });
      }
      head = "";
      at = close + 1;
    } else {
      head += char;
      at++;
    }
  }
  return rules;
}

const sheet = readFileSync(new URL("../src/style.css", import.meta.url), "utf8").replace(/\/\*[\s\S]*?\*\//g, "");
const rules = rulesOf(sheet);

// isMoving says whether a rule's declarations animate or transition.
function isMoving(body: string): boolean {
  return body.split(";").some((declaration) => /^\s*(animation|transition)(-[a-z-]+)?\s*:/.test(declaration));
}

// dataMoveRules are the rules that animate or transition a [data-move] selector. The pattern is the attribute itself, so the
// existing [data-moving] rule is not one of them.
const dataMoveRules = rules.filter((rule) => /\[data-move[=\]]/.test(rule.selector) && isMoving(rule.body));

const noPreference = "@media (prefers-reduced-motion: no-preference)";

test("PaneMotion motion: every rule that animates a [data-move] selector is inside the no-preference condition and names a --vada-move token", () => {
  assert.ok(dataMoveRules.length > 0, "style.css animates some [data-move] rule");
  for (const rule of dataMoveRules) {
    assert.ok(rule.within.includes(noPreference), `${rule.selector} is inside ${noPreference}`);
    assert.match(rule.body, /var\(--vada-move-[a-z]+\)/, `${rule.selector} names a --vada-move token`);
  }
});

// normalized is a selector with each run of whitespace made one space, since the sheet breaks its selector lines.
function normalized(selector: string): string {
  return selector.replace(/\s+/g, " ");
}

// animationOf is the value of a rule's animation declaration, or "" when it sets none.
function animationOf(rule: Rule): string {
  return rule.body.match(/(?:^|;)\s*animation:\s*([^;]+)/)?.[1].trim() ?? "";
}

// keyframesOf is the name of the keyframes a rule animates by, the first word of its animation.
function keyframesOf(rule: Rule): string {
  return animationOf(rule).split(" ")[0];
}

// animatedBy is the rules that animate by the keyframes name.
function animatedBy(name: string): Rule[] {
  return rules.filter((rule) => keyframesOf(rule) === name);
}

// ruleOf is the one animating rule whose selector, normalized, contains part.
function ruleOf(part: string): Rule {
  const found = rules.filter((rule) => normalized(rule.selector).includes(part) && isMoving(rule.body));
  assert.equal(found.length, 1, `style.css has one animating rule for ${part}`);
  return found[0];
}

// frameOf is the declarations of the frame at stop of the keyframes name, which the sheet must hold.
function frameOf(name: string, stop: string): string {
  const found = rules.find((rule) => rule.selector === stop && rule.within[rule.within.length - 1] === `@keyframes ${name}`);
  assert.ok(found !== undefined, `@keyframes ${name} has a ${stop} frame`);
  return found.body.trim();
}

// waitingRules are the rules that name var(--vada-delay-rise): the card's rise, the sheet's unfold, the chat's return and the necks'
// draw-back.
function waitingRules(): Rule[] {
  return rules.filter((rule) => rule.body.includes("var(--vada-delay-rise)"));
}

const cardRising = '.held-card:is([data-move="open"], [data-move="switch"]';
const cardFolding = '.held-card:is([data-move="close"], [data-move="leave"])';
const sheetUnfolding = '.held-sheet[data-move="open"]';
const sheetFolding = '.held-sheet:is([data-move="close"], [data-move="leave"])';

// lineAt is the clip of a card that is only a point on its spine at the open row's height: all six points at --held-aim.
const lineAt = Array(6)
  .fill(0)
  .map((_, index) => `${index === 0 || index === 5 ? "0" : "var(--vada-space-8)"} var(--held-aim, 0)`)
  .join(", ");
// whole is the clip of the whole card.
const whole = "0 0, 100% 0, 100% 100%, var(--vada-space-8) 100%, var(--vada-space-8) 100%, 0 100%";
// spineUp is the clip of the spine from the card's top down to the open row's height.
const spineUp = "0 0, var(--vada-space-8) 0, var(--vada-space-8) 0, var(--vada-space-8) 0, var(--vada-space-8) var(--held-aim, 0), 0 var(--held-aim, 0)";
// topBand is spineUp with the band across the card's top begun, at no height.
const topBand = "0 0, 100% 0, 100% 0, var(--vada-space-8) 0, var(--vada-space-8) var(--held-aim, 0), 0 var(--held-aim, 0)";

test("HeldMove motion: opening, a line runs from the open row up the card's spine to its top, then the card folds down from the top", () => {
  const unfold = ruleOf(cardRising);
  assert.equal(keyframesOf(unfold), "held-unfold", "the card opens by the held-unfold keyframes");
  assert.equal(frameOf("held-unfold", "from"), `clip-path: polygon(${lineAt});`, "it starts as a point on the spine at the row's height");
  assert.equal(frameOf("held-unfold", "25%"), `clip-path: polygon(${spineUp});`, "the line runs up the spine to the top");
  assert.equal(frameOf("held-unfold", "26%"), `clip-path: polygon(${topBand});`, "the band across the top begins");
  assert.equal(frameOf("held-unfold", "to"), `clip-path: polygon(${whole});`, "the band folds down to the foot");
});

test("HeldMove motion: the card opens on var(--vada-move-state) once the neck has grown, after var(--vada-delay-rise), for an open and a switch", () => {
  assert.equal(animationOf(ruleOf(cardRising)), "held-unfold var(--vada-move-state) var(--vada-delay-rise) backwards");
});

test("HeldMove motion: the neck grows out of its row on var(--vada-move-press), before the card opens", () => {
  const grow = animatedBy("neck-grow");
  assert.equal(grow.length, 1, "one rule grows the necks");
  assert.equal(animationOf(grow[0]), "neck-grow var(--vada-move-press)");
});

test("HeldMove motion: folding back, the card folds up into its top, then the line runs down the spine into the row, on var(--vada-move-press), before the neck draws back after var(--vada-delay-rise)", () => {
  const fold = ruleOf(cardFolding);
  assert.equal(animationOf(fold), "held-foldup var(--vada-move-press) both", "the card folds on the neck's beat, and holds its end");
  assert.equal(frameOf("held-foldup", "from"), `clip-path: polygon(${whole});`);
  assert.equal(frameOf("held-foldup", "74%"), `clip-path: polygon(${topBand});`, "the band has folded up into the top");
  assert.equal(frameOf("held-foldup", "75%"), `clip-path: polygon(${spineUp});`, "the spine is left");
  assert.equal(frameOf("held-foldup", "to"), `clip-path: polygon(${lineAt});`, "the line has run down into the row");
});

test("HeldMove motion: the necks draw back var(--vada-move-leave) after var(--vada-delay-rise), on the rows", () => {
  const draw = animatedBy("neck-draw");
  assert.equal(draw.length, 1, "one rule draws the necks back");
  const selector = normalized(draw[0].selector);
  assert.match(
    selector,
    /\.inbox [^,]*\.row\b.*?\[data-held\]:is\(\[data-move="close"\], \[data-move="leave"\]\)::before/,
    "the rows draw back",
  );
  assert.equal(animationOf(draw[0]), "neck-draw var(--vada-move-leave) var(--vada-delay-rise) both", "the draw-back waits for the card, then runs its own time");
});

test("HeldMove motion: the chat pushes over on var(--vada-move-press) as the card opens, on the neck's beat", () => {
  assert.equal(
    animationOf(ruleOf('.read.held[data-move="open"] > :is(.reader, .send)')),
    "chat-move var(--vada-move-press)",
    "the chat pushes over with the neck",
  );
});

test("HeldMove motion: the chat moves back on var(--vada-move-layout) after var(--vada-delay-rise) when the card folds back", () => {
  assert.equal(
    animationOf(ruleOf('.read[data-move="close"] > :is(.reader, .send)')),
    "chat-move var(--vada-move-layout) var(--vada-delay-rise) backwards",
    "the chat moves back on the layout's time, after the neck has begun to draw back",
  );
});

test("HeldMove motion: the sheet unfolds from scale(1, 0.15) and var(--vada-distance-rise) over var(--vada-move-rise) after var(--vada-delay-rise), solid at 30%", () => {
  const unfold = ruleOf(sheetUnfolding);
  assert.equal(animationOf(unfold), "sheet-unfold var(--vada-move-rise) var(--vada-delay-rise) backwards", "the sheet unfolds over the rise's time, after the delay");
  const from = frameOf("sheet-unfold", "from");
  assert.ok(from.includes("translateY(calc(-1 * var(--vada-distance-rise))) scale(1, 0.15)"), "the sheet starts scale(1, 0.15), var(--vada-distance-rise) up");
  assert.equal(frameOf("sheet-unfold", "30%"), "opacity: 1;", "the sheet is solid at 30%");
});

test("HeldMove motion: the sheet folds over var(--vada-move-fold), and is solid until 70% of the way out", () => {
  assert.equal(animationOf(ruleOf(sheetFolding)), "sheet-fold var(--vada-move-fold) both", "the sheet folds over the fold's time, and holds its end");
  assert.equal(frameOf("sheet-fold", "70%"), "opacity: 1;", "the sheet is solid at 70%");
  assert.ok(frameOf("sheet-fold", "to").includes("translateY(calc(-1 * var(--vada-distance-rise))) scale(1, 0.15)"), "the sheet folds up to scale(1, 0.15)");
});

test("HeldMove motion: every rule that waits for var(--vada-delay-rise) holds its first frame, with animation fill backwards or both", () => {
  const waiting = waitingRules();
  assert.deepEqual(
    waiting.map(keyframesOf).sort(),
    ["chat-move", "held-unfold", "neck-draw", "sheet-unfold"],
    "the card's unfold, the sheet's unfold, the chat's return and the necks' draw-back wait for the delay",
  );
  for (const rule of waiting) {
    assert.match(animationOf(rule), /\s(backwards|both)$/, `${rule.selector} holds its first frame through the delay`);
  }
});

test("HeldMove motion: every rule that waits for var(--vada-delay-rise) is inside prefers-reduced-motion: no-preference", () => {
  for (const rule of waitingRules()) {
    assert.ok(rule.within.includes(noPreference), `${rule.selector} is inside ${noPreference}`);
  }
});
