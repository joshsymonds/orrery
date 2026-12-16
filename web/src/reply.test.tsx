import assert from "node:assert/strict";
import { test } from "node:test";

import { type JSX, render } from "preact";
import { act } from "preact/test-utils";

import { Reply } from "./reply";
import { assertNone, installTestDom, removeTestDom } from "./testdom";

// withReply renders the element into a fresh test DOM, runs the check on its container, and removes the DOM.
async function withReply(element: JSX.Element, check: (container: HTMLElement) => void): Promise<void> {
  const window = installTestDom();
  const container = document.createElement("div");
  try {
    render(element, container);
    check(container);
  } finally {
    render(null, container);
    await removeTestDom(window);
  }
}

test("Shapes: a reply draws its Markdown inside one reply element, with nothing around it", () =>
  withReply(<Reply text={"- one\n- two"} />, (container) => {
    const replies = container.querySelectorAll<HTMLElement>('[data-shape="reply"]');
    assert.equal(replies.length, 1, "the reply is one element");
    assert.equal(replies[0].className, "reply", "the element is the reply class and no other");
    assert.equal(replies[0].querySelectorAll(":scope > ul > li").length, 2, "its list is drawn inside it");
  }));

test("Shapes: a live reply draws its caret after its Markdown, inside the reply element", () =>
  withReply(<Reply text={"streamed text"} live />, (container) => {
    const reply = container.querySelector<HTMLElement>('[data-shape="reply"]');
    assert.ok(reply !== null, "the reply is drawn");
    assert.equal(reply.lastElementChild?.classList.contains("caret"), true, "the caret is the reply's last element");
    assert.equal(reply.querySelectorAll(".caret").length, 1, "one caret is drawn");
  }));

test("Shapes: a reply that is not live draws no caret", () =>
  withReply(<Reply text="finished text" />, (container) => {
    assertNone(container.querySelector(".caret"), "a finished reply has no caret");
  }));

test("Shapes: a reply marks each occurrence of its query, and the one at current as current", () => {
  const text = "one build, two build";
  // current is the offset in the text where the current match starts, so the second occurrence starts at its last one.
  return withReply(<Reply text={text} query="build" current={text.lastIndexOf("build")} />, (container) => {
    const marks = [...container.querySelectorAll("mark")];
    assert.equal(marks.length, 2, "each occurrence is a mark");
    assert.equal(marks[1].classList.contains("current"), true, "the second occurrence is the current match");
    assert.equal(marks[0].classList.contains("current"), false, "the first occurrence is not current");
  });
});

const flow = 'flowchart TB\n  A["First<br/>line"] <--> B[("SQLite")]';
const message = ["**Example**", "", "~~~mermaid", flow, "~~~", "", "~~~js", "  a < b", "~~~"].join("\n");

test("Copy buttons write the whole Markdown response and each block's own source", async () => {
  const window = installTestDom();
  const container = document.createElement("div");
  const copied: string[] = [];
  Object.defineProperty(window.navigator, "clipboard", {
    value: { writeText: async (text: string) => { copied.push(text); } },
  });
  try {
    render(<Reply text={message} />, container);
    const buttons = [...container.querySelectorAll<HTMLButtonElement>("button")];
    assert.deepEqual(buttons.map((b) => b.getAttribute("aria-label")), ["Copy response", "Copy diagram", "Copy code"]);
    for (const button of buttons) {
      assert.ok(button.querySelector("svg"));
      button.click();
    }
    await Promise.resolve();
    assert.deepEqual(copied, [message, flow, "  a < b"]);
  } finally {
    render(null, container);
    await removeTestDom(window);
  }
});

test("Copy uses just the requested source on denial and leaves later copy events alone", async () => {
  const window = installTestDom();
  const container = document.createElement("div");
  const writes: string[][] = [];
  Object.defineProperty(window.navigator, "clipboard", {
    value: { writeText: async () => { throw Error("denied"); } },
  });
  const copy = () => {
    const event = new Event("copy", {cancelable: true});
    Object.defineProperty(event, "clipboardData", {
      value: { setData: (type: string, text: string) => writes.push([type, text]) },
    });
    document.dispatchEvent(event);
    return event.defaultPrevented;
  };
  try {
    render(<Reply text={message} />, container);
    const button = container.querySelector<HTMLButtonElement>('[aria-label="Copy diagram"]')!;
    document.execCommand = command => command === "copy" && copy();
    await act(async () => { button.click(); });
    assert.equal(button.getAttribute("aria-label"), "Copied");
    assert.deepEqual(writes, [["text/plain", flow]]);
    assert.equal(copy(), false);

    document.execCommand = () => false;
    await act(async () => { button.click(); });
    assert.equal(button.querySelector('[role="status"]')?.textContent, "Copy failed");
    assert.equal(copy(), false);
    assert.equal(writes.length, 1);
  } finally {
    render(null, container);
    await removeTestDom(window);
  }
});

test("Mermaid stays isolated and searchable, with the source available while drawing", () =>
  withReply(<Reply text={message} />, (root) => {
    const frames = root.querySelectorAll("iframe");
    assert.equal(frames.length, 1);
    assert.equal(frames[0].getAttribute("sandbox"), "allow-scripts");
    assert.equal(frames[0].getAttribute("src"), "diagram.html");
    assert.equal(root.querySelector("pre code")?.textContent, flow);
  }));

test("Find reveals matching Mermaid source", () =>
  withReply(<Reply text={message} query="SQLite" />, (root) => {
    assertNone(root.querySelector("iframe"));
    assert.equal(root.querySelector("pre mark")?.textContent, "SQLite");
  }));

test("Find keeps offsets in blocks after a diagram", () =>
  withReply(<Reply text={message} query="a < b" current={"Example\n".length + flow.length + 3} />, (root) => {
    assert.ok(root.querySelector("iframe"));
    assert.equal(root.querySelector("mark.current")?.textContent, "a < b");
  }));

test("Live responses expose copy controls and wait for the final diagram", () =>
  withReply(<Reply text={message} live />, (root) => {
    assertNone(root.querySelector("iframe"));
    assert.equal(root.querySelectorAll("button.copy-source").length, 3);
  }));
