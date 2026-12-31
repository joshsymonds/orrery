import assert from "node:assert/strict";
import { test, type TestContext } from "node:test";
import { create } from "@bufbuild/protobuf";
import { createRouterTransport } from "@connectrpc/connect";
import { render } from "preact";
import { act } from "preact/test-utils";
import { createClients } from "../client";
import { placeSession } from "../field/places";
import { checkout, type Home } from "../fieldprojects";
import { Control, Host, HostStatusResponseSchema, type StartRequest } from "../gen/vada/v1/vada_pb";
import { startedSession } from "../started";
import { installTestDom, removeTestDom } from "../testdom";
import { turn, until } from "../testwait";
import { durableSession, type Workspace } from "./contracts";
import { useDesktopStarts } from "./fieldstarts";
import { fixture } from "./fixture";
import { connectTabs, newTab } from "./tabs";

const scope = JSON.stringify(["owner","fixture"]);
const local = JSON.stringify([scope,"left"]);
const home = checkout({host:"dock",dir:"/work",repositoryId:"repo"});
const square = {x:60,y:30};
type SavedHome = [string,Home,(typeof square)?];

async function setup(t: TestContext, report: (message:string) => void = assert.fail) {
  const dom = installTestDom();
  const root = document.createElement("div");
  document.body.append(root);
  const {bridge,state,event,emit} = fixture();
  window.vadaDesktop = bridge;
  const calls: StartRequest[] = [];
  let reply: (id: string) => void;
  const clients = createClients(createRouterTransport(router => {
    router.service(Host,{
      status: () => ({}), conversationModels: () => ({}),
      resolveProject: request => ({dir:request.dir,repositoryId:"repo"}),
    });
    router.service(Control,{start: async request => {
      calls.push(request);
      return {id:await new Promise<string>(resolve => { reply = resolve; })};
    }});
  }));
  const host = create(HostStatusResponseSchema,{ownerScope:"owner",hosts:[{name:"dock",reachable:true}]});
  const app = {clients,host,now:1,rows:[startedSession("other",1)]};
  const homes: SavedHome[] = [];
  let snapshot: Workspace | undefined;
  let ui: ReturnType<typeof useDesktopStarts>;
  const controls = connectTabs(bridge,next => { snapshot = next; draw(); },report,()=>{});
  const opened: string[] = [];
  let hold = false;
  let writable = true;
  const open = controls.open;
  controls.open = (target,where) => {
    opened.push(durableSession(target)!);
    return hold ? Promise.resolve() : open(target,where);
  };
  function Root() {
    ui = useDesktopStarts(app,scope,controls,snapshot,(...args) => { homes.push(args); return writable; });
    return <>{ui.overlay}</>;
  }
  function draw() { render(<Root/>,root); }
  const reload = () => act(() => { render(null,root); draw(); });
  const stop = controls.start();
  t.after(async () => { stop(); render(null,root); await removeTestDom(dom); });
  await act(async () => { await controls.flush(); });
  const wait = (check: () => boolean) => until(t.signal,check,"starter update",{step:()=>act(turn)});
  const publish = () => act(() => emit({...event,kind:"snapshot",state:structuredClone(state)}));
  return {publish,bridge,event,get ui(){ return ui; },root,app,calls,homes,opened,state,reload,draw,wait,
    writable(value:boolean){ writable = value; },
    hold(value:boolean){ hold = value; }, reply(id:string){ reply(id); }};
}

test("New accepts a typed checkout and recovers confirmation before native save only once", async t => {
  const f = await setup(t);
  act(() => f.ui.start());
  function type(label: string, value: string) {
    const input = f.root.querySelector<HTMLInputElement>(`[aria-label="${label}"]`)!;
    input.value = value;
    act(() => { input.dispatchEvent(new Event("input",{bubbles:true})); });
  }
  type("Folder","/work");
  type("Prompt","first");
  const button = () => f.root.querySelector<HTMLButtonElement>(".primary")!;
  await f.wait(() => !button().disabled);
  assert.ok(f.root.querySelector('[aria-label="Model"]'));
  act(() => button().click());
  await f.wait(() => !!f.calls.length);
  const {id,host,expectedRepositoryId} = f.calls[0];
  assert.deepEqual([host,expectedRepositoryId],["dock","repo"]);
  f.hold(true);
  f.reply(id);
  await f.wait(() => !!f.opened.length);
  assert.deepEqual(f.homes,[[id,home,undefined]]);
  f.hold(false);
  await f.reload();
  await f.wait(() => f.state.windows[0].tabs.some(tab => durableSession(tab.panes[0].target) === id));
  await f.reload();
  assert.deepEqual(f.opened,[id,id]);
  assert.equal(f.calls.length,1);
  assert.equal([...f.ui.starts.entries()].length,0);
});

async function checkPlacement([sessionId,target,position]: SavedHome) {
  assert.ok(position);
  // The test DOM lacks IndexedDB. A mismatch would reject the handoff before opening it.
  assert.notEqual(await placeSession(scope,home.id,{projectId:target.id,sessionId},position),"mismatch");
}

test("Listing wins over late reply, keeps edits and places the submitted square", async t => {
  const f = await setup(t);
  act(() => f.ui.start(home));
  const [key] = [...f.ui.starts.entries()][0];
  act(() => [...f.root.querySelectorAll("button")].find(b => b.textContent === "Pick a square")!.click());
  assert.equal(f.ui.pick?.project,home.id);
  act(() => f.ui.pick!.onChoose(square));
  act(() => f.ui.starts.edit(key,{prompt:"first"}));
  act(() => f.ui.starts.submit(key,f.ui.starts.get(key)!,{...home,project:home.id}));
  await f.wait(() => !!f.calls.length);
  const {id} = f.calls[0];
  act(() => f.ui.starts.edit(key,{prompt:"later",off:true}));
  f.app.rows = [startedSession(id,1)];
  await act(async () => { f.draw(); await turn(); });
  assert.deepEqual(f.homes,[[id,home,square]]);
  await checkPlacement(f.homes[0]);
  assert.deepEqual(f.opened,[id]);
  assert.equal(f.ui.starts.get(key)?.pending,undefined);
  await act(async () => { f.reply(id); await turn(); });
  await f.reload();
  assert.deepEqual(f.homes,[[id,home,square]]);
  assert.deepEqual(f.opened,[id]);
  assert.equal(f.ui.starts.get(key)?.prompt,"later");
  assert.equal(f.ui.starts.get(key)?.pending,undefined);
});

test("Pending retry stays with the original host, owner, repository and id", async t => {
  const f = await setup(t);
  act(() => f.ui.start(home,square));
  const [key] = [...f.ui.starts.entries()][0];
  act(() => f.ui.starts.edit(key,{prompt:"first"}));
  act(() => f.ui.starts.submit(key,f.ui.starts.get(key)!,{...home,project:home.id}));
  await f.wait(() => !!f.calls.length);
  f.app.host.ownerScope = "another";
  act(f.draw);
  assert.equal([...f.ui.starts.entries()].length,0);
  assert.equal(f.root.textContent,"");
  f.app.host.ownerScope = "owner";
  f.app.host.hosts[0].reachable = false;
  act(f.draw);
  act(() => f.ui.starts.retry(key));
  await act(turn);
  assert.equal(f.calls.length,1);
  f.app.host.hosts[0].reachable = true;
  act(f.draw);
  act(() => f.ui.starts.retry(key));
  await f.wait(() => f.calls.length === 2);
  assert.deepEqual(f.calls[1],f.calls[0]);
});

test("Upgrade consumes legacy confirmations, skipping closed and transferred readers", async t => {
  const f = await setup(t);
  const key = "vada.field.tabs."+JSON.stringify([local,"left"]);
  const closed = newTab({kind:"session",session:"closed"},[]);
  const moved = newTab({kind:"session",session:"moved"},[]);
  const win = f.state.windows[0];
  win.recent.push(closed);
  f.state.windows.push({...win,id:"right",tabs:[moved],selected:moved.id,recent:[]});
  f.state.revision++;
  f.publish();
  const confirmed = [{id:closed.id,session:"closed"},{id:moved.id,session:"moved"},{id:"missing",session:"fresh"}];
  window.localStorage.setItem(key,JSON.stringify({order:confirmed.map(c=>c.id),confirmed,drafts:[],closed:[]}));
  f.app.rows = confirmed.map(c => startedSession(c.session,1));
  await f.reload();
  await act(turn);
  await f.reload();
  assert.deepEqual(f.opened,["fresh"]);
});

test("A pre-upgrade pending id reconciles without resending and preserves later edits", async t => {
  const f = await setup(t);
  const origin = {project:home.id,name:home.name,host:home.host,dir:home.dir};
  const id = "a".repeat(32);
  const pending = {...origin,id,key:"old",prompt:"first",square,harness:"codex",model:"gpt-6-sol"};
  const draft = {...origin,origin,prompt:"edited",off:true,native:false,harness:"",model:"",edited:true,pending};
  window.localStorage.setItem("vada.field.starts.v1."+local,JSON.stringify([["old",draft]]));
  await f.reload();
  act(() => f.ui.resume("old"));
  assert.ok(f.root.textContent?.includes("cannot be retried safely"));
  f.app.rows = [startedSession(id,1)];
  await act(async () => { f.draw(); await turn(); });
  await f.reload();
  assert.equal(f.calls.length,0);
  assert.deepEqual(f.homes,[[id,home,square]]);
  await checkPlacement(f.homes[0]);
  assert.deepEqual(f.opened,[id]);
  assert.equal(f.ui.starts.get("old")?.prompt,"edited");
  assert.equal(f.ui.starts.get("old")?.pending,undefined);
});

test("A crash between journaling confirmation and releasing the draft cannot offer a retry", async t => {
  const f = await setup(t);
  act(() => f.ui.start(home,square));
  const [key] = [...f.ui.starts.entries()][0];
  act(() => f.ui.starts.edit(key,{prompt:"first"}));
  act(() => f.ui.starts.submit(key,f.ui.starts.get(key)!,{...home,project:home.id}));
  await f.wait(() => !!f.calls.length);
  const {id} = f.calls[0];
  window.localStorage.setItem("vada.field.confirmed."+local,JSON.stringify([id]));
  await f.reload();
  assert.equal(f.ui.starts.get(key)?.pending,undefined);
  assert.deepEqual(f.opened,[id]);
  assert.equal(f.calls.length,1);
});

async function submitPlaced(f: Awaited<ReturnType<typeof setup>>) {
  const before = f.calls.length;
  act(() => f.ui.start(home,square));
  const [key] = [...f.ui.starts.entries()].at(-1)!;
  act(() => f.ui.starts.edit(key,{prompt:"first"}));
  act(() => f.ui.starts.submit(key,f.ui.starts.get(key)!,{...home,project:home.id}));
  await f.wait(() => f.calls.length > before);
  return {key,id:f.calls.at(-1)!.id};
}

test("A failed native open can recover on a fresh snapshot without reloading", async t => {
  const failures: string[] = [];
  const f = await setup(t,message => failures.push(message));
  const {id} = await submitPlaced(f);
  const invoke = f.bridge.invoke;
  f.bridge.invoke = async command => {
    if (command.kind !== "update") return invoke(command);
    f.bridge.invoke = invoke;
    return {...f.event,request:command.request,kind:"refused"};
  };
  f.reply(id);
  await f.wait(() => !!failures.length);
  assert.deepEqual(f.opened,[id]);
  await act(turn);
  f.state.revision++;
  f.publish();
  await act(turn);
  assert.deepEqual(f.opened,[id,id]);
  assert.equal(failures.length,1);
  assert.ok(f.state.windows[0].tabs.some(tab => durableSession(tab.panes[0].target) === id));
  await f.reload();
  assert.deepEqual(f.opened,[id,id]);
});

test("A failed home write preserves the submitted square and later edits through reload", async t => {
  const f = await setup(t);
  const {id,key} = await submitPlaced(f);
  act(() => f.ui.starts.edit(key,{prompt:"later",off:true}));
  f.writable(false);
  f.reply(id);
  await f.wait(() => !!f.homes.length);
  f.writable(true);
  f.app.rows = [startedSession(id,1)];
  await f.reload();
  await act(turn);
  assert.deepEqual(f.homes,[[id,home,square],[id,home,square]]);
  assert.deepEqual(f.opened,[id]);
  assert.equal(f.ui.starts.get(key)?.prompt,"later");
  assert.equal(f.ui.starts.get(key)?.pending,undefined);
  assert.equal(f.calls.length,1);
});

test("A listed unedited start retains its square when saving home fails before the reply", async t => {
  const f = await setup(t);
  const {id,key} = await submitPlaced(f);
  f.writable(false);
  f.app.rows = [startedSession(id,1)];
  act(f.draw);
  assert.deepEqual(f.homes,[[id,home,square]]);
  assert.equal(f.ui.starts.get(key)?.pending?.id,id);
  f.writable(true);
  await f.reload();
  await act(turn);
  assert.deepEqual(f.homes,[[id,home,square],[id,home,square]]);
  await checkPlacement(f.homes[1]);
  assert.equal(f.ui.starts.get(key),undefined);
  assert.equal(f.calls.length,1);
});

test("Receipt quota cannot lose the pending identity before native save", async t => {
  const f = await setup(t);
  const {id,key} = await submitPlaced(f);
  const storage = window.localStorage;
  const write = storage.setItem.bind(storage);
  let full = true;
  Object.defineProperty(storage,"setItem",{value(k:string,v:string) {
    if (full) throw new Error("quota");
    write(k,v);
  }});
  f.hold(true);
  f.reply(id);
  await f.wait(() => !!f.homes.length);
  full = false;
  assert.equal(JSON.parse(storage.getItem("vada.field.starts.v2."+JSON.stringify(local)+"."+key)!).pending.id,id);
  f.app.rows = [startedSession(id,1)];
  f.hold(false);
  await f.reload();
  await act(turn);
  assert.ok(f.state.windows[0].tabs.some(tab => durableSession(tab.panes[0].target) === id));
  assert.equal(f.calls.length,1);
});

test("Closing untouched New forms leaves no unsent starts, while an edited draft survives", async t => {
  const f = await setup(t);
  function close() {
    act(() => f.root.querySelector<HTMLButtonElement>('[aria-label="Close"]')!.click());
  }
  for (let i = 0; i < 100; i++) {
    act(() => f.ui.start(home));
    act(() => { f.root.querySelector('[role="dialog"]')!.dispatchEvent(
      new KeyboardEvent("keydown",{key:"Escape",bubbles:true})); });
  }
  await f.reload();
  assert.equal([...f.ui.starts.entries()].length,0);
  for (const target of [home,undefined,home]) {
    act(() => f.ui.start(target));
    close();
  }
  act(() => f.ui.start(home));
  const [key] = [...f.ui.starts.entries()].at(-1)!;
  act(() => f.ui.starts.edit(key,{prompt:"saved"}));
  close();
  await f.reload();
  assert.deepEqual([...f.ui.starts.entries()].map(([,draft]) => draft.prompt),["saved"]);
});

test("A listing confirms a batch without a refresh request per start", async t => {
  const f = await setup(t);
  let refreshes = 0;
  Object.assign(f.app,{onRetry:() => refreshes++});
  const ids = [];
  for (let i = 0; i < 5; i++) {
    ids.push((await submitPlaced(f)).id);
  }
  f.app.rows = ids.map(id => startedSession(id,1));
  act(f.draw);
  await act(turn);
  assert.deepEqual(f.opened,ids);
  assert.equal(refreshes,0);
});

test("A square chosen before a checkout is known follows the first resolved project", async t => {
  const f = await setup(t);
  act(() => f.ui.start(undefined,square));
  const [key] = [...f.ui.starts.entries()][0];
  act(() => f.ui.starts.edit(key,{dir:"/work",prompt:"first"}));
  const button = () => f.root.querySelector<HTMLButtonElement>(".primary")!;
  await f.wait(() => !button().disabled);
  assert.match(f.root.textContent!,/On this square/);
  act(() => button().click());
  await f.wait(() => !!f.calls.length);
  const {id} = f.calls[0];
  f.reply(id);
  await f.wait(() => !!f.homes.length);
  assert.deepEqual(f.homes,[[id,home,square]]);
  await checkPlacement(f.homes[0]);
});

test("A fresh listing retries a failed reader open when the workspace has not changed", async t => {
  const f = await setup(t);
  const {id} = await submitPlaced(f);
  f.hold(true);
  f.reply(id);
  await f.wait(() => !!f.opened.length);
  await act(turn);
  act(f.draw);
  assert.deepEqual(f.opened,[id]);
  f.hold(false);
  f.app.rows = [startedSession(id,1)];
  act(f.draw);
  await act(turn);
  assert.deepEqual(f.opened,[id,id]);
  assert.equal(f.calls.length,1);
});

test("Retry after a failed home write only repeats local work", async t => {
  const f = await setup(t);
  const {id,key} = await submitPlaced(f);
  f.writable(false);
  f.reply(id);
  await f.wait(() => !!f.homes.length);
  f.writable(true);
  act(() => f.ui.starts.retry(key));
  await act(turn);
  assert.equal(f.ui.starts.get(key),undefined);
  assert.equal(f.calls.length,1);
  assert.deepEqual(f.opened,[id]);
});

test("Only the first survivor takes a removed window's pending Start in the same owner and profile", async t => {
  const f = await setup(t);
  const {key,id} = await submitPlaced(f);
  const storage = window.localStorage;
  const item = (owner:string,profile:string,win:string) =>
    "vada.field.starts.v2."+JSON.stringify(JSON.stringify([JSON.stringify([owner,profile]),win]))+"."+key;
  const current = item("owner","fixture","left");
  const removed = item("owner","fixture","right");
  const others = [item("other","fixture","right"),item("owner","other","right")];
  const saved = storage.getItem(current)!;
  for (const k of [removed,...others]) storage.setItem(k,saved);
  storage.removeItem(current);
  const empty = {tabs:[],recent:[],pins:[],selected:null};
  f.state.windows.push({...empty,id:"right"});
  f.state.revision++;
  f.publish();
  await f.reload();
  assert.equal(f.ui.starts.get(key),undefined);
  f.state.windows.unshift({...empty,id:"first"});
  f.state.windows.pop();
  f.state.revision++;
  f.publish();
  await f.reload();
  assert.equal(f.ui.starts.get(key),undefined);
  assert.equal(storage.getItem(removed),saved);
  f.state.windows.shift();
  f.state.revision++;
  f.publish();
  assert.equal(f.ui.starts.get(key)?.pending?.id,id);
  await f.reload();
  assert.equal(storage.getItem(removed),null);
  for (const k of others) assert.equal(storage.getItem(k),saved);
  assert.equal(f.calls.length,1);
  act(() => f.ui.starts.retry(key));
  await f.wait(() => f.calls.length === 2);
  assert.deepEqual(f.calls[1],f.calls[0]);
  f.reply(id);
  await f.wait(() => !!f.opened.length);
  await f.reload();
  assert.deepEqual(f.homes,[[id,home,square]]);
  assert.deepEqual(f.opened,[id]);
});

test("Restart recovers orphaned v1 drafts and both confirmation journals once", async t => {
  const f = await setup(t);
  const orphan = JSON.stringify([scope,"gone"]);
  const origin = {project:home.id,name:home.name,host:home.host,dir:home.dir};
  const id = "b".repeat(32);
  const pending = {...origin,id,key:"old",prompt:"first",square,harness:"",model:""};
  const draft = {...origin,origin,prompt:"edited",off:true,native:false,harness:"",model:"",edited:true,pending};
  const storage = window.localStorage;
  storage.setItem("vada.field.starts.v1."+orphan,JSON.stringify([["old",draft]]));
  storage.setItem("vada.field.confirmed."+orphan,JSON.stringify([id]));
  const strip = "vada.field.tabs."+JSON.stringify([orphan,"gone"]);
  const closed = f.state.windows[0].tabs[0].id;
  const confirmed = [{id:closed,session:"present"},{id:"missing",session:"fresh"}];
  storage.setItem(strip,JSON.stringify({order:[closed,"missing"],confirmed}));
  await f.reload();
  await act(turn);
  await f.reload();
  assert.deepEqual(f.homes,[[id,home,square]]);
  assert.equal(f.calls.length,0);
  assert.deepEqual(f.opened.sort(),[id,"fresh"].sort());
  assert.equal(f.ui.starts.get("old")?.prompt,"edited");
  assert.equal(f.ui.starts.get("old")?.pending,undefined);
  assert.deepEqual(JSON.parse(storage.getItem(strip)!),{order:[closed,"missing"],confirmed:[]});
});

test("A failed orphan draft copy keeps its confirmation until the handoff can be saved", async t => {
  const f = await setup(t);
  const {key,id} = await submitPlaced(f);
  const storage = window.localStorage;
  const orphan = JSON.stringify([scope,"removed"]);
  const target = "vada.field.starts.v2."+JSON.stringify(local)+"."+key;
  const source = "vada.field.starts.v2."+JSON.stringify(orphan)+"."+key;
  const receipt = "vada.field.confirmed."+orphan;
  storage.setItem(source,storage.getItem(target)!);
  storage.removeItem(target);
  storage.setItem(receipt,JSON.stringify([id]));
  const write = storage.setItem.bind(storage);
  let full = true;
  Object.defineProperty(storage,"setItem",{value(k:string,v:string) {
    if (full && k === target) throw new Error("quota");
    write(k,v);
  }});
  await f.reload();
  assert.equal(storage.getItem(receipt),JSON.stringify([id]));
  assert.equal(JSON.parse(storage.getItem(source)!).pending.id,id);
  full = false;
  await f.reload();
  await act(turn);
  await f.reload();
  assert.equal(storage.getItem(receipt),null);
  assert.equal(storage.getItem(source),null);
  assert.equal(f.ui.starts.get(key),undefined);
  assert.deepEqual(f.homes,[[id,home,square]]);
  assert.deepEqual(f.opened,[id]);
  assert.equal(f.calls.length,1);
});
