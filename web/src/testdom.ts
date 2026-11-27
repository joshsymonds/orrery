import plainAssert from "node:assert";
import assert from "node:assert/strict";
import { Window } from "happy-dom";

const globalNames = [
  "window",
  "document",
  "Node",
  "Element",
  "HTMLElement",
  "Event",
  "KeyboardEvent",
  "ResizeObserver",
] as const;

// installTestDom makes a fresh happy-dom window the global DOM for a component test and returns it. It also guards
// node:assert's equal family against DOM nodes (guardNodeAsserts), so a failing assert handed a node prints a short
// message instead of walking the whole window and document until memory runs out.
export function installTestDom(): Window {
  guardNodeAsserts();
  const window = new Window({ url: "https://orrery.test/" });
  const target = globalThis as unknown as Record<string, unknown>;
  target.window = window;
  target.document = window.document;
  target.Node = window.Node;
  target.Element = window.Element;
  target.HTMLElement = window.HTMLElement;
  target.Event = window.Event;
  target.KeyboardEvent = window.KeyboardEvent;
  target.ResizeObserver = window.ResizeObserver;
  return window;
}

// removeTestDom removes the globals installTestDom set, while they are still this window's, and closes the window. A
// removal that comes late, once the next test has installed its own DOM, leaves that DOM in place.
export async function removeTestDom(window: Window): Promise<void> {
  const target = globalThis as unknown as Record<string, unknown>;
  if (target.window === window) {
    for (const name of globalNames) {
      delete target[name];
    }
  }
  await window.close();
}

// teardownOnce returns the function that runs teardown once, which signal, the test's own, also runs when it aborts.
// node:test aborts a test's signal when the test times out, and starts the next test without waiting for the timed-out
// one's body, so a page that waits for its own end to stop would run on into the next test, and its removed DOM would
// fail that test in its place. Run on the abort, the teardown stops the page before the next test starts, and the
// timed-out test's own call later finds it done.
export function teardownOnce(signal: AbortSignal, teardown: () => Promise<void>): () => Promise<void> {
  let done: Promise<void> | null = null;
  const run = (): Promise<void> => {
    if (done === null) {
      signal.removeEventListener("abort", onAbort);
      done = teardown();
    }
    return done;
  };
  const onAbort = () => {
    void run();
  };
  if (signal.aborted) {
    void run();
  } else {
    signal.addEventListener("abort", onAbort, { once: true });
  }
  return run;
}

// nodeShownChars is how many characters of an element's outerHTML a failing assertion shows.
const nodeShownChars = 200;

// describeNode returns how a failing assertion names value: an element by the first nodeShownChars characters of its
// outerHTML, any other DOM node by its node name and the first nodeShownChars characters of its text, and anything else
// as String gives it. node:assert formats a failing assertion's values with util.inspect at
// depth 1000 with getters on, and a happy-dom node formatted that way walks its window and document until memory runs
// out, so a test never hands a node to node:assert's equal family: it uses assertNone or assertSame, which name the node
// this way.
export function describeNode(value: unknown): string {
  if (typeof value === "object" && value !== null && "outerHTML" in value && typeof value.outerHTML === "string") {
    return value.outerHTML.slice(0, nodeShownChars);
  }
  if (isDomNode(value)) {
    const node = value as { nodeName: string; textContent?: string | null };
    return `${node.nodeName} ${JSON.stringify((node.textContent ?? "").slice(0, nodeShownChars))}`;
  }
  return String(value);
}

// isDomNode reports whether value is a DOM node: an object with a numeric nodeType and a string nodeName, as every
// happy-dom node has, whatever window made it.
function isDomNode(value: unknown): boolean {
  if (typeof value !== "object" || value === null) {
    return false;
  }
  const node = value as { nodeType?: unknown; nodeName?: unknown };
  return typeof node.nodeType === "number" && typeof node.nodeName === "string";
}

// A comparison of node:assert's equal family: whether actual and expected pass it, and the operator its failure names.
interface NodeComparison {
  passes: (actual: unknown, expected: unknown) => boolean;
  operator: string;
}

// sameNode is how a deep comparison reads a DOM node: a node is deep-equal only to itself, since its fields hold its
// whole window.
const sameNode = (actual: unknown, expected: unknown): boolean => Object.is(actual, expected);

// nodeComparisons returns the comparisons a node:assert module's equal family makes, by name, for loose when the module
// is node:assert and not node:assert/strict, whose equal is strictEqual.
function nodeComparisons(loose: boolean): Record<string, NodeComparison> {
  const strictEqual = { passes: sameNode, operator: "strictEqual" };
  const notStrictEqual = { passes: (a: unknown, b: unknown) => !Object.is(a, b), operator: "notStrictEqual" };
  // node:assert's own equal and notEqual, outside node:assert/strict, compare with == and !=.
  const looseEqual = { passes: (a: unknown, b: unknown) => a == b, operator: "==" };
  const looseNotEqual = { passes: (a: unknown, b: unknown) => a != b, operator: "!=" };
  return {
    equal: loose ? looseEqual : strictEqual,
    notEqual: loose ? looseNotEqual : notStrictEqual,
    strictEqual,
    notStrictEqual,
    deepEqual: { passes: sameNode, operator: "deepEqual" },
    deepStrictEqual: { passes: sameNode, operator: "deepStrictEqual" },
    notDeepEqual: { passes: (a: unknown, b: unknown) => !sameNode(a, b), operator: "notDeepEqual" },
    notDeepStrictEqual: { passes: (a: unknown, b: unknown) => !sameNode(a, b), operator: "notDeepStrictEqual" },
  };
}

// guarded marks a node:assert module whose equal family guardNodeAsserts has wrapped.
const guarded = Symbol("orrery.guardNodeAsserts");

// guardNodeAsserts wraps the equal family of node:assert and node:assert/strict, once, so a call with a DOM node as its
// actual or expected value is decided here and fails with a short message naming each value as describeNode does.
// node:assert builds a failure's message with util.inspect at depth 1000, with getters on and custom inspection off, and
// a happy-dom node formatted that way walks its whole window and document until memory runs out: one failing
// assert.equal(div, null) took 2 GB in under two seconds. A call with no DOM node is node:assert's own. A deep
// comparison of a node is identity. The failure's actual and expected are those descriptions, so a reporter that
// prints them formats no node either.
export function guardNodeAsserts(): void {
  for (const [module, loose] of [
    [plainAssert, true],
    [assert, false],
  ] as const) {
    const target = module as unknown as Record<string | symbol, unknown>;
    if (target[guarded] === true) {
      continue;
    }
    target[guarded] = true;
    for (const [name, comparison] of Object.entries(nodeComparisons(loose))) {
      const original = target[name] as (actual: unknown, expected: unknown, message?: string | Error) => void;
      target[name] = (actual: unknown, expected: unknown, message?: string | Error): void => {
        if (!isDomNode(actual) && !isDomNode(expected)) {
          original(actual, expected, message);
          return;
        }
        if (comparison.passes(actual, expected)) {
          return;
        }
        if (message instanceof Error) {
          throw message;
        }
        const got = describeNode(actual);
        const want = describeNode(expected);
        throw new assert.AssertionError({
          message: `${message ?? `assert.${name} failed`}: got ${got}, want ${want}`,
          actual: got,
          expected: want,
          operator: comparison.operator,
        });
      };
    }
  }
}

// assertNone fails unless found, the result of a querySelector or closest, is null: the selector matched nothing. It
// fails exactly when assert.equal(found, null) fails, undefined included, and its message names what was found by
// describeNode.
export function assertNone(found: Element | null | undefined, message = "expected no element"): void {
  if (found !== null) {
    assert.fail(`${message}: found ${describeNode(found)}`);
  }
}

// assertSame fails unless actual is expected, by Object.is, as assert.equal does. Its message names both by
// describeNode.
export function assertSame(actual: unknown, expected: unknown, message = "expected the same element"): void {
  if (!Object.is(actual, expected)) {
    assert.fail(`${message}: got ${describeNode(actual)}, want ${describeNode(expected)}`);
  }
}
