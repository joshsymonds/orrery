import assert from "node:assert/strict";
import { test } from "node:test";

import { render } from "preact";
import { act } from "preact/test-utils";

import { DesignEndedBar, type DesignEndedBarProps } from "./designended";
import { at } from "./fixtures/clock";
import { assertNone, installTestDom, removeTestDom } from "./testdom";
import { turn } from "./testwait";

// now is 14:41, the fixtures' instant, and twoDays two days before it.
const now = Number(at("@14:41"));
const twoDays = Number(at("@-2d 14:41"));

// withBar renders the bar with the props given into a fresh container, runs check on it, and removes it.
async function withBar(props: Partial<DesignEndedBarProps>, check: (container: HTMLElement) => Promise<void> | void): Promise<void> {
  const window = installTestDom();
  const container = document.createElement("div");
  document.body.append(container);
  try {
    await act(() => {
      render(
        <DesignEndedBar slug="tide-alerts" standing="four contracts are proposed" endedAt={twoDays} now={now} onContinue={async () => {}} {...props} />,
        container,
      );
    });
    await check(container);
  } finally {
    await act(() => {
      render(null, container);
    });
    container.remove();
    await removeTestDom(window);
  }
}

// continueOf is the bar's primary button.
function continueOf(container: HTMLElement): HTMLButtonElement {
  const found = container.querySelector<HTMLButtonElement>(".design-ended button.btn.primary");
  assert.ok(found, "the bar's Continue is drawn");
  return found;
}

test("DesignEndedBar: it says the conversation ended and when, that the design is still open and how it stands, and offers to continue it", () =>
  withBar({}, (container) => {
    assert.equal(container.querySelector(".statebar .word")?.textContent, "ended");
    assert.equal(container.querySelector(".statebar .what")?.textContent, "· 2d ago");
    assert.equal(
      container.querySelector(".ended-lead")?.textContent,
      "This conversation has ended, and tide-alerts is still open: four contracts are proposed. Continue it in a new conversation, which starts with the design and its log.",
    );
    assert.equal(continueOf(container).textContent, "Continue in a new conversation");
  }));

test("DesignEndedBar: with the time it ended unknown it says only that it ended", () =>
  withBar({ endedAt: 0 }, (container) => {
    assertNone(container.querySelector(".statebar .what"), "an unknown end draws a time");
  }));

test("DesignEndedBar: Continue continues once, held while its call is out, and a refusal shows under it", async () => {
  let calls = 0;
  let release: () => void = () => {};
  await withBar(
    {
      onContinue: () => {
        calls += 1;
        return new Promise<void>((resolve) => {
          release = resolve;
        });
      },
    },
    async (container) => {
      await act(async () => {
        continueOf(container).click();
        await turn();
      });
      assert.equal(calls, 1);
      assert.equal(continueOf(container).disabled, true, "Continue is offered while its call is out");
      await act(async () => {
        release();
        await turn();
      });
      assert.equal(continueOf(container).disabled, false, "Continue is held once its call answered");
    },
  );
  await withBar({ onContinue: () => Promise.reject(new Error("the design has a conversation")) }, async (container) => {
    await act(async () => {
      continueOf(container).click();
      await turn();
    });
    assert.equal(container.querySelector(".steer-note.error")?.textContent, "the design has a conversation");
  });
  await withBar({ onContinue: () => Promise.reject(new Error("")) }, async (container) => {
    await act(async () => {
      continueOf(container).click();
      await turn();
    });
    assert.equal(container.querySelector(".steer-note.error")?.textContent, "The design was not continued. Nothing changed.");
  });
});
