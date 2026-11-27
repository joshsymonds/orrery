import plainAssert from "node:assert";
import assert from "node:assert/strict";
import { inspect, isDeepStrictEqual } from "node:util";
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

// isDomNode reports whether value is a DOM node: an object with a numeric nodeType, a string nodeName and an
// isEqualNode method, as every happy-dom node has, whatever window made it. A plain object that only names a nodeType
// is no node.
function isDomNode(value: unknown): value is Node {
  if (typeof value !== "object" || value === null) {
    return false;
  }
  const node = value as { nodeType?: unknown; nodeName?: unknown; isEqualNode?: unknown };
  return typeof node.nodeType === "number" && typeof node.nodeName === "string" && typeof node.isEqualNode === "function";
}

// isPlainObject reports whether value is an object literal or one made with no prototype: the only objects, beside
// arrays, whose fields the guard walks.
function isPlainObject(value: unknown): value is Record<string, unknown> {
  if (typeof value !== "object" || value === null || Array.isArray(value)) {
    return false;
  }
  const proto = Object.getPrototypeOf(value) as unknown;
  return proto === Object.prototype || proto === null;
}

// holdsDomNode reports whether value is a DOM node, or an array or plain object that holds one at any depth. It walks
// only arrays and plain objects, never into a node or any other object, so it reads none of a DOM's graph, and it
// reads each container once, so a cycle ends it.
function holdsDomNode(value: unknown, seen = new Set<object>()): boolean {
  if (isDomNode(value)) {
    return true;
  }
  if (!Array.isArray(value) && !isPlainObject(value)) {
    return false;
  }
  if (seen.has(value)) {
    return false;
  }
  seen.add(value);
  const items: unknown[] = Array.isArray(value) ? value : Object.values(value);
  return items.some((item) => holdsDomNode(item, seen));
}

// shown returns value with each DOM node in it, at any depth of arrays and plain objects, replaced by describeNode's
// name for it, so util.inspect can format it without reading any node. A cycle is shown as [Circular].
function shown(value: unknown, seen = new Set<object>()): unknown {
  if (isDomNode(value)) {
    return describeNode(value);
  }
  if (!Array.isArray(value) && !isPlainObject(value)) {
    return value;
  }
  if (seen.has(value)) {
    return "[Circular]";
  }
  seen.add(value);
  if (Array.isArray(value)) {
    return value.map((item) => shown(item, seen));
  }
  return Object.fromEntries(Object.entries(value).map(([key, item]) => [key, shown(item, seen)]));
}

// deepSame reports whether actual and expected are deep-equal, as node:assert's deepStrictEqual, or deepEqual when
// loose, reads them, without formatting either: arrays by their length and items, plain objects by their own keys and
// values, and their prototypes when strict, two DOM nodes by isEqualNode, which compares their kind, names, attributes
// and children as a deep comparison of the same tree would, and any other value by Object.is when strict and == when
// loose, or, for another object, by util.isDeepStrictEqual. pairs holds the pairs already being compared, so a cycle
// reads as equal where it closes.
function deepSame(actual: unknown, expected: unknown, loose: boolean, pairs = new Map<object, object>()): boolean {
  if (isDomNode(actual) || isDomNode(expected)) {
    return isDomNode(actual) && isDomNode(expected) && actual.isEqualNode(expected);
  }
  const containers = (Array.isArray(actual) || isPlainObject(actual)) && (Array.isArray(expected) || isPlainObject(expected));
  if (!containers) {
    if (typeof actual === "object" && actual !== null && typeof expected === "object" && expected !== null) {
      return isDeepStrictEqual(actual, expected);
    }
    // node:assert's own deepEqual, outside node:assert/strict, compares primitives with ==.
    return loose ? actual == expected : Object.is(actual, expected);
  }
  const a = actual as object;
  const b = expected as object;
  if (pairs.get(a) === b) {
    return true;
  }
  pairs.set(a, b);
  if (Array.isArray(a) !== Array.isArray(b) || (!loose && Object.getPrototypeOf(a) !== Object.getPrototypeOf(b))) {
    return false;
  }
  const aKeys = Object.keys(a);
  const bKeys = Object.keys(b);
  if (aKeys.length !== bKeys.length || !aKeys.every((key) => Object.hasOwn(b, key))) {
    return false;
  }
  const av = a as Record<string, unknown>;
  const bv = b as Record<string, unknown>;
  return aKeys.every((key) => deepSame(av[key], bv[key], loose, pairs));
}

// A comparison of node:assert's equal family, made with no formatting: whether actual and expected pass it, and the
// operator its failure names.
interface NodeComparison {
  passes: (actual: unknown, expected: unknown) => boolean;
  operator: string;
}

// nodeComparisons returns the comparisons a node:assert module's equal family makes, by name, for loose when the module
// is node:assert and not node:assert/strict, whose equal is strictEqual and whose deepEqual is deepStrictEqual.
function nodeComparisons(loose: boolean): Record<string, NodeComparison> {
  const strictEqual = { passes: (a: unknown, b: unknown) => Object.is(a, b), operator: "strictEqual" };
  const notStrictEqual = { passes: (a: unknown, b: unknown) => !Object.is(a, b), operator: "notStrictEqual" };
  // node:assert's own equal and notEqual, outside node:assert/strict, compare with == and !=.
  const looseEqual = { passes: (a: unknown, b: unknown) => a == b, operator: "==" };
  const looseNotEqual = { passes: (a: unknown, b: unknown) => a != b, operator: "!=" };
  const deepStrict = { passes: (a: unknown, b: unknown) => deepSame(a, b, false), operator: "deepStrictEqual" };
  const notDeepStrict = { passes: (a: unknown, b: unknown) => !deepSame(a, b, false), operator: "notDeepStrictEqual" };
  const deepLoose = { passes: (a: unknown, b: unknown) => deepSame(a, b, true), operator: "deepEqual" };
  const notDeepLoose = { passes: (a: unknown, b: unknown) => !deepSame(a, b, true), operator: "notDeepEqual" };
  return {
    equal: loose ? looseEqual : strictEqual,
    notEqual: loose ? looseNotEqual : notStrictEqual,
    strictEqual,
    notStrictEqual,
    deepEqual: loose ? deepLoose : deepStrict,
    deepStrictEqual: deepStrict,
    notDeepEqual: loose ? notDeepLoose : notDeepStrict,
    notDeepStrictEqual: notDeepStrict,
  };
}

// guarded marks a node:assert module whose equal family guardNodeAsserts has wrapped.
const guarded = Symbol("orrery.guardNodeAsserts");

// An assert function of the equal family, as node:assert declares it.
type EqualFamily = (actual: unknown, expected: unknown, message?: string | Error) => void;

// guardNodeAsserts wraps the equal family of node:assert and node:assert/strict, once, so a call whose actual or
// expected value is a DOM node, or an array or plain object holding one, is decided here (nodeComparisons) and fails
// with a short message in which each node is named as describeNode names it. node:assert builds a failure's message
// with util.inspect at depth 1000, with getters on and custom inspection off, and a happy-dom node formatted that way
// walks its whole window and document until memory runs out: one failing assert.equal(div, null) took 2 GB in under two
// seconds, and a deepStrictEqual of [div] and [span] made a message of 2 million characters. A call with no DOM node is
// node:assert's own. Either way a failure's stack starts at the call, not in the wrapper, so whoever reads it is pointed
// at the test. The failure's actual and expected are the values with their nodes named, so a reporter that prints them
// formats no node either.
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
      const original = target[name] as EqualFamily;
      const wrapper: EqualFamily = (actual, expected, message) => {
        if (!holdsDomNode(actual) && !holdsDomNode(expected)) {
          try {
            original(actual, expected, message);
          } catch (error) {
            if (error instanceof Error) {
              Error.captureStackTrace(error, wrapper);
            }
            throw error;
          }
          return;
        }
        if (comparison.passes(actual, expected)) {
          return;
        }
        if (message instanceof Error) {
          throw message;
        }
        const got = shown(actual);
        const want = shown(expected);
        throw new assert.AssertionError({
          message: `${message ?? `assert.${name} failed`}: got ${inspect(got)}, want ${inspect(want)}`,
          actual: got,
          expected: want,
          operator: comparison.operator,
          stackStartFn: wrapper,
        });
      };
      target[name] = wrapper;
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
