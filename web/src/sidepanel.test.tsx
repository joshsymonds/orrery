import assert from "node:assert/strict";
import { test } from "node:test";

import { type JSX, render } from "preact";

import { SidePanel } from "./sidepanel";
import { installTestDom, removeTestDom } from "./testdom";

// Each test's name carries the token SidePanel: the frame the Usage panel opens in beside the conversation. Round 6's lists
// of a conversation's sub-agents and shells opened in it too; round 8 holds each running thing open as a card instead
// (D11), which runningcard.test.tsx tests.

const href = "#/inbox";

async function withDom(element: JSX.Element, check: (container: HTMLElement) => void): Promise<void> {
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

test("SidePanel: the card takes the tone class it is given", () =>
  withDom(
    <SidePanel label="Usage" tone="attention" href={href} onClose={() => undefined}>
      <p>body</p>
    </SidePanel>,
    (container) => {
      const card = container.querySelector(".rcard");
      assert.ok(card?.classList.contains("attention"), "the card does not take the attention tone");
      assert.equal(card?.classList.contains("live"), false, "the card takes a tone it was not given");
    },
  ));

test("SidePanel: Open in a new window links to the href in a new window", () =>
  withDom(
    <SidePanel label="Usage" tone="quiet" href={href} onClose={() => undefined}>
      <p>body</p>
    </SidePanel>,
    (container) => {
      const link = container.querySelector<HTMLAnchorElement>('a[aria-label="Open in a new window"]');
      assert.ok(link !== null, "there is no Open in a new window link");
      assert.equal(link.getAttribute("href"), href);
      assert.equal(link.getAttribute("target"), "_blank");
      assert.ok(link.getAttribute("rel")?.includes("noopener"), "the link does not set rel noopener");
    },
  ));

test("SidePanel: Close the panel calls onClose", () => {
  let closed = 0;
  return withDom(
    <SidePanel label="Usage" tone="quiet" href={href} onClose={() => closed++}>
      <p>body</p>
    </SidePanel>,
    (container) => {
      const button = container.querySelector<HTMLButtonElement>('button[aria-label="Close the panel"]');
      assert.ok(button !== null, "there is no Close the panel button");
      assert.equal(button.getAttribute("title"), "Close  ]");
      button.click();
      assert.equal(closed, 1, "Close did not call onClose once");
    },
  );
});
