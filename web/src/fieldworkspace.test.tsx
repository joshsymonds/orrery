import assert from "node:assert/strict";
import { test, type TestContext } from "node:test";
import { create } from "@bufbuild/protobuf";
import { render } from "preact";
import { act } from "preact/test-utils";
import { fixture } from "./desktop/fixture";
import { newTab } from "./desktop/tabs";
import { renderClient } from "./fieldworkspace";
import { HostStatusResponseSchema, SeenResponseSchema } from "./gen/vada/v1/vada_pb";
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

test("Field stops reporting the Inbox selection while access is pending or refused", async t => {
  const dom = installTestDom();
  const root = document.createElement("div");
  document.body.append(root);
  t.after(async () => {
    await act(() => render(null, root));
    await removeTestDom(dom);
  });
  const {app} = fixture();
  const views: (string | undefined)[] = [];
  let refuse!: () => void;
  app.clients.host.status = () => new Promise((_, reject) => { refuse = () => reject(new Error("offline")); });
  await act(async () => {
    render(renderClient({...app, onViewing:view => views.push(view.value)}),root);
    await turn();
  });
  const inbox = views.at(-1);
  assert.ok(inbox);
  const click = async (selector: string) => {
    const button = root.querySelector<HTMLElement>(selector);
    assert.ok(button,selector);
    await act(async () => { button.click(); await turn(); });
  };
  await click(".field-entry");
  assert.match(root.textContent!,/Opening Field/);
  assert.equal(views.at(-1),undefined);
  await act(async () => { refuse(); await turn(); });
  assert.match(root.textContent!,/Could not load Field/);
  assert.equal(views.at(-1),undefined);
  await click(".fw-error button:last-child");
  assert.equal(views.at(-1),inbox);
});

test("opening input counts towards Field dwell and a failed seen write can be retried in place", async t => {
  const dom = installTestDom();
  const root = document.createElement("div");
  document.body.append(root);
  t.after(async () => {
    await act(() => render(null, root));
    await removeTestDom(dom);
  });
  const {app} = fixture();
  app.rows = [{...startedSession("reader",app.now), host:"one",project:"/repo",repositoryId:"repo",
    directorDesigns:["Design"],unseen:true,seen:0}];
  app.clients.host.status = async () => create(HostStatusResponseSchema,{ownerScope:"owner",
    hosts:[{name:"one",reachable:true,checkouts:[{dir:"/repo",repositoryId:"repo"}]}]});
  const watches: AbortSignal[] = [];
  const watch = app.clients.sessions.watchConversation;
  app.clients.sessions.watchConversation = (request,options) => {
    watches.push(options!.signal!);
    return watch(request,options);
  };
  const writes: string[] = [];
  app.clients.control.seen = async request => {
    writes.push(request.id!);
    if (writes.length === 1) throw new Error("offline");
    return create(SeenResponseSchema);
  };
  Object.defineProperty(document,"hasFocus",{value:() => true});
  t.mock.timers.enable({apis:["setTimeout","Date"]});
  const click = async (selector: string) => {
    const button = root.querySelector<HTMLElement>(selector);
    assert.ok(button,selector);
    await act(async () => {
      button.dispatchEvent(new window.Event("pointerdown",{bubbles:true}));
      button.click();
      await turn();
    });
    await act(turn);
  };
  await act(async () => { render(renderClient(app),root); await turn(); });
  await click(".field-entry");
  await click(".fp-node");
  const reader = root.querySelector<HTMLElement>(".fw-thread .reader")!;
  Object.defineProperties(reader,{scrollHeight:{value:900},clientHeight:{value:300}});
  reader.scrollTop = 600;
  const composer = root.querySelector<HTMLTextAreaElement>(".fw-thread textarea")!;
  composer.focus();
  const page = new window.KeyboardEvent("keydown",{key:"PageUp",bubbles:true,cancelable:true});
  await act(() => { composer.dispatchEvent(page); });
  assert.ok(page.defaultPrevented && document.activeElement === composer);
  assert.equal(reader.scrollTop,340);
  await act(() => t.mock.timers.tick(999));
  assert.deepEqual(writes,[]);
  await act(async () => { t.mock.timers.tick(1); await turn(); });
  assert.deepEqual(writes,["reader"]);
  assert.match(root.querySelector(".fw-thread [role=alert]")?.textContent ?? "",/could not mark seen/);
  await click(".fw-thread [role=alert] button");
  assert.deepEqual(writes,["reader","reader"]);
  assert.ok(!root.querySelector(".fw-thread [role=alert]"));
  assert.ok(!root.querySelector(".ft-tab [data-unread]"));
  await click(".ft-field");
  assert.ok(watches.length >= 2 && watches.every(signal => signal.aborted));
  await click(".fp-chats");
  assert.doesNotMatch(root.querySelector(".fp-panel")!.textContent!,/Unread/);
  const cycle = new window.KeyboardEvent("keydown",{key:"Tab",ctrlKey:true,bubbles:true,cancelable:true});
  await act(() => { document.dispatchEvent(cycle); });
  assert.ok(!cycle.defaultPrevented);
  assert.ok(root.querySelector(".fp-panel"));
});
