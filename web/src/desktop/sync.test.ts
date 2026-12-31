import assert from "node:assert/strict";
import { test } from "node:test";
import { create, toJson } from "@bufbuild/protobuf";
import { createClient, createRouterTransport } from "@connectrpc/connect";
import { SharedTabSchema, TabsSyncResponseSchema, Tabs, type SharedTab, type TabsSyncRequest } from "../gen/vada/v1/tabs_pb";
import { fixture } from "./fixture";
import { applyStrip, strip, syncTabs } from "./sync";
import { closeTab, connectTabs, reopen } from "./tabs";
import { validWorkspace } from "./contracts";
import { installTestDom, removeTestDom } from "../testdom";

test("Phone closes one copy, leaves other drafts intact and adds a conversation in strip order", t => {
  const dom = installTestDom();
  t.after(() => removeTestDom(dom));
  const {state} = fixture();
  const win = state.windows[0];
  const [first, pin, last] = win.tabs;
  win.pins = [pin.id];
  first.panes[0].draft = "private";
  last.panes[0].anchor = {entry:"private", offset:3};
  const shared = strip(win);
  assert.deepEqual(shared.map(t => t.id), [pin.id,first.id,last.id]);
  assert.ok(!JSON.stringify(shared).includes("private"));
  const phone = create(SharedTabSchema, {id:"from-phone", targets:[{session:"phone"}]});
  applyStrip(win, [shared[0], phone, shared[2]]);
  assert.deepEqual(win.tabs.map(t => t.id), [pin.id,phone.id,last.id]);
  assert.equal(win.tabs[2].panes[0].anchor?.entry,"private");
  assert.equal(win.recent[0].panes[0].draft, "private");
  assert.ok(validWorkspace(state,state));
  reopen(win,first.id);
  assert.equal(win.tabs.at(-1)?.panes[0].draft,"private");
});

test("Offline desktop edits replay against the checkpoint without losing phone opens", async t => {
  const dom = installTestDom();
  let active: ReturnType<typeof syncTabs> | undefined;
  t.after(() => {
    active?.stop();
    removeTestDom(dom);
  });
  const {state, bridge} = fixture();
  const {id} = state.windows[0];
  const errors: string[] = [];
  const controls = connectTabs(bridge, () => {}, message => errors.push(message), () => {});
  const stop = controls.start();
  t.after(stop);
  await controls.flush();
  let reply: SharedTab[] = strip(state.windows[0]);
  const requests: TabsSyncRequest[] = [];
  const client = createClient(Tabs, createRouterTransport(router => {
    router.service(Tabs, {sync(request) {
      requests.push(request);
      return { tabs: reply };
    }});
  }));
  active = syncTabs(client, id, controls, () => state);
  await active.changed();
  active.stop();
  assert.ok(requests[0].initial);
  const closed = reply[0].id;
  await controls.edit(win => closeTab(win, closed));
  const phone = create(SharedTabSchema,{id:"phone",targets:[{session:"new"}]});
  reply = [...reply.slice(1),phone];
  active = syncTabs(client, id, controls, () => state);
  await active.changed();
  assert.equal(requests[1].before[0].id,closed);
  assert.equal(requests[1].after.length,2);
  assert.deepEqual(state.windows[0].tabs.map(tab => tab.id),reply.map(tab => tab.id));
  assert.deepEqual(errors,[]);
});

test("Phone ordering and label edits keep the native Field and its private home distinct", t => {
  const dom = installTestDom();
  t.after(() => removeTestDom(dom));
  const {state} = fixture();
  const win = state.windows[0];
  const [home, field, reader] = win.tabs;
  home.copy = "home:"+home.id;
  home.panes[0].target = field.panes[0].target = {kind:"inbox"};
  field.label = "Desk";
  field.owner = "private";
  const pane = field.panes[0];
  pane.source = "desktop";
  pane.opacity = 0.23;
  const [inbox, other] = strip(win);
  assert.equal(inbox.id,field.id);
  assert.equal(inbox.label,"Desk");
  assert.ok(inbox.targets[0].inbox);
  assert.doesNotMatch(JSON.stringify(inbox),/private|opacity|0\.23/);
  inbox.label = "Renamed on phone";
  applyStrip(win,[other,inbox]);
  assert.deepEqual(win.tabs.map(tab => tab.id),[home.id,reader.id,field.id]);
  assert.equal(win.tabs[2].panes[0].id,pane.id);
  assert.equal(win.tabs[2].panes[0].opacity,0.23);
  assert.equal(win.tabs[2].label,inbox.label);
  assert.deepEqual(strip(win).map(t => t.id),[reader.id,field.id]);
  assert.ok(validWorkspace(state,state));
});

test("An unnamed landing Field stays shared after unpin until closed", async t => {
  const dom = installTestDom();
  const {state, bridge} = fixture();
  const win = state.windows[0];
  const [home] = win.tabs;
  win.tabs = [home];
  home.copy = "home:"+home.id;
  home.panes[0].target = {kind:"inbox"};
  const controls = connectTabs(bridge, () => {}, message => assert.fail(message), () => {});
  const stop = controls.start();
  await controls.flush();
  const requests: TabsSyncRequest[] = [];
  let remote: SharedTab[] = [];
  const client = createClient(Tabs, createRouterTransport(router => {
    router.service(Tabs, {sync(request) {
      requests.push(request);
      if (request.after.length) remote = request.after;
      else if (request.before.length) remote = remote.filter(tab => tab.pinned);
      return {tabs:remote};
    }});
  }));
  let active = syncTabs(client, win.id, controls, () => state);
  t.after(() => {
    active.stop();
    stop();
    removeTestDom(dom);
  });
  await active.changed();
  assert.deepEqual(requests[0].after,[]);
  await controls.edit(w => { w.pins = [home.id]; });
  await active.changed();
  assert.equal(remote[0].pinned,true);
  active.stop();

  await controls.edit(w => { w.pins = []; });
  active = syncTabs(client, win.id, controls, () => state);
  await active.changed();
  assert.equal(requests[2].before[0].id,home.id);
  assert.deepEqual(requests[2].after.map(tab => [tab.id,tab.pinned]),[[home.id,false]]);
  assert.deepEqual(state.windows[0].pins,[]);
  await controls.edit(w => closeTab(w,home.id));
  await active.changed();
  assert.equal(requests[3].before[0].id,home.id);
  assert.deepEqual(remote,[]);
});

test("Opening as B first cannot publish A's prior strip or an untagged sibling draft",async t => {
  const dom = installTestDom();
  const {state,bridge}=fixture();
  const win = state.windows[0];
  const scope = JSON.stringify(["A",bridge.scope.profile]);
  const key = "vada.field.read."+JSON.stringify([scope,"session",JSON.stringify([win.tabs[0].id,"Design"])]);
  window.localStorage.setItem(key+".anchor",JSON.stringify({entry:"saved",offset:0}));
  win.tabs[1].panes[0].draft="only A";
  const requests:TabsSyncRequest[]=[];
  const client=createClient(Tabs,createRouterTransport(router=>{
    router.service(Tabs,{sync(request) {
      requests.push(request);
      return {tabs:request.after};
    }});
  }));
  const legacy="vada.tabs."+win.id;
  window.localStorage.setItem(legacy,JSON.stringify(toJson(TabsSyncResponseSchema,create(TabsSyncResponseSchema,{tabs:strip(win)}))));
  let visible:typeof state | undefined;
  const controls=connectTabs(bridge,next=>{visible=next;},assert.fail,()=>{},JSON.stringify(["B",bridge.scope.profile]));
  t.after(controls.start());
  const sync=syncTabs(client,win.id,controls,()=>visible);
  t.after(sync.stop);
  t.after(()=>removeTestDom(dom));
  await controls.flush();
  await sync.changed();
  assert.deepEqual(requests.map(r=>[r.before.length,r.after.length]),[[0,0]]);
  assert.ok(window.localStorage.getItem(legacy));
  assert.equal(visible?.windows[0].tabs.length,0);
});
