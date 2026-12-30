import assert from "node:assert/strict";
import { test } from "node:test";
import { render } from "preact";
import { act } from "preact/test-utils";

import { assertNone, installTestDom, removeTestDom, teardownOnce } from "../testdom";
import { Field, type FieldProps } from "./index";

test("Chats follows current bindings, draft and activity without falling back to same-name rows", async t => {
  const win = installTestDom();
  const root = document.createElement("div");
  document.body.append(root);
  const cleanup = teardownOnce(t.signal, async () => {
    render(null, root);
    await removeTestDom(win);
  });
  const events: string[] = [];
  const project = { id: "one", name: "Same" };
  const director = { id: "design", sessionId: "director", director: true, title: "Status", preview: "Signed off" };
  const props: FieldProps = {
    project, scope: "test",
    projects: [project, { id: "two", name: "Same" }],
    chats: [
      director,
      { ...director, id: "second", title: "Another" },
      { id: "row", sessionId: "durable", title: "Status", preview: "", activity: "Waiting", unread: true },
      { id: "live", title: "Status", preview: "" },
      { id: "old", title: "Archived", preview: "", archived: true, sessionId: "old" },
    ],
    drafts: [{ id: "draft", title: "Unsent prompt" }],
    onOpen: chat => events.push(chat.id + "/" + chat.sessionId),
    onDraft: id => events.push(id),
    onNew: () => assert.fail("unexpected draft"),
    onProject: id => events.push(id),
  };
  const show = (changes: Partial<FieldProps>) => act(() => { render(<Field {...props} {...changes} />, root); });
  const click = (text: string) => act(() => {
    const button = Array.from(root.querySelectorAll("button")).find(button => button.textContent.includes(text));
    assert.ok(button, "missing " + text);
    button.click();
  });
  const escape = () => act(() => { document.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape" })); });
  try {
    await show({});
    await click("Chats");
    assert.doesNotMatch(root.textContent, /Archived/);
    assert.match(root.textContent, /live-only/i);
    await click("Waiting");
    await click("Chats");
    await click("Unsent prompt");
    await click("Chats");
    await show({ chats: [{ ...director, unavailable: "No longer bound" }] });
    assert.ok(root.querySelector("aside button:disabled"));
    await click("No longer bound");
    await escape();
    assertNone(root.querySelector("aside"));
    await show({});
    await click("Director · Another");
    await click("Same");
    await act(() => { root.querySelectorAll<HTMLButtonElement>("aside section button")[1].click(); });
    assert.deepEqual(events, ["row/durable", "draft", "second/director", "two"]);
    await click("Chats");
    await show({ inert: true });
    assertNone(root.querySelector("aside"));
    await show({ inert: false });
    assertNone(root.querySelector("aside"));
    await show({ pick: { onChoose: () => assert.fail(), onCancel: () => events.push("cancel") } });
    const menu = document.createElement("div");
    menu.setAttribute("role", "menu");
    document.body.append(menu);
    await act(() => { menu.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true })); });
    menu.remove();
    for (const init of [{ repeat: true }, { ctrlKey: true }, { isComposing: true }, { keyCode: 229 }]) {
      await act(() => {
        const event = new KeyboardEvent("keydown", { key: "Escape", ...init });
        if ("keyCode" in init) Object.defineProperty(event, "keyCode", { value: 229 });
        document.dispatchEvent(event);
      });
    }
    assert.equal(events.at(-1), "two");
    await escape();
    assert.equal(events.at(-1), "cancel");
  } finally {
    await cleanup();
  }
});
