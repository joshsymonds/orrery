import assert from "node:assert/strict";
import { test } from "node:test";

import { type VNode, render } from "preact";
import { act } from "preact/test-utils";

import { ByMark, IdChip, WhoTag } from "./designmarks";
import { whereOfLog, whoOf } from "./stagewho";
import { assertNone, installTestDom, removeTestDom } from "./testdom";

// drawn renders node into a fresh container, runs check on it, and removes it.
async function drawn(node: VNode, check: (container: HTMLElement) => void): Promise<void> {
  const window = installTestDom();
  const container = document.createElement("div");
  document.body.append(container);
  try {
    await act(() => {
      render(node, container);
    });
    check(container);
  } finally {
    await act(() => {
      render(null, container);
    });
    container.remove();
    await removeTestDom(window);
  }
}

test("Marks: whoOf names a log line's and a stage call's maker kinds as you, the Director or orreryd", () => {
  assert.deepEqual(
    ["owner", "owner_serve", "owner_conversation", "conversation", "orreryd", "something new"].map(whoOf),
    ["you", "you", "you", "director", "orreryd", "orreryd"],
  );
});

test("Marks: whereOfLog says where the owner said a line: in the conversation from a session, in Orrery with none", () => {
  assert.equal(whereOfLog("owner", "a-session"), "in the conversation");
  assert.equal(whereOfLog("owner", ""), "in Orrery");
  assert.equal(whereOfLog("conversation", "a-session"), "", "a line the owner did not make says where");
  assert.equal(whereOfLog("orreryd", ""), "");
});

test("Marks: a WhoTag draws its maker's name with the maker's look, one shape for all three", async () => {
  for (const [who, name] of [
    ["you", "you"],
    ["director", "the Director"],
    ["orreryd", "orreryd"],
  ] as const) {
    await drawn(<WhoTag who={who} />, (container) => {
      const tag = container.querySelector(".whotag");
      assert.equal(tag?.textContent, name, `the ${who} tag does not name its maker`);
      assert.ok(tag?.classList.contains(who), `the ${who} tag does not carry its maker's look`);
      assert.ok(tag?.querySelector("svg.icon") !== null, `the ${who} tag has no icon`);
    });
  }
});

test("Marks: a ByMark says the verb, the maker and when, then your words quoted, or the Director's reason plain on its tint", async () => {
  await drawn(<ByMark who="you" verb="Chosen" at="13:31" reason="Yes, the sender." />, (container) => {
    const mark = container.querySelector(".bymark");
    assert.equal(mark?.textContent, "Chosen by you · 13:31");
    assert.ok(mark?.classList.contains("you"), "your mark is not quiet");
    assert.equal(container.querySelector(".bymark-why")?.textContent, "“Yes, the sender.”", "your words are not quoted");
  });
  await drawn(<ByMark who="director" verb="Adopted" at="14:20" reason="It needs only the text changed." />, (container) => {
    const mark = container.querySelector(".bymark");
    assert.equal(mark?.textContent, "Adopted by the Director · 14:20");
    assert.ok(mark?.classList.contains("convo"), "the Director's mark is not in the engine's colour");
    assert.equal(container.querySelector(".bymark-why")?.textContent, "It needs only the text changed.");
  });
  await drawn(<ByMark who="you" verb="Delegated" />, (container) => {
    assert.equal(container.querySelector(".bymark")?.textContent, "Delegated by you", "a mark with no time draws one");
    assertNone(container.querySelector(".bymark-why"), "a mark with no reason draws one");
  });
});

test("Marks: an IdChip draws its id with its kind, the id's first letter", async () => {
  await drawn(<IdChip id="Q3" />, (container) => {
    const chip = container.querySelector(".idc");
    assert.equal(chip?.textContent, "Q3");
    assert.equal(chip?.getAttribute("data-k"), "Q");
  });
});
