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

test("desktop Find centers a distant live entry and becomes inactive with its pane", async () => {
  const win = installTestDom();
  const root = document.createElement("div");
  document.body.append(root);
  const opened: string[] = [];
  const project = { id: "id", name: "Project" };
  const chats = Array.from({ length: 100 }, (_, i) => ({
    id: String(i).padStart(3, "0"), title: "Live " + i, preview: "", activity: "Running", unread: true,
  }));
  const show = (active: boolean, cameraKey = "pane") => act(() => {
    render(<Field scope="user" desktop={{ active, cameraKey }} project={project} projects={[project]} chats={chats}
      onProject={() => assert.fail()} onNew={() => assert.fail()} onOpen={chat => opened.push(chat.id)} />, root);
  });
  const find = () => act(() => { root.querySelector<HTMLButtonElement>(".fp-chats")!.click(); });
  try {
    await show(true);
    assertNone(root.querySelector('[data-title="Live 99"]'));
    await find();
    const input = root.querySelector("input");
    assert.ok(input && input === document.activeElement);
    await act(() => {
      input.value = "live 99";
      input.dispatchEvent(new Event("input", { bubbles: true }));
    });
    assert.equal(root.querySelectorAll(".fp-row").length, 1);
    await act(() => { root.querySelector<HTMLButtonElement>(".fp-row")!.click(); });
    const node = root.querySelector<HTMLButtonElement>('[data-title="Live 99"]');
    assert.ok(node && node === document.activeElement);
    assert.match(node.textContent, /Unread.*Running/);
    assert.deepEqual(opened, []);
    await act(() => { node.click(); });
    assert.deepEqual(opened, ["099"]);
    await find();
    await show(false);
    assertNone(root.querySelector("aside"));
    const escape = new KeyboardEvent("keydown", { key: "Escape", cancelable: true });
    document.dispatchEvent(escape);
    assert.ok(!escape.defaultPrevented);
    await show(true, "other");
    assertNone(root.querySelector('[data-title="Live 99"]'));
    await show(true);
    assert.ok(root.querySelector('[data-title="Live 99"]'));
  } finally {
    render(null, root);
    await removeTestDom(win);
  }
});

test("desktop motion with Find open skips offscreen conversations", async () => {
  const win = installTestDom();
  const root = document.createElement("div");
  document.body.append(root);
  const project = { id: "one", name: "Project" };
  let reads = 0;
  const chats = Array.from({ length: 100 }, (_, i) => ({
    id: String(i).padStart(3, "0"), preview: "",
    get title() { if (i === 99) reads++; return "Live " + i; },
  }));
  try {
    await act(() => {
      render(<Field scope="user" desktop={{ active: true, cameraKey: "pane" }} project={project}
        projects={[project]} chats={chats} onProject={() => assert.fail()} onNew={() => assert.fail()}
        onOpen={() => assert.fail()} />, root);
    });
    await act(() => { root.querySelector<HTMLButtonElement>(".fp-chats")!.click(); });
    reads = 0;
    const viewport = root.querySelector<HTMLElement>(".fp-viewport")!;
    viewport.setPointerCapture = () => {};
    for (const [type, clientX] of [["pointermove", 30], ["pointerdown", 30], ["pointermove", 80]] as const) {
      await act(() => {
        viewport.dispatchEvent(new window.PointerEvent(type, {
          bubbles: true, isPrimary: true, pointerId: 1, pointerType: "mouse", clientX,
        }));
      });
    }
    assert.ok(root.querySelector(".fp-row"));
    assert.match(root.querySelector<HTMLElement>(".fp-world")!.style.transform, /50px/);
    assert.equal(reads, 0);
  } finally {
    render(null, root);
    await removeTestDom(win);
  }
});

test("live replacement cancels a tap on the reused pane", async () => {
  const win = installTestDom();
  const root = document.createElement("div");
  document.body.append(root);
  const project = { id: "one", name: "Project" };
  const opened: string[] = [];
  const show = (liveIdentity: string) => act(() => {
    const chats = [{ id: "pane", row: { liveIdentity }, title: "Live", preview: "" }];
    render(<Field scope="user" desktop={{ active: true, cameraKey: "pane" }} project={project}
      projects={[project]} chats={chats} onProject={() => assert.fail()} onNew={() => assert.fail()}
      onOpen={chat => opened.push(chat.id)} />, root);
  });
  const pointer = (el: Element, type: string) => act(() => {
    el.dispatchEvent(new window.PointerEvent(type, { bubbles: true, pointerId: 1, isPrimary: true, pointerType: "mouse" }));
  });
  try {
    await show("first");
    const marker = () => root.querySelector<HTMLButtonElement>('[data-entry="pane"]')!;
    marker().setPointerCapture = () => {};
    await pointer(marker(), "pointerdown");
    await show("replacement");
    await pointer(marker(), "pointerup");
    await act(() => { marker().dispatchEvent(new window.MouseEvent("click", { bubbles: true, detail: 1 })); });
    assert.deepEqual(opened, []);
    await act(() => { marker().click(); });
    assert.deepEqual(opened, ["pane"]);
  } finally {
    render(null, root);
    await removeTestDom(win);
  }
});

test("Find follows a late placement until the user pans away", async () => {
  const win = installTestDom();
  const root = document.createElement("div");
  document.body.append(root);
  const project = { id: "one", name: "Project" };
  const chat = { id: "entry", sessionId: "session", title: "First", preview: "" };
  let x = 6000;
  // Hold the first snapshot until after the user finds the automatic marker.
  const getAll = () => {
    const read = { result: [{ sessionId: "session", x, y: 0 }], onsuccess: () => {} };
    queueMicrotask(() => read.onsuccess());
    return read;
  };
  const transaction = () => ({ objectStore: () => ({ index: () => ({ getAll }) }) });
  const request = { result: { transaction, close() {} }, onsuccess: () => {} };
  const pending: (typeof request)[] = [];
  Object.defineProperty(window, "indexedDB", { value: { open: () => {
    const next = { ...request };
    pending.push(next);
    return next;
  } } });
  const flush = () => act(async () => {
    for (const read of pending.splice(0)) read.onsuccess();
    await new Promise<void>(resolve => setImmediate(resolve));
  });
  try {
    await act(() => {
      render(<Field scope="user" desktop={{ active: true, cameraKey: "pane" }} project={project}
        projects={[project]} chats={[chat]} onProject={() => assert.fail()} onNew={() => assert.fail()}
        onOpen={() => assert.fail()} />, root);
    });
    await act(() => { root.querySelector<HTMLButtonElement>(".fp-chats")!.click(); });
    await act(() => { root.querySelector<HTMLButtonElement>(".fp-row")!.click(); });
    const focused = () => document.activeElement?.matches(".fp-node");
    assert.ok(focused());
    await flush();
    assert.ok(focused());
    const world = root.querySelector<HTMLElement>(".fp-world")!;
    assert.match(world.style.transform, /-6000px/);
    const viewport = root.querySelector<HTMLElement>(".fp-viewport")!;
    viewport.setPointerCapture = () => {};
    for (const [type, clientX] of [["pointerdown", 0], ["pointerup", 100]] as const) {
      await act(() => {
        viewport.dispatchEvent(new window.PointerEvent(type, { bubbles: true, isPrimary: true, pointerId: 1, clientX }));
      });
    }
    assert.match(world.style.transform, /-5900px/);
    x = 9000;
    window.dispatchEvent(new Event("focus"));
    await flush();
    assert.match(world.style.transform, /-5900px/);
  } finally {
    render(null, root);
    await removeTestDom(win);
  }
});
