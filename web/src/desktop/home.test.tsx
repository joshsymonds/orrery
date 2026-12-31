import assert from "node:assert/strict";
import { test, type TestContext } from "node:test";
import { create } from "@bufbuild/protobuf";
import { render } from "preact";
import { act } from "preact/test-utils";
import { installTestDom, removeTestDom } from "../testdom";
import { turn, until } from "../testwait";
import { mockTimers } from "../testclock";
import { HostStatusResponseSchema } from "../gen/vada/v1/vada_pb";
import { startedSession } from "../started";
import { renderClient } from "../fieldworkspace";
import { fixture } from "./fixture";
import { renderWorkspace } from "./workspace";
import { newTab } from "./tabs";
import { assignmentOrder } from "./ribbons";
import { strip } from "./sync";
import { rowTarget } from "./contracts";

function home(t: TestContext) {
  const dom = installTestDom();
  const root = document.createElement("div");
  document.body.append(root);
  t.after(async () => {
    await act(() => render(null,root));
    await removeTestDom(dom);
  });
  const {app,state,bridge,commands} = fixture();
  const win = () => state.windows[0];
  Object.assign(win(), {tabs:[],selected:null});
  const host = create(HostStatusResponseSchema,{ownerScope:"owner",host:"local",hosts:[{name:"local",reachable:true}]});
  const views: unknown[] = [];
  const seen: unknown[] = [];
  const write = app.clients.control.seen;
  app.clients.control.seen = (req,opts) => { seen.push(req.id); return write(req,opts); };
  const row = (id:string, project="/a/code", repositoryId="a") => ({
    ...startedSession(id,1),label:id,host:"local",project,repositoryId,unseen:true,
  });
  const draw = async () => {
    await act(async () => {
      render(renderClient({...app,host,answered:true,onViewing:v => views.push(v)}, {bridge}),root);
      await turn();
    });
    await act(turn);
  };
  const visible = (selector:string) => root.querySelector<HTMLElement>(".dt-view:not([hidden]) "+selector);
  const click = async (selector:string) => {
    const button = root.querySelector<HTMLElement>(selector);
    assert.ok(button, selector);
    await act(async () => { button.click(); await turn(); });
    await act(turn);
  };
  app.clients.host.status = async () => host;
  return {root,app,win,host,row,draw,click,visible,seen,views,commands};
}

test("Empty Electron home persists a private Field and opens the native reader before checkout discovery", async t => {
  const {root,app,win,row,draw,click,visible,views,seen} = home(t);
  let discovery = 0;
  app.clients.host.status = () => { discovery++; return new Promise(() => {}); };
  app.rows = [row("Older chat"), {...row("Hidden"),archived:true}];
  await draw();
  assert.ok(visible(".desktop-content .fp-board"));
  assert.equal(root.querySelectorAll(".dt-bar").length,1);
  assert.ok(!root.querySelector(".ft-bar, .field-entry, .fw-thread"));
  assert.equal(win().tabs.length,1);
  assert.deepEqual(strip(win()),[]);
  const initial = win().selected;
  assert.match(root.querySelector(".dt-bar [role=tab]")!.textContent!,/Field.*code/);
  await until(t.signal,()=>views.length>0,"Field presence report",{step:()=>act(turn)});
  assert.deepEqual(views.at(-1),{case:undefined});
  await click(".fp-chats");
  assert.match(visible(".fp-panel")!.textContent!,/Older chat/);
  assert.doesNotMatch(visible(".fp-panel")!.textContent!,/Hidden/);
  assert.deepEqual(seen,[]);
  await click(".fp-panel .fp-row");
  await click(".fp-node");
  assert.ok(visible(".reader"));
  assert.deepEqual(win().tabs.map(tab => tab.panes[0].target),[{kind:"inbox"},rowTarget(app.rows[0])]);
  assert.equal(win().tabs[1].accent,assignmentOrder[0]);
  assert.deepEqual(views.at(-1),{case:"viewingSession",value:"Older chat"});
  await click("[data-home] [role=tab]");
  assert.equal(win().selected,initial);
  assert.deepEqual(views.at(-1),{case:undefined});
  await click('[aria-label="New tab"]');
  assert.ok(visible(".fp-board"));
  assert.equal(discovery,1);
});

test("A marker reselects a moved conversation in the other side of an existing split", async t => {
  const {app,win,row,draw,click,visible} = home(t);
  const left = row("Moved");
  const right = row("Peer");
  app.rows = [left,right];
  const tab = newTab({kind:"pane",host:"former",pane:"%2",session:left.id},[]);
  tab.panes[0].draft = "unsent";
  tab.panes.push(newTab(rowTarget(right),[]).panes[0]);
  tab.selectedPane = tab.panes[1].id;
  const field = newTab({kind:"inbox"},[tab]);
  win().tabs = [tab,field];
  win().selected = field.id;
  await draw();
  await click(".fp-chats");
  const item = [...visible(".fp-panel")!.querySelectorAll<HTMLElement>(".fp-row")].find(el=>el.textContent?.includes(left.id));
  assert.ok(item);
  await act(async () => { item.click(); await turn(); });
  await click(".fp-node[data-highlight=true]");
  assert.equal(win().tabs.length,2);
  assert.equal(win().selected,tab.id);
  assert.equal(win().tabs[0].selectedPane,tab.panes[0].id);
  assert.ok(visible(".dock-input textarea"));
  assert.equal((visible(".dock-input textarea") as HTMLTextAreaElement).value,"unsent");
});

test("Direct fleet and repository actions use unique role identities, including an unconfigured Shipper", async t => {
  const {app,win,row,draw,click,visible} = home(t);
  const ship = {...row("a-shipper"),serviceRole:"shipper",roleStatus:"Unconfigured"};
  const other = {...row("b-shipper","/b/code","b"),serviceRole:"shipper"};
  const fleet = {...row("fleet","",""),serviceRole:"scheduler"};
  app.rows = [ship,other,fleet];
  await draw();
  await click("[data-role=shipper]");
  assert.deepEqual(win().tabs.at(-1)?.panes[0].target,rowTarget(ship));
  await click("[data-home] [role=tab]");
  app.rows = [ship,{...row("copy"),serviceRole:"shipper"},row("Shipper"),fleet];
  await draw();
  await click("[data-role=shipper]");
  assert.match(visible("[role=status]")!.textContent!,/multiple|ambiguous/i);
  assert.equal(win().tabs.length,2);
  app.rows = [row("Shipper"),fleet];
  await draw();
  await click("[data-role=shipper]");
  assert.match(visible("[role=status]")!.textContent!,/no shipper/i);
  await click("[data-role=scheduler]");
  assert.deepEqual(win().tabs.at(-1)?.panes[0].target,rowTarget(fleet));
});

test("Projectless chats and Scheduler remain available with no checkouts", async t => {
  const {app,win,row,draw,click,visible} = home(t);
  const fleet = {...row("fleet","",""),serviceRole:"scheduler"};
  app.rows = [row("Detached","",""),fleet];
  await draw();
  await click(".fp-chats");
  assert.match(visible(".fp-panel")!.textContent!,/Detached/);
  await click("[data-role=scheduler]");
  assert.deepEqual(win().tabs.at(-1)?.panes[0].target,rowTarget(fleet));
});

test("A new owner gets a separate home before discovery and cannot inherit an open native draft", async t => {
  const {app,win,row,host,draw,click,visible,root} = home(t);
  app.clients.host.status = () => new Promise(() => {});
  const reader = newTab(rowTarget(row("same-id")),[]);
  reader.label = "Private notes";
  reader.panes[0].draft = "original question";
  win().tabs = [reader];
  win().selected = reader.id;
  app.rows = [row("same-id")];
  await draw();
  const draft = () => (visible(".dock-input textarea") as HTMLTextAreaElement | null)?.value;
  assert.equal(draft(),"original question");
  host.ownerScope = "second";
  await draw();
  assert.ok(visible(".fp-board"));
  assert.doesNotMatch(root.textContent!,/Private notes/);
  await click(".fp-node");
  assert.equal(draft(),"");
  host.ownerScope = "owner";
  await draw();
  assert.equal(draft(),"original question");
});

test("A private checkout survives restart in each Field, without changing Inbox sync or labels", async t => {
  const {app,row,host,draw,click,visible,root,win} = home(t);
  app.rows = [row("one"),row("two","/b/code","b")];
  app.clients.host.status = async () => create(HostStatusResponseSchema,{ownerScope:host.ownerScope,
    hosts:[{name:"local",reachable:true,checkouts:[
      {dir:"/a/code",repositoryId:"a"},{dir:"/other/code",repositoryId:"a"},{dir:"/b/code",repositoryId:"b"},
    ]}]});
  await draw();
  const checkout = () => visible('[aria-label="Active checkout"]') as HTMLSelectElement;
  await act(async () => {
    checkout().value = "1";
    checkout().dispatchEvent(new window.Event("change",{bubbles:true}));
    await turn();
  });
  await click('[aria-label="New tab"]');
  const shared = win().tabs[1];
  shared.label = "My square";
  assert.deepEqual(strip(win()).map(tab => [tab.label,tab.targets[0].inbox]),[["My square",true]]);
  assert.doesNotMatch(JSON.stringify(strip(win())),/code|Field|checkout/);
  await act(() => render(null,root));
  await draw();
  assert.equal(checkout().value,"0");
  assert.match(root.querySelector('[role=tab][aria-selected=true]')!.textContent!,/My square/);
  await click("[data-home] [role=tab]");
  assert.equal(checkout().value,"1");
  assert.match(checkout().selectedOptions[0].textContent!,/other/);
});

for (const replyFirst of [true,false]) for (const commit of [true,false]) {
  test("Empty destination waits for transfer before creating a home, commit="+commit+", reply first="+replyFirst,async t => {
    const dom = installTestDom();
    const root = document.createElement("div");
    document.body.append(root);
    t.after(async () => { render(null,root); await removeTestDom(dom); });
    const {app,bridge,state,emit,event} = fixture();
    const dest = state.windows[0];
    const tab = dest.tabs[0];
    const source = {...dest,id:"right",tabs:[tab],pins:[tab.id]};
    state.windows.push(source);
    dest.tabs = [];
    dest.selected = null;
    const revision = state.revision;
    let ackRevision: number | undefined;
    const invoke = bridge.invoke;
    bridge.invoke = async cmd => {
      const envelope = {...event,request:cmd.request};
      if (cmd.kind === "hello") {
        const welcome = {...envelope,kind:"welcome" as const,capabilities:cmd.requested};
        const deliver = async () => {
          emit({...event,kind:"snapshot",state:structuredClone(state)});
          await turn();
          emit({...event,kind:"activated"});
          emit({...event,kind:"offer",transfer:"incoming",source:"right",tab:tab.id});
          emit(welcome);
        };
        if (replyFirst) void turn().then(deliver);
        else await deliver();
        return welcome;
      }
      if (cmd.kind === "ack") {
        ackRevision = state.revision;
        if (commit && revision === state.revision && cmd.decision === "accept") {
          Object.assign(dest,{tabs:[tab],selected:tab.id,pins:[tab.id]});
          Object.assign(source,{tabs:[],selected:null,pins:[]});
          state.revision++;
          emit({...event,kind:"snapshot",state:structuredClone(state)});
          return {...envelope,kind:"committed",transfer:cmd.transfer,revision:state.revision};
        }
        return {...envelope,kind:"cancelled",transfer:cmd.transfer,revision:state.revision};
      }
      return invoke(cmd);
    };
    render(renderWorkspace(app,{bridge,content:()=> <span/>}),root);
    await until(t.signal,()=>ackRevision !== undefined && state.windows[0].tabs.length > 0 &&
      !!root.querySelector("[role=tab]"),"transfer decision and visible destination",{step:turn});
    assert.equal(ackRevision,revision);
    if (commit) assert.ok(!root.querySelector("[role=alert]"));
    assert.deepEqual(state.windows[0].tabs.map(t => t.panes[0].target),[commit ? tab.panes[0].target : {kind:"inbox"}]);
    assert.deepEqual(source.pins,commit ? [] : [tab.id]);
    assert.deepEqual(state.windows[0].pins,commit ? [tab.id] : []);
  });
}

test("Two Fields share discovery and home reads, and only the opened distant chat gets a dwell", async t => {
  const {app,row,draw,visible,click,seen,views} = home(t);
  let discovery = 0;
  app.clients.host.status = () => { discovery++; return new Promise(() => {}); };
  app.rows = Array.from({length:100},(_,i) => row("Quiet "+i));
  const storage = t.mock.method(Object.getPrototypeOf(window.localStorage) as Storage,"getItem");
  const reads = () => storage.mock.calls.filter(c => String(c.arguments[0]).startsWith("vada.field.home.")).length;
  Object.defineProperty(document,"hasFocus",{value:()=>true});
  mockTimers(t,["setTimeout","Date"]);
  const dwell = () => act(async () => {
    document.dispatchEvent(new window.Event("pointermove"));
    t.mock.timers.tick(1100);
    await turn();
  });
  await draw();
  const once = reads();
  assert.ok(once <= app.rows.length);
  await click('[aria-label="New tab"]');
  app.rows = [...app.rows].reverse();
  await draw();
  app.rows = app.rows.map((r,i) => i === 2 ? {...r,unseen:false} : r);
  await draw();
  assert.equal(reads(),once);
  assert.equal(discovery,1);
  const active = ".dt-view:not([hidden]) ";
  const find = async () => {
    await click(active+".fp-chats");
    const input = visible('[aria-label="Find conversation"]') as HTMLInputElement;
    await act(() => {
      input.value = "Quiet 99";
      input.dispatchEvent(new Event("input",{bubbles:true}));
    });
    const results = visible(".fp-panel")!.querySelectorAll(".fp-row");
    assert.equal(results.length,1);
    assert.match(results[0].textContent!,/Quiet 99/);
    return results[0].textContent!;
  };
  assert.match(await find(),/Unread/);
  await dwell();
  assert.deepEqual(seen,[]);
  assert.deepEqual(views.at(-1),{case:undefined});
  await click(active+".fp-panel .fp-row");
  await click(active+".fp-node[data-highlight=true]");
  await dwell();
  assert.deepEqual(seen,["Quiet 99"]);
  assert.deepEqual(views.at(-1),{case:"viewingSession",value:"Quiet 99"});
  await click("[data-home] [role=tab]");
  assert.doesNotMatch(await find(),/Unread/);
  app.rows = app.rows.map(r=>r.id==="Quiet 99" ? {...r,changed:12} : r);
  await draw();
  assert.match(visible(".fp-panel .fp-row")!.textContent!,/Unread/);
  await dwell();
  assert.deepEqual(seen,["Quiet 99"]);
});

test("A prior desktop must update before opening profiles with owner and recovery data", async t => {
  const dom = installTestDom();
  const root = document.createElement("div");
  t.after(async () => { render(null,root); await removeTestDom(dom); });
  const {app,bridge,commands} = fixture();
  const prior = {scope:bridge.scope,invoke:bridge.invoke,subscribe:bridge.subscribe};
  render(renderClient(app,{bridge:prior}),root);
  await turn();
  assert.match(root.querySelector("[role=alert]")?.textContent ?? "",/update.*relaunch/i);
  assert.deepEqual(commands,[]);
  render(renderClient(app,{bridge}),root);
  await turn();
  assert.equal(root.querySelectorAll("[role=tab]").length,3);
});

test("A changed checkout cannot silently route a new question to the old Shipper", async t => {
  const {app,row,draw,click,visible,win,host} = home(t);
  const old = {...row("old"),serviceRole:"shipper"};
  const next = {...row("next","/a/code","b"),serviceRole:"shipper"};
  app.rows = [row("Listed"),old,next];
  let finish!: (response:typeof host) => void;
  app.clients.host.status = () => new Promise(resolve => { finish = resolve; });
  await draw();
  await act(async () => {
    const current = create(HostStatusResponseSchema,{ownerScope:"owner",hosts:[
      {name:"local",reachable:true,checkouts:[{dir:"/a/code",repositoryId:"b"}]},
    ]});
    app.clients.host.status = async () => current;
    finish(current);
    await turn();
  });
  await click("[data-role=shipper]");
  assert.equal(win().tabs.length,1);
  assert.match(visible("[role=status]")!.textContent!,/checkout.*changed/i);
  await click(".fp-project");
  await click('[data-menu="projects"] .fp-row:not([aria-current=true])');
  await click("[data-role=shipper]");
  assert.deepEqual(win().tabs.at(-1)?.panes[0].target,rowTarget(next));
});

test("Restored Fields share one window handshake", async t => {
  const {draw,win,commands} = home(t);
  win().tabs = Array.from({length:8},()=>newTab({kind:"inbox"},[]));
  win().selected = win().tabs[0].id;
  await draw();
  assert.equal(commands.filter(c=>c.kind==="hello").length,1);
});

test("First launch under another account parks the reader matching a previous owner's journal",async t => {
  const {app,draw,win,row,host,root,visible} = home(t);
  const reader = newTab(rowTarget(row("session")),[]);
  reader.panes[0].draft = "native secret";
  reader.label = "private title";
  win().tabs = [reader];
  win().selected = reader.id;
  const scope = JSON.stringify(["owner","fixture"]);
  const key = "vada.field.read."+JSON.stringify([scope,"session",reader.id]);
  window.localStorage.setItem(key,JSON.stringify({draft:"legacy secret"}));
  host.ownerScope = "second";
  app.rows = [];
  await draw();
  assert.ok(visible(".fp-board"));
  assert.doesNotMatch(root.textContent!,/private title/);
  assert.ok(window.localStorage.getItem(key));
  host.ownerScope = "owner";
  app.rows=[row("session")];
  await draw();
  await until(t.signal,()=>!window.localStorage.getItem(key),"committed journal recovery",{step:()=>act(turn)});
  const drafts = () => win().tabs.filter(t=>t.owner===scope).map(t=>t.panes[0].draft).sort();
  assert.deepEqual(drafts(),["legacy secret","native secret"]);
  await act(()=>render(null,root));
  await draw();
  assert.deepEqual(drafts(),["legacy secret","native secret"]);
});

test("A remapped checkout cannot reopen the old Shipper from the selected Field",async t => {
  const {app,draw,win,click,row,host,visible} = home(t);
  let repositoryId = "a";
  app.clients.host.status = async () => create(HostStatusResponseSchema,{ownerScope:host.ownerScope,
    hosts:[{name:"local",reachable:true,checkouts:[{dir:"/a/code",repositoryId}]}]});
  const ship = {...row("alpha"),serviceRole:"shipper"};
  app.rows=[ship];
  await draw();
  const status = app.clients.host.status;
  app.clients.host.status = async () => { throw Error("offline"); };
  await click("[data-role=shipper]");
  assert.equal(win().tabs.length,1);
  assert.match(visible(".dt-field-note")!.textContent!,/discovery failed/i);
  app.clients.host.status = status;
  repositoryId = "b";
  app.rows=[{...ship,project:"/retired/code"},{...row("beta","/other/code","b"),serviceRole:"shipper"}];
  await draw();
  await click("[data-role=shipper]");
  assert.equal(win().tabs.length,1);
  assert.match(visible(".dt-field-note")!.textContent!,/changed/);
});

test("An unbound shell is not an actionable live conversation",async t => {
  const {app,row,draw,visible} = home(t);
  app.rows=[{...row("shell"),kind:"pane",archiveId:"",archiveKind:"none",unbound:true,state:""}];
  await draw();
  assert.ok(visible(".fp-board"));
  assert.ok(!visible(".fp-node"));
});

test("An absent confirmed conversation replays its square before its list row arrives",async t => {
  const {app,draw,host,row,click} = home(t);
  const key = "vada.field.home."+JSON.stringify([JSON.stringify(["owner","fixture"]),"absent"]);
  const saved = {host:"local",dir:"/a/code",repositoryId:"a",square:{x:60,y:30}};
  window.localStorage.setItem(key,JSON.stringify(saved));
  const attempted:string[] = [];
  Object.defineProperty(window,"indexedDB",{configurable:true,value:{open:(name:string)=>{
    attempted.push(name);
    throw new Error("test storage offline");
  }}});
  app.clients.host.status = async () => create(HostStatusResponseSchema,{ownerScope:host.ownerScope,
    hosts:[{name:"local",reachable:true,checkouts:[{dir:"/a/code",repositoryId:"a"}]}]});
  app.rows=[row("other")];
  await draw();
  await click('[aria-label="New tab"]');
  assert.match(document.querySelector(".dt-view:not([hidden]) .dt-field-note")?.textContent ?? "",/save the square/i);
  assert.deepEqual(JSON.parse(window.localStorage.getItem(key)!),saved);
  assert.ok(attempted.includes("vada.field"));
});

test("A clock redraw with the same inventory does not rebuild Field previews",async t => {
  const {app,row,draw} = home(t);
  let reads = 0;
  app.rows = [ {...row("first"), get summary() { reads++; return "preview"; }} ];
  await draw();
  const before = reads;
  assert.ok(before>0);
  app.now++;
  await draw();
  assert.equal(reads,before);
});

test("A retired reader does not borrow its replacement's native title or unread badge", async t => {
  const {app,row,win,draw,root,visible} = home(t);
  const replacement = {...row("replacement"),id:"%1",kind:"pane" as const,archiveId:"",liveIdentity:"new"};
  const reader = newTab(rowTarget(replacement),[]);
  reader.panes[0].draft="private";
  win().tabs=[reader];
  win().selected=reader.id;
  app.rows=[replacement];
  await draw();
  assert.ok(visible('[aria-label="Saved draft"]'));
  assert.doesNotMatch(document.title,/replacement/);
  assert.doesNotMatch(root.querySelector(".dt-bar")!.textContent!,/replacement/);
  assert.ok(!root.querySelector("[data-tab][data-unread]"));
});

test("A listed Shipper and Scheduler open on a fresh Field while discovery is pending",async t => {
  const {app,draw,win,click,row} = home(t);
  const ship = {...row("alpha"),serviceRole:"shipper"};
  const fleet = {...row("fleet","",""),serviceRole:"scheduler"};
  app.rows = [ship,fleet];
  app.clients.host.status = () => new Promise(() => {});
  await draw();
  await click("[data-role=shipper]");
  assert.deepEqual(win().tabs.at(-1)?.panes[0].target,rowTarget(ship));
  await click("[data-home] [role=tab]");
  await click("[data-role=scheduler]");
  assert.deepEqual(win().tabs.at(-1)?.panes[0].target,rowTarget(fleet));
});

for (const project of ["/retired/legacy","/work/manual"])
test("A restored Field verifies its saved checkout during cold discovery with alpha at "+project,async t => {
  const {app,draw,root,win,click,row,host,visible} = home(t);
  const dir = "/work/manual";
  const inventory = (repositoryId:string) => create(HostStatusResponseSchema,{ownerScope:host.ownerScope,
    hosts:[{name:"local",reachable:true,checkouts:[{dir,repositoryId}]}]});
  const alpha = {...row("alpha",dir,"one"),serviceRole:"shipper"};
  app.rows = [alpha];
  app.clients.host.status = async () => inventory("one");
  await draw();
  await act(() => render(null,root));

  app.rows = [{...alpha,project},{...row("beta","/other/manual","two"),serviceRole:"shipper"}];
  let finish!: (response:typeof host) => void;
  const pending = new Promise<typeof host>(resolve => { finish = resolve; });
  app.clients.host.status = () => pending;
  await draw();
  await click("[data-role=shipper]");
  assert.equal(win().tabs.length,1);
  await act(async () => { finish(inventory("two")); await turn(); });
  assert.equal(win().tabs.length,1);
  assert.match(visible(".dt-field-note")!.textContent!,/checkout changed/i);
});

for (const during of ["remap","duplicate","removed","another tab","unchanged"])
test("Shipper rechecks listing after lookup: "+during,async t => {
  const {app,draw,root,win,click,row,host,visible} = home(t);
  const dir = "/work/manual";
  const inventory = (repositoryId:string) => create(HostStatusResponseSchema,{ownerScope:host.ownerScope,
    hosts:[{name:"local",reachable:true,checkouts:[{dir,repositoryId}]}]});
  const alpha = {...row("alpha",dir,"one"),serviceRole:"shipper"};
  app.rows = [alpha];
  app.clients.host.status = async () => inventory("one");
  await draw();
  await act(() => render(null,root));

  let finish!: (response:typeof host) => void;
  const pending = new Promise<typeof host>(resolve => { finish = resolve; });
  app.clients.host.status = () => pending;
  await draw();
  await click("[data-role=shipper]");
  assert.equal(win().tabs.length,1);
  if (during === "another tab") await click('[aria-label="New tab"]');
  const beta = {...row("beta",dir,"two"),serviceRole:"shipper"};
  app.rows = during === "remap" ? [{...alpha,project:"/retired/legacy"},beta]
    : during === "duplicate" ? [alpha,{...beta,repositoryId:"one"}]
    : during === "removed" ? [row("chat",dir,"one")] : [{...alpha}];
  await draw();
  await act(async () => { finish(host); await turn(); });
  const field = {kind:"inbox"};
  assert.deepEqual(win().tabs.map(t=>t.panes[0].target),during === "unchanged" ? [field,rowTarget(alpha)]
    : during === "another tab" ? [field,field] : [field]);
  if (during === "remap") assert.match(visible(".dt-field-note")!.textContent!,/checkout changed/i);
});
