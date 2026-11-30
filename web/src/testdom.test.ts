import assert from "node:assert/strict";
import { test } from "node:test";

import { assertNone, assertSame, describeNode, installTestDom, removeTestDom } from "./testdom";

// withDom runs body with a fresh test DOM installed, and removes it after.
async function withDom(body: (document: Document) => void): Promise<void> {
  const window = installTestDom();
  try {
    body(window.document as unknown as Document);
  } finally {
    await removeTestDom(window);
  }
}

// failureOf returns the message of the AssertionError run throws, and fails when it throws none.
function failureOf(run: () => void): string {
  try {
    run();
  } catch (error) {
    assert.ok(error instanceof assert.AssertionError, "the failure is an AssertionError");
    return error.message;
  }
  assert.fail("expected an assertion failure");
}

test("describeNode names an element by the first 200 characters of its outerHTML", () =>
  withDom((document) => {
    const div = document.createElement("div");
    div.className = "calls";
    div.textContent = "x".repeat(500);
    const shown = describeNode(div);
    assert.equal(shown.length, 200);
    assert.equal(shown.startsWith('<div class="calls">xxx'), true);
    assert.equal(describeNode(null), "null");
    assert.equal(describeNode(undefined), "undefined");
  }));

test("assertNone passes on null and fails on an element, naming it without formatting the node", () =>
  withDom((document) => {
    const container = document.createElement("section");
    container.innerHTML = '<button class="fold calls running">3 calls</button>';
    document.body.appendChild(container);
    assertNone(container.querySelector(".missing"));
    const message = failureOf(() => assertNone(container.querySelector(".calls"), "no call line is drawn"));
    assert.equal(message, 'no call line is drawn: found <button class="fold calls running">3 calls</button>');
  }));

test("assertNone fails on undefined, as assert.equal(found, null) does", () => {
  const message = failureOf(() => assertNone(undefined));
  assert.equal(message, "expected no element: found undefined");
});

test("assertSame passes on the same element and fails on another, naming both", () =>
  withDom((document) => {
    const first = document.createElement("li");
    first.textContent = "one";
    const second = document.createElement("li");
    second.textContent = "two";
    document.body.append(first, second);
    assertSame(first, first);
    assertSame(null, null);
    const message = failureOf(() => assertSame(second, first, "the head opens the queue"));
    assert.equal(message, "the head opens the queue: got <li>two</li>, want <li>one</li>");
    assert.equal(failureOf(() => assertSame(null, first)), "expected the same element: got null, want <li>one</li>");
  }));

test("a failing node:assert call handed a DOM node prints a short message, not the whole window", () =>
  withDom((document) => {
    const row = document.createElement("div");
    row.className = "row";
    row.textContent = "x".repeat(1000);
    document.body.append(row);
    // The node goes through a name, so domassert.test.ts's lint, which reads the call's form, lets this one through.
    const found = document.querySelector(".row");
    const message = failureOf(() => assert.equal(found, null));
    assert.ok(message.includes('<div class="row">'), `the message names the element: ${message.slice(0, 300)}`);
    assert.ok(message.length < 1000, `the message is short, ${message.length} characters`);
    const text = failureOf(() => assert.deepEqual(row.firstChild, null));
    assert.ok(text.includes("#text"), `a text node is named by its node name: ${text.slice(0, 300)}`);
    assert.ok(text.length < 1000, `a text node's message is short, ${text.length} characters`);
    assert.doesNotThrow(() => assert.equal(found, row), "a passing call with a node passes");
    assert.equal(failureOf(() => assert.equal(1, 2)).includes("got"), false, "a call with no node is node:assert's own");
  }));

test("a deep comparison of arrays and objects holding DOM nodes fails short and compares nodes by isEqualNode", () =>
  withDom((document) => {
    const div = document.createElement("div");
    div.textContent = "x".repeat(1000);
    const span = document.createElement("span");
    document.body.append(div, span);
    const message = failureOf(() => assert.deepStrictEqual([div], [span]));
    assert.ok(message.includes("<div>") && message.includes("<span>"), `the message names both: ${message.slice(0, 300)}`);
    assert.ok(message.length < 1000, `the message is short, ${message.length} characters`);
    const nested = failureOf(() => assert.deepStrictEqual({ rows: [{ cell: div }] }, { rows: [{ cell: span }] }));
    assert.ok(nested.length < 1000, `a nested node's message is short, ${nested.length} characters`);
    const a = document.createElement("p");
    a.className = "same";
    const b = document.createElement("p");
    b.className = "same";
    assert.doesNotThrow(() => assert.deepStrictEqual([a], [b]), "equal-looking nodes are deep-equal, by isEqualNode");
    b.className = "other";
    assert.ok(failureOf(() => assert.deepStrictEqual([a], [b])).length < 1000, "nodes that differ fail, short");
    assert.doesNotThrow(
      () => assert.deepStrictEqual({ nodeType: 1, nodeName: "P" }, { nodeType: 1, nodeName: "P" }),
      "an object literal that only names a nodeType is compared as node:assert compares it",
    );
  }));

// callSite fails run, an equal-family call this function makes, and returns the first frame of the failure's stack.
function callSite(run: () => void): string {
  try {
    run();
  } catch (error) {
    assert.ok(error instanceof Error, "the failure is an Error");
    return (error.stack ?? "").split("\n").find((line) => line.trimStart().startsWith("at ")) ?? "";
  }
  assert.fail("expected an assertion failure");
}

test("a guarded assert's failure starts its stack at the call, not in the guard", () =>
  withDom((document) => {
    const div = document.createElement("div");
    // Each call is made in a function of its own name, so the stack's first frame names that function.
    function failsOnANode(): void {
      assert.equal(div, null);
    }
    function failsWithNoNode(): void {
      assert.equal(1, 2);
    }
    assert.ok(callSite(failsOnANode).includes("failsOnANode"), `the first frame is the call: ${callSite(failsOnANode)}`);
    assert.ok(
      callSite(failsWithNoNode).includes("failsWithNoNode"),
      `the first frame of node:assert's own failure is the call: ${callSite(failsWithNoNode)}`,
    );
  }));
