import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";

// A rule of style.css: the selectors of its list, and its declarations by property, in source order. Comments are cut
// first. A rule inside an @media block is read as its own rule.
interface Rule {
  selectors: string[];
  declarations: Map<string, string>;
}

function withoutComments(css: string): string {
  return css.replace(/\/\*[\s\S]*?\*\//g, "");
}

function rulesOf(css: string): Rule[] {
  const rules: Rule[] = [];
  for (const match of css.matchAll(/([^{}]+)\{([^{}]*)\}/g)) {
    const selectors = match[1]
      .split(",")
      .map((selector) => selector.trim().replace(/\s+/g, " "))
      .filter((selector) => selector !== "");
    const declarations = new Map<string, string>();
    for (const declaration of match[2].split(";")) {
      const colon = declaration.indexOf(":");
      if (colon > 0) {
        declarations.set(declaration.slice(0, colon).trim(), declaration.slice(colon + 1).trim());
      }
    }
    rules.push({ selectors, declarations });
  }
  return rules;
}

// rulesUnder is the rules inside every @media block of the query, such as "(width < 760px)", as the phone reads them.
function rulesUnder(css: string, query: string): Rule[] {
  const opener = `@media ${query} {`;
  const rules: Rule[] = [];
  let from = css.indexOf(opener);
  while (from !== -1) {
    const start = from + opener.length;
    let depth = 1;
    let end = start;
    while (depth > 0) {
      if (css[end] === "{") {
        depth += 1;
      } else if (css[end] === "}") {
        depth -= 1;
      }
      end += 1;
    }
    rules.push(...rulesOf(css.slice(start, end - 1)));
    from = css.indexOf(opener, end);
  }
  return rules;
}

// declaredValue is the value a property takes from the last rule that names the selector, or undefined when none does.
function declaredValue(rules: Rule[], selector: string, property: string): string | undefined {
  let value: string | undefined;
  for (const rule of rules) {
    const declared = rule.declarations.get(property);
    if (declared !== undefined && rule.selectors.includes(selector)) {
      value = declared;
    }
  }
  return value;
}

const css = withoutComments(readFileSync(new URL("../src/style.css", import.meta.url), "utf8"));
const rules = rulesOf(css);
const phone = rulesUnder(css, "(width < 760px)");

test("InboxStyle: a hidden inbox list is not drawn, as the author rule that sets .list's display would draw it", () => {
  assert.equal(declaredValue(rules, ".list[hidden]", "display"), "none");
});

test("AskStyle: a question's options take the Ask's own grid", () => {
  assert.equal(declaredValue(rules, ".ask .opt", "display"), "grid");
});

test("InboxStyle: at phone width the fold line takes the touch height", () => {
  assert.equal(declaredValue(phone, ".fold-line", "min-height"), "var(--o-size-control-touch)");
});

test("LineStyle: a refused call's line takes the bad role", () => {
  assert.equal(declaredValue(rules, ".inote.error", "color"), "var(--o-role-bad)");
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
  assert.equal(declaredValue(rules, ".project-name", "color"), "var(--o-role-place)");
  assert.equal(declaredValue(rules, ".project-name", "font"), "var(--o-type-body)");
  assert.equal(declaredValue(rules, ".project-name", "font-weight"), "var(--o-font-weight-bold)");
  assert.equal(css.includes(".dir-head .nm"), false, "the inbox's name has no rule of its own");
});

// outsidePhone is the stylesheet with its phone blocks cut out, so a desk value is never read from a phone rule.
function outsidePhone(sheet: string): string {
  const opener = "@media (width < 760px) {";
  let rest = sheet;
  let from = rest.indexOf(opener);
  while (from !== -1) {
    let depth = 1;
    let end = from + opener.length;
    while (depth > 0) {
      depth += rest[end] === "{" ? 1 : rest[end] === "}" ? -1 : 0;
      end += 1;
    }
    rest = rest.slice(0, from) + rest.slice(end);
    from = rest.indexOf(opener);
  }
  return rest;
}

test("TitleRow: at the desk a conversation's title is one step down the type scale from the title type: bold body", () => {
  const desk = rulesOf(outsidePhone(css));
  const here = ".convo-head > .title-row .crumb.here";
  assert.equal(declaredValue(desk, here, "font"), "var(--o-type-body)");
  assert.equal(declaredValue(desk, here, "font-weight"), "var(--o-font-weight-bold)");
});

test("TitleRow: the plain crumb rule yields to a crumb's own class, so a project crumb keeps the inbox's project-name look", () => {
  assert.equal(declaredValue(rules, ".crumb", "color"), undefined, "a bare .crumb rule would outrank .project-name by coming later");
  assert.equal(declaredValue(rules, ".crumb", "font"), undefined);
  assert.equal(declaredValue(rules, ":where(.crumb)", "color"), "var(--o-ink-2)");
  assert.equal(declaredValue(rules, ":where(.crumb)", "font"), "inherit");
});
