import assert from "node:assert/strict";
import { test } from "node:test";
import { render } from "preact";
import { act } from "preact/test-utils";
import { fixture } from "../desktop/fixture";
import { newTab } from "../desktop/tabs";
import { renderWorkspace } from "../desktop/workspace";
import { startedSession } from "../started";
import { installTestDom, removeTestDom } from "../testdom";
import { turn } from "../testwait";

test("Conversations and Open Field keep the found conversation in its automatic slot", async t => {
  const dom = installTestDom();
  dom.happyDOM.setViewport({ width: 720, height: 600 });
  // happy-dom does not measure elements from CSS.
  for (const [name, value] of [["clientWidth", 720], ["clientHeight", 600]] as const) {
    Object.defineProperty(dom.HTMLDivElement.prototype, name, {
      configurable: true, get() { return this.classList.contains("fp-viewport") ? value : 0; },
    });
  }
  const root = document.createElement("div");
  document.body.append(root);
  t.after(async () => {
    await act(() => render(null, root));
    await removeTestDom(dom);
  });
  const { app, state, bridge } = fixture();
  const home = newTab({ kind: "inbox" }, []);
  Object.assign(state.windows[0], { tabs: [home], selected: home.id });
  const draw = async (ids: string) => {
    app.rows = [...ids].map(id => ({
      ...startedSession(id, 1), label: id, project: "/src/api", host: "local", repositoryId: "api",
    }));
    await act(async () => {
      render(renderWorkspace({ ...app, answered: true }, { bridge }), root);
      await turn();
    });
    await act(turn);
  };
  const click = async (selector: string, label = "") => {
    const button = [...root.querySelectorAll<HTMLButtonElement>(selector)].find(b => b.textContent.startsWith(label));
    assert.ok(button, selector + label);
    await act(async () => { button.click(); await turn(); });
    await act(turn);
  };
  const position = () => {
    const marker = root.querySelector<HTMLElement>('[data-title="g"]')?.parentElement;
    assert.ok(marker, "g should remain in view");
    return [marker.style.left, marker.style.top, root.querySelector<HTMLElement>(".fp-world")!.style.transform];
  };
  await draw("bcdefg");
  await draw("abcdefg");
  await click(".fp-chats");
  await click(".fp-row", "g");
  const found = position();
  assert.ok(root.querySelector('[data-title="g"][data-highlight=true]'));
  await click(".dt-tools button", "Conversations");
  assert.ok(!root.querySelector(".fp-board"));
  await click(".field-entry");
  assert.deepEqual(position(), found);

  await click(".dt-tools button", "Conversations");
  await draw("0abcdefg");
  await click(".field-entry");
  assert.deepEqual(position(), found);
  await click(".fp-chats");
  await click(".fp-row", "0");
  assert.ok(root.querySelector('[data-title="0"]'));
});
