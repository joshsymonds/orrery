import assert from "node:assert/strict";
import { readdirSync, readFileSync } from "node:fs";
import { test } from "node:test";

import { parse } from "@babel/parser";

// No test under web/src hands a DOM node to node:assert's equal family. node:assert formats a failing assertion's actual
// and expected values with util.inspect at depth 1000 with getters on, and a happy-dom node formatted that way walks its
// whole window and document until memory runs out: one failing assert.equal(div, null) reaches 2 GB in under two
// seconds, so the assertion that should fail takes the host's memory instead. assertNone and assertSame in testdom.ts
// compare the same way and name a node by the start of its outerHTML; a boolean comparison such as el === null formats
// nothing. Each test file is parsed with @babel/parser, so strings, comments and JSX text never read as calls.

// equalFamily is the node:assert calls that format their actual and expected values when they fail.
const equalFamily = new Set(["equal", "strictEqual", "notEqual", "notStrictEqual", "deepEqual", "deepStrictEqual"]);

// The finding for one call, after its file and line.
function domAssertRule(call: string): string {
  return (
    `${call} compares a DOM node, which node:assert formats in full when it fails: ` +
    "use assertNone or assertSame from web/src/testdom.ts, or compare a boolean such as el === null"
  );
}

// An AST node, read structurally: every node has a type, and its child nodes are among its other fields.
interface AstNode {
  type: string;
  loc?: { start: { line: number } } | null;
  [field: string]: unknown;
}

// The fields of an AST node that hold no child node.
const notChildren = new Set(["loc", "start", "end", "range", "extra", "leadingComments", "trailingComments", "innerComments"]);

function isNode(value: unknown): value is AstNode {
  return typeof value === "object" && value !== null && typeof (value as { type?: unknown }).type === "string";
}

// children returns the child nodes of node, in field order.
function children(node: AstNode): AstNode[] {
  const found: AstNode[] = [];
  for (const [field, value] of Object.entries(node)) {
    if (notChildren.has(field)) {
      continue;
    }
    for (const item of Array.isArray(value) ? value : [value]) {
      if (isNode(item)) {
        found.push(item);
      }
    }
  }
  return found;
}

// isName reports whether node is the identifier name.
function isName(node: unknown, name: string): boolean {
  return isNode(node) && node.type === "Identifier" && node.name === name;
}

// memberName returns the name a non-computed member access reads, optional chaining included, or null when node is not
// one.
function memberName(node: unknown): string | null {
  if (!isNode(node) || (node.type !== "MemberExpression" && node.type !== "OptionalMemberExpression") || node.computed) {
    return null;
  }
  const property = node.property;
  return isNode(property) && property.type === "Identifier" ? (property.name as string) : null;
}

// withoutCasts returns node without the non-null assertions and casts that wrap it, as many as it has.
function withoutCasts(node: AstNode): AstNode {
  let inner = node;
  while (
    (inner.type === "TSNonNullExpression" || inner.type === "TSAsExpression" || inner.type === "TSSatisfiesExpression" ||
      inner.type === "TSTypeAssertion") &&
    isNode(inner.expression)
  ) {
    inner = inner.expression;
  }
  return inner;
}

// domValued reports whether an argument is a DOM node by its form: document.activeElement, or an expression that ends
// in a .querySelector(…) or .closest(…) call, optional chaining included, with any non-null assertion or cast ignored.
function domValued(argument: AstNode): boolean {
  const node = withoutCasts(argument);
  if (memberName(node) === "activeElement" && isName(node.object, "document")) {
    return true;
  }
  if (node.type !== "CallExpression" && node.type !== "OptionalCallExpression") {
    return false;
  }
  const callee = memberName(node.callee);
  return callee === "querySelector" || callee === "closest";
}

// equalFamilyCall returns the call's name, as assert.<name>, when node calls one of node:assert's equal family on
// assert itself, or null.
function equalFamilyCall(node: AstNode): string | null {
  if (node.type !== "CallExpression") {
    return null;
  }
  const callee = node.callee as AstNode;
  const name = memberName(callee);
  return name !== null && equalFamily.has(name) && isName(callee.object, "assert") ? `assert.${name}` : null;
}

// domAsserts returns a finding, `<file>:<line>: <rule>`, for each equal-family call in source whose actual or expected
// argument is a DOM node, in source order. A file that cannot be parsed is one finding naming the parse error.
function domAsserts(file: string, source: string): string[] {
  let program: AstNode;
  try {
    const plugins: ("typescript" | "jsx")[] = file.endsWith(".ts") ? ["typescript"] : ["typescript", "jsx"];
    program = parse(source, { sourceType: "module", plugins }).program as unknown as AstNode;
  } catch (error) {
    return [`${file}: cannot be parsed: ${error instanceof Error ? error.message : String(error)}`];
  }
  const findings: string[] = [];
  const pending: AstNode[] = [program];
  for (let node = pending.pop(); node !== undefined; node = pending.pop()) {
    pending.push(...children(node).reverse());
    const call = equalFamilyCall(node);
    const compared = call === null ? [] : (node.arguments as AstNode[]).slice(0, 2);
    if (call !== null && compared.some(domValued)) {
      findings.push(`${file}:${node.loc?.start.line ?? 0}: ${domAssertRule(call)}`);
    }
  }
  return findings;
}

// The test files under web/src, as paths relative to it.
function testFiles(src: URL): string[] {
  return readdirSync(src, { recursive: true, encoding: "utf8" })
    .filter((file) => /\.test\.(ts|tsx|js)$/.test(file))
    .sort();
}

test("no test under web/src hands a DOM node to node:assert's equal family", () => {
  const src = new URL("../src/", import.meta.url);
  const files = testFiles(src);
  assert.ok(files.includes("domassert.test.ts"), "the scan did not find this file under web/src");
  const findings = files.flatMap((file) => domAsserts(`web/src/${file}`, readFileSync(new URL(file, src), "utf8")));
  assert.deepEqual(findings, []);
});

// fixture is a test file whose one test holds line, as line 3.
function fixture(line: string): string {
  return `test("a", () => {\n  assert.ok(1);\n  ${line}\n});\n`;
}

test("an equal-family call is found by each form of DOM node it compares", () => {
  const cases: [string, string][] = [
    [`assert.equal(container.querySelector(".x"), null);`, "assert.equal"],
    [`assert.strictEqual(document.activeElement, box);`, "assert.strictEqual"],
    [`assert.notEqual(el.closest("li"), other, "moved");`, "assert.notEqual"],
    [`assert.deepEqual(null, root?.querySelector("a"));`, "assert.deepEqual"],
    [`assert.notStrictEqual(lineOf(c, "p")?.querySelector("b"), null);`, "assert.notStrictEqual"],
    [`assert.deepStrictEqual(c.querySelector("a")!, x);`, "assert.deepStrictEqual"],
    [`assert.equal(c.querySelector("a") as HTMLElement, x);`, "assert.equal"],
    [`assert.equal(c.querySelector("a")! as HTMLElement, x);`, "assert.equal"],
    [`assert.equal(c.querySelector("a") satisfies Element | null, x);`, "assert.equal"],
    [`assert.equal(document?.activeElement, box);`, "assert.equal"],
    ["assert.equal(c.querySelector(`[data-key=\"${key}\"]`), null);", "assert.equal"],
    [`assert.equal(\n    c.querySelector(".words"),\n    null,\n  );`, "assert.equal"],
    [`const row = <li>{String(assert.equal(c.querySelector("a"), null))}</li>;`, "assert.equal"],
  ];
  for (const [line, call] of cases) {
    assert.deepEqual(domAsserts("a.test.tsx", fixture(line)), [`a.test.tsx:3: ${domAssertRule(call)}`], line);
  }
});

test("a call that compares no DOM node, or that is no equal-family call on assert, is not found", () => {
  for (const line of [
    `assert.equal(container.querySelector(".x") === null, true);`,
    `assert.equal(document.activeElement === box, false);`,
    `assert.equal(container.querySelector(".x")?.textContent, "a");`,
    `assert.equal(el.closest("li")?.className, "row");`,
    `assert.equal(text, "a", container.querySelector(".x"));`,
    `assert.ok(container.querySelector(".x"));`,
    `assert.match(document.activeElement.id, /x/);`,
    `assertNone(container.querySelector(".x"));`,
    `assertSame(document.activeElement, box);`,
    `const text = "assert.equal(document.activeElement, box)";`,
    `// assert.equal(container.querySelector(".x"), null);`,
    `/* assert.equal(container.querySelector(".x"), null); */`,
    `const row = <li>assert.equal(document.activeElement, box)</li>;`,
    `assert.equal(querySelector(".x"), null);`,
    `assert.equal(c["querySelector"](".x"), null);`,
    `other.assert.equal(document.activeElement, box);`,
    `assert.equal(win.document.activeElement, box);`,
  ]) {
    assert.deepEqual(domAsserts("a.test.tsx", fixture(line)), [], line);
  }
});

test("a .ts file is parsed without JSX, so an angle-bracket cast reads as a cast", () => {
  const source = fixture(`assert.equal(<HTMLElement>c.querySelector("a"), x);`);
  assert.deepEqual(domAsserts("a.test.ts", source), [`a.test.ts:3: ${domAssertRule("assert.equal")}`]);
});

test("every DOM assert of a file is found, by its own line", () => {
  const source = fixture(`assert.equal(c.querySelector("a"), null);\n  assert.equal(document.activeElement, box);`);
  assert.deepEqual(domAsserts("a.test.tsx", source), [
    `a.test.tsx:3: ${domAssertRule("assert.equal")}`,
    `a.test.tsx:4: ${domAssertRule("assert.equal")}`,
  ]);
});

test("a test file that cannot be parsed is a finding", () => {
  const [finding, ...rest] = domAsserts("a.test.tsx", `test("a", () => {`);
  assert.deepEqual(rest, []);
  assert.match(finding ?? "", /^a\.test\.tsx: cannot be parsed: /);
});

