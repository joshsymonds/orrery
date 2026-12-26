import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { join } from "node:path";

// styleDeclaration is the value of property in style.css's rule for selector, with comments removed, or undefined when
// that rule does not set it. The rule is the one that opens a line with selector; a test fails, named, when there is none.
// The sheet is read from the repository root, where every check runs, since a test bundled elsewhere has no web/ beside it.
export function styleDeclaration(selector: string, property: string): string | undefined {
  const css = styleSheet();
  const escaped = selector.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
  const rule = css.match(new RegExp(`^${escaped} \\{([^}]*)\\}`, "m"));
  assert.ok(rule, `style.css has a ${selector} rule`);
  return rule[1]
    .split(";")
    .map((declaration) => declaration.trim())
    .find((declaration) => declaration.startsWith(`${property}:`))
    ?.slice(property.length + 1)
    .trim();
}

interface Rule {
  selectors: string[];
  declarations: Map<string, string>;
}

export function withoutComments(css: string): string {
  return css.replace(/\/\*[\s\S]*?\*\//g, "");
}

export function styleSheet(): string {
  return withoutComments(readFileSync(join(process.cwd(), "web/src/style.css"), "utf8"));
}

// Read leaf rules in source order, including those inside media and container queries.
export function rulesOf(css: string): Rule[] {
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

// Split a comment-free sheet at matching media or container blocks, keeping nested rules intact.
export function splitBlocks(css: string, opener: string): { bodies: string[]; outside: string } {
  const bodies: string[] = [];
  let outside = "";
  let cursor = 0;
  for (let from = css.indexOf(opener); from !== -1; from = css.indexOf(opener, cursor)) {
    outside += css.slice(cursor, from);
    const start = from + opener.length;
    cursor = start;
    let depth = 1;
    while (depth > 0 && cursor < css.length) {
      if (css[cursor] === "{") depth++;
      if (css[cursor] === "}") depth--;
      cursor++;
    }
    assert.equal(depth, 0, `Unclosed CSS block: ${opener}`);
    bodies.push(css.slice(start, cursor - 1));
  }
  return { bodies, outside: outside + css.slice(cursor) };
}

export function rulesUnder(css: string, query: string): Rule[] {
  return splitBlocks(css, `@media ${query} {`).bodies.flatMap(rulesOf);
}

// declaredValue is the value a property takes from the last rule that names the selector, or undefined when none does.
export function declaredValue(rules: Rule[], selector: string, property: string): string | undefined {
  let value: string | undefined;
  for (const rule of rules) {
    const declared = rule.declarations.get(property);
    if (declared !== undefined && rule.selectors.includes(selector)) {
      value = declared;
    }
  }
  return value;
}
