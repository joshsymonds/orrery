import assert from "node:assert/strict";
import { test } from "node:test";
import { create } from "@bufbuild/protobuf";
import { render } from "preact";
import { act } from "preact/test-utils";
import { fixture } from "./desktop/fixture";
import { newTab } from "./desktop/tabs";
import { renderClient } from "./fieldworkspace";
import { HostStatusResponseSchema } from "./gen/vada/v1/vada_pb";
import { startedSession } from "./started";
import { installTestDom, removeTestDom } from "./testdom";
import { turn } from "./testwait";

test("desktop Field returns to its Inbox and retains native readers without syncing local starters", async t => {
  const dom = installTestDom();
  const root = document.createElement("div");
  document.body.append(root);
  t.after(async () => {
    await act(() => render(null, root));
    await removeTestDom(dom);
  });
  const {app,state,bridge} = fixture();
  const inbox = newTab({kind:"inbox"},[]);
  state.windows[0] = {...state.windows[0], tabs:[inbox],selected:inbox.id};
  const host = "host";
  const dir = "/repo";
  app.rows = [{...startedSession("session",app.now),host,project:dir,repositoryId:"r",directorDesigns:["Design"]}];
  app.clients.host.status = async () => create(HostStatusResponseSchema,{
    ownerScope:"owner",hosts:[{name:host,reachable:true,checkouts:[{dir,repositoryId:"r"}]}],
  });
  const click = async (selector: string) => {
    const button = root.querySelector<HTMLElement>(selector);
    assert.ok(button,selector);
    await act(async () => { button.click(); await turn(); });
    await act(turn);
  };
  await act(async () => { render(renderClient(app,{bridge}),root); await turn(); });
  await act(turn);
  await click(".field-entry");
  await click(".fp-node");
  assert.ok(root.querySelector('.fw-thread[data-session="session"]'));
  await click(".ft-new");
  assert.ok(root.querySelector(".field-starter"));
  await click(".ft-field");
  await click(".fw-back button");
  const win = state.windows[0];
  assert.deepEqual(win.tabs.map(tab => tab.panes[0].target),[{kind:"inbox"},{kind:"session",session:"session"}]);
  assert.equal(win.selected,inbox.id);
  assert.ok(root.querySelector(".dt-view:not([hidden]) .field-entry"));
  assert.ok(!root.querySelector(".field-workspace"));
});
