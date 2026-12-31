import assert from "node:assert/strict";
import { test } from "node:test";
import { create } from "@bufbuild/protobuf";
import { createRouterTransport } from "@connectrpc/connect";
import { render } from "preact";
import { act } from "preact/test-utils";
import { App } from "../app";
import { createClients } from "../client";
import { deviceStorageKey } from "../device";
import { PaneSchema, WatchConversationResponseSchema } from "../gen/vada/v1/vada_pb";
import { rowsFrom } from "../rows";
import { installTestDom, removeTestDom } from "../testdom";
import { turn, until } from "../testwait";
import { DesktopContext, type ViewContext } from "./context";
import { rowTarget, setPaneDraft } from "./contracts";
import { fixture } from "./fixture";

for (const imported of [false, true])
test(`a linked pane retries its ${imported ? "imported" : "new"} guarded SendText across restart`, async t => {
  const dom = installTestDom();
  const root = document.createElement("div");
  document.body.append(root);
  t.after(async () => {
    act(() => render(null, root));
    await removeTestDom(dom);
  });
  window.localStorage.setItem(deviceStorageKey, "test-device");
  const { bridge, state } = fixture();
  const win = state.windows[0];
  const tab = win.tabs[0];
  const pane = tab.panes[0];
  const source = create(PaneSchema, { id: "%3", host: "host", vadaId: "linked", claudeSession: "work", session: "work" });
  const rows = rowsFrom([source], []);
  pane.target = rowTarget(rows[0]);
  pane.draft = "reply";
  if (imported) pane.draftPendingId = "imported";
  const attempts: unknown[] = [];
  for (const now of [1, 2]) {
    const clients = createClients(createRouterTransport(() => {}), { clock: { now: () => now * 1000 } });
    clients.panes.watchConversation = async function* (_, options) {
      const signal = options!.signal!;
      yield create(WatchConversationResponseSchema, { transcript: "a", seq: 1n, state: { pane: source } });
      if (!signal.aborted) await new Promise<void>(resolve => signal.addEventListener("abort", () => resolve()));
    };
    clients.inbox.send = async ({ message }) => {
      attempts.push(message);
      throw new Error("reply lost");
    };
    const app = { rows, clients, now };
    const view: ViewContext = {
      app, bridge, window: win, tab, pane,
      owner: { window: win.id, tab: tab.id, pane: pane.id, selection: 1 },
      history: { back() {}, forward() {}, address: { view: "inbox", entry: null }, onAddress() {} },
      onReading() {}, onRename() {}, onDelivery() {},
      onDraft(text, observed) { setPaneDraft(pane, text, observed); },
    };
    await act(() => render(<DesktopContext.Provider value={view}><App {...app} /></DesktopContext.Provider>, root));
    await act(turn);
    const box = root.querySelector<HTMLTextAreaElement>(".dock-input textarea")!;
    assert.equal(box.value, "reply");
    assert.equal(attempts.length, now - 1);
    await act(() => { box.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true })); });
    await until(t.signal, () => attempts.length === now, "explicit retry", { step: () => act(turn) });
    act(() => render(null, root));
  }
  assert.partialDeepStrictEqual(attempts[0], {
    ...(imported ? { id: "imported" } : {}),
    body: { case: "sendText", value: { pane: "%3", expectedSession: "linked", host: "host", text: "reply" } },
  });
  assert.deepEqual(attempts[1], attempts[0]);
});
