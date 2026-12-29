import assert from "node:assert/strict";
import { test } from "node:test";

import { declaredValue, rulesOf, splitBlocks, styleSheet } from "./teststyle";

const css = styleSheet();
const rules = rulesOf(css);
const phoneBlocks = splitBlocks(css, "@media (width < 760px) {");
const phone = phoneBlocks.bodies.flatMap(rulesOf);

test("InboxStyle: a hidden inbox list is not drawn, as the author rule that sets .list's display would draw it", () => {
  assert.equal(declaredValue(rules, ".list[hidden]", "display"), "none");
});

test("AskStyle: a question's options take the Ask's own grid", () => {
  assert.equal(declaredValue(rules, ".ask .opt", "display"), "grid");
});

test("InboxStyle: at phone width the fold line takes the touch height", () => {
  assert.equal(declaredValue(phone, ".fold-line", "min-height"), "var(--vada-size-control-touch)");
});

test("LineStyle: a refused call's line takes the bad role", () => {
  assert.equal(declaredValue(rules, ".inote.error", "color"), "var(--vada-role-bad)");
});

test("TitleRow: the row's first line never wraps: back, crumbs, state and commands share it", () => {
  assert.equal(declaredValue(rules, ".title-row", "display"), "grid");
  assert.equal(declaredValue(rules, ".title-row", "flex-wrap"), undefined, "the row does not wrap its parts onto lines of their own");
  assert.equal(declaredValue(rules, ".title-row .line1", "display"), "flex");
  assert.equal(declaredValue(rules, ".title-row .line1", "flex-wrap"), undefined);
  assert.equal(declaredValue(rules, ".title-row .line1", "min-width"), "0");
});

test("TitleRow: the page crumb ellipsizes on its line at the desk, so the commands at the row's end stay in view", () => {
  assert.equal(declaredValue(rules, ".title-row .crumbs", "display"), "flex");
  assert.equal(declaredValue(rules, ".title-row .crumbs", "min-width"), "0");
  assert.equal(declaredValue(rules, ".title-row .crumbs", "overflow"), "hidden");
  assert.equal(declaredValue(rules, ".title-row .crumb", "flex"), "none");
  const here = ".title-row .crumb.here";
  assert.equal(declaredValue(rules, here, "flex"), "0 1 auto");
  assert.equal(declaredValue(rules, here, "min-width"), "0");
  assert.equal(declaredValue(rules, here, "overflow"), "hidden");
  assert.equal(declaredValue(rules, here, "text-overflow"), "ellipsis");
  assert.equal(declaredValue(rules, ".title-row .acts", "flex"), "none");
  assert.equal(declaredValue(rules, ".title-row .acts", "margin-left"), "auto");
});

test("TitleRow: at phone width a conversation's title wraps to two lines and is cut there", () => {
  const here = ".convo-head > .title-row .crumb.here";
  assert.equal(declaredValue(phone, here, "-webkit-line-clamp"), "2");
  assert.equal(declaredValue(phone, here, "white-space"), "normal");
  assert.equal(declaredValue(phone, here, "overflow"), "hidden");
  assert.equal(declaredValue(phone, here, "min-width"), "0");
});

test("TitleRow: no rule is left for the mark and count the title row no longer draws", () => {
  assert.equal(css.includes("mark-crumb"), false);
});

test("TitleRow: a project's name, in the inbox and in a title row, takes one class: bold body type in the place colour", () => {
  assert.equal(declaredValue(rules, ".project-name", "color"), "var(--vada-role-place)");
  assert.equal(declaredValue(rules, ".project-name", "font"), "var(--vada-type-body)");
  assert.equal(declaredValue(rules, ".project-name", "font-weight"), "var(--vada-font-weight-bold)");
  assert.equal(css.includes(".dir-head .nm"), false, "the inbox's name has no rule of its own");
});

test("TitleRow: at the desk a conversation's title is one step down the type scale from the title type: bold body", () => {
  const desk = rulesOf(phoneBlocks.outside);
  const here = ".convo-head > .title-row .crumb.here";
  assert.equal(declaredValue(desk, here, "font"), "var(--vada-type-body)");
  assert.equal(declaredValue(desk, here, "font-weight"), "var(--vada-font-weight-bold)");
});

test("TitleRow: the plain crumb rule yields to a crumb's own class, so a project crumb keeps the inbox's project-name look", () => {
  assert.equal(declaredValue(rules, ".crumb", "color"), undefined, "a bare .crumb rule would outrank .project-name by coming later");
  assert.equal(declaredValue(rules, ".crumb", "font"), undefined);
  assert.equal(declaredValue(rules, ":where(.crumb)", "color"), "var(--vada-ink-2)");
  assert.equal(declaredValue(rules, ":where(.crumb)", "font"), "inherit");
});
