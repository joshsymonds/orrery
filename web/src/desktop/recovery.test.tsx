import assert from "node:assert/strict";
import { test, type TestContext } from "node:test";
import { render } from "preact";
import { act } from "preact/test-utils";
import { deviceStorageKey } from "../device";
import { draftDigest, pendingSays } from "../pendingsay";
import { installTestDom, removeTestDom } from "../testdom";
import { setPaneDraft, validWorkspace } from "./contracts";
import { fixture } from "./fixture";
import { useRecovery } from "./recovery";
import { closeTab, connectTabs, newTab } from "./tabs";

const scope = JSON.stringify(["owner","fixture"]);
const anchor = {entry:"last",offset:-4};

async function settle(root: HTMLElement) {
  for (let i = 0; i < 50 && root.textContent !== "ready"; i++) {
    await act(async () => { await new Promise(resolve => setTimeout(resolve,1)); });
  }
  assert.equal(root.textContent,"ready");
}

function setup(t: TestContext) {
  const dom = installTestDom();
  const root = document.createElement("div");
  t.after(() => { render(null,root); removeTestDom(dom); });
  const {bridge,state,commands,emit,event} = fixture();
  const win = state.windows[0];
  const tab = newTab({kind:"session",session:"s"},[]);
  tab.owner = scope;
  win.tabs = [tab];
  win.selected = tab.id;
  const storage = window.localStorage;
  storage.setItem(deviceStorageKey,"device");
  const says = pendingSays(storage);
  const key = (copy = tab.id, owner = scope, session = "s") => "vada.field.read."+JSON.stringify([owner,session,copy]);
  const errors: string[] = [];
  async function launch(owner = scope) {
    let visible!: typeof state;
    const controls = connectTabs(bridge,next => { visible = next; },message => errors.push(message),() => {},owner);
    const stop = controls.start();
    await controls.flush();
    function Reader() {
      return <span>{useRecovery(owner,visible,controls) === true ? "ready" : "waiting"}</span>;
    }
    await act(async () => {
      render(<Reader/>,root);
      await new Promise(resolve => setTimeout(resolve,0));
    });
    if (owner) await settle(root);
    render(null,root);
    stop();
    assert.ok(validWorkspace(state,bridge.scope));
    return visible.windows[0];
  }
  return {emit,event,state,commands,tab,storage,says,key,launch,bridge,errors};
}

test("a prior strip listing cannot claim another owner's untagged journal reader", async t => {
  const {tab,storage,says,key,launch,bridge} = setup(t);
  delete tab.owner;
  const other = JSON.stringify(["other",bridge.scope.profile]);
  const local = JSON.stringify([other,bridge.scope.window]);
  storage.setItem(key(),JSON.stringify({draft:"same",observed:"",pending:"old"}));
  storage.setItem(key()+".anchor",JSON.stringify(anchor));
  says.save({id:"old",pane:key(),session:"s",text:"",digest:await draftDigest("same"),
    seq:"9",composed:"11",accepted:false,observedPromptId:""});
  storage.setItem("vada.field.tabs."+JSON.stringify([local,bridge.scope.window]),JSON.stringify({order:[tab.id]}));
  assert.deepEqual((await launch(other)).tabs,[]);
  assert.equal(says.read("old")?.pane,key());
  const win = await launch();
  assert.equal(win.selected,tab.id);
  assert.equal(win.tabs[0].owner,scope);
  const pane = win.tabs[0].panes[0];
  assert.equal(pane.draft,"same");
  assert.equal(pane.draftPendingId,"old");
  assert.deepEqual(pane.anchor,anchor);
  assert.equal(says.read("old")?.pane,pane.id);
  assert.deepEqual((await launch(other)).tabs,[]);
  assert.deepEqual((await launch()).tabs,win.tabs);
});

test("only the right owner imports Field reply, retry sequence and anchor once", async t => {
  const {state,commands,tab,storage,says,key,launch} = setup(t);
  const pane = tab.panes[0];
  storage.setItem(key(),JSON.stringify({draft:"same",observed:"",pending:"old"}));
  storage.setItem(key()+".anchor",JSON.stringify(anchor));
  says.save({id:"old",pane:key(),session:"s",text:"",digest:await draftDigest("same"),
    seq:"9",composed:"11",accepted:false,observedPromptId:""});
  await launch("");
  await launch(JSON.stringify(["other","fixture"]));
  assert.equal(state.windows[0].tabs[0].panes[0].draft,"");
  assert.equal(says.read("old")?.pane,key());
  await launch();
  const restored = state.windows[0].tabs[0].panes[0];
  assert.deepEqual({...restored},{...pane,draft:"same",draftPromptId:"",draftPendingId:"old",anchor});
  assert.equal(says.list("s",pane.id)[0].seq,"9");
  assert.equal(storage.getItem(key()),null);
  assert.equal(storage.getItem(key()+".anchor"),null);
  setPaneDraft(restored,"later");
  restored.anchor = null;
  assert.equal(restored.draftPendingId,undefined);
  closeTab(state.windows[0],tab.id);
  await launch();
  await launch();
  assert.equal(state.windows[0].tabs.length,0);
  assert.equal(state.windows[0].recent[0].panes[0].draft,"later");
  assert.equal(commands.filter(c => c.kind === "update").length,1);
});

test("Director journals preserve conflicting native edits and each copy through transfer", async t => {
  const {state,tab,storage,key,launch} = setup(t);
  const original = tab.panes[0];
  setPaneDraft(original,"native","answer");
  original.anchor = {entry:"native",offset:3};
  const other = newTab(original.target,[tab]);
  state.windows[0].tabs.push(other);
  for (const copy of [tab,other]) {
    const id = key(JSON.stringify([copy.id,"design"]));
    storage.setItem(id,JSON.stringify({draft:copy.id,pending:"pending-"+copy.id}));
    storage.setItem(id+".anchor",JSON.stringify(anchor));
  }
  await launch();
  const win = state.windows[0];
  assert.equal(win.selected,tab.id);
  assert.deepEqual(win.tabs[0],tab);
  assert.equal(win.tabs[1].panes[0].draft,other.id);
  assert.equal(win.tabs.length,3);
  const recovered = win.tabs.pop()!;
  assert.equal(recovered.panes[0].draft,tab.id);
  assert.deepEqual(recovered.panes[0].anchor,anchor);
  state.windows.push({id:"right",tabs:[recovered],selected:recovered.id,recent:[],pins:[]});
  await launch();
  assert.equal(win.tabs.length,2);
  assert.equal(state.windows[0].tabs.length,2);
});

test("a closed split restores only its matching pane without reopening", async t => {
  const {state,tab,storage,key,launch} = setup(t);
  tab.panes.unshift(newTab({kind:"session",session:"peer"},[]).panes[0]);
  tab.selectedPane = tab.panes[0].id;
  closeTab(state.windows[0],tab.id);
  storage.setItem(key()+".anchor",JSON.stringify(anchor));
  await launch();
  assert.equal(state.windows[0].selected,null);
  assert.deepEqual(state.windows[0].recent[0].panes.map(p => p.anchor),[null,anchor]);
});

test("a refused native save leaves the journal and retry in place", async t => {
  const {state,bridge,errors,storage,key,launch,says} = setup(t);
  const invoke = bridge.invoke;
  bridge.invoke = async command => {
    if (command.kind === "update") throw new Error("offline");
    return invoke(command);
  };
  storage.setItem(key(),JSON.stringify({draft:"reply",pending:"id"}));
  says.save({id:"id",pane:key(),session:"s",text:"",digest:await draftDigest("reply"),
    seq:"9",composed:"11",accepted:false});
  await launch();
  assert.equal(errors.length,1);
  assert.ok(storage.getItem(key()));
  assert.equal(says.read("id")?.pane,key());
  bridge.invoke = invoke;
  await launch();
  assert.equal(state.windows[0].tabs[0].panes[0].draft,"reply");
  assert.equal(storage.getItem(key()),null);
});

test("restart after committing a conflict copy finds it in its new window", async t => {
  const {state,tab,storage,key,launch} = setup(t);
  setPaneDraft(tab.panes[0],"native");
  const copy = newTab(tab.panes[0].target,[tab]);
  setPaneDraft(copy.panes[0],"legacy");
  state.windows.push({id:"right",tabs:[copy],selected:copy.id,recent:[],pins:[]});
  storage.setItem(key(),JSON.stringify({draft:"legacy"}));
  storage.setItem(key()+".copy",copy.id);
  await launch();
  assert.equal(state.windows[0].tabs.length,1);
  assert.equal(storage.getItem(key()),null);
  assert.equal(storage.getItem(key()+".copy"),null);
});

test("an owner switch cancels queued migration before the initial snapshot arrives", async t => {
  const {bridge,state,key,storage} = setup(t);
  storage.setItem(key(),JSON.stringify({draft:"private",pending:"private-id"}));
  const root = document.createElement("div");
  const controls = connectTabs(bridge,() => {},assert.fail,() => {},scope);
  const stop = controls.start();
  function Reader({owner}: {owner: string}) {
    return <span>{useRecovery(owner,state,controls) === true ? "ready" : "waiting"}</span>;
  }
  await act(async () => {
    render(<Reader owner={scope}/>,root);
    render(<Reader owner=""/>,root);
    await controls.flush();
  });
  assert.equal(root.textContent,"waiting");
  assert.equal(state.windows[0].tabs[0].panes[0].draft,"");
  assert.ok(storage.getItem(key()));
  await act(async () => {
    render(<Reader owner={scope}/>,root);
    await new Promise(resolve => setTimeout(resolve,0));
  });
  await settle(root);
  assert.equal(state.windows[0].tabs[0].panes[0].draftPendingId,"private-id");
  render(null,root);
  stop();
});

test("accepted replies survive a cleared or absent journal, including a later failure", async t => {
  const {tab,storage,key,says,launch} = setup(t);
  const director = key(JSON.stringify([tab.id,"design"]));
  storage.setItem(director,JSON.stringify({draft:""}));
  for (const [id,pane] of [["sent",key()],["failed",director],["foreign",key(tab.id,"other")]]) {
    says.save({id,pane,session:"s",text:id,seq:"4",composed:"5",accepted:true,
      observedPromptId:"answer",final:id === "failed" ? "failed" : undefined});
  }
  await launch();
  assert.deepEqual(says.list("s",tab.panes[0].id).map(s => s.id).sort(),["failed","sent"]);
  assert.equal(says.read("failed")?.final,"failed");
  assert.equal(says.read("sent")?.observedPromptId,"answer");
  assert.equal(says.read("foreign")?.pane,key(tab.id,"other"));
  assert.equal(storage.getItem(director),null);
});

test("acceptance before the journal clears does not restore an already sent draft", async t => {
  const {state,storage,key,says,launch} = setup(t);
  storage.setItem(key(),JSON.stringify({draft:"reply",pending:"id"}));
  says.save({id:"id",pane:key(),session:"s",text:"reply",seq:"4",composed:"5",accepted:true});
  await launch();
  assert.equal(state.windows[0].tabs[0].panes[0].draft,"");
});

test("a conflicting anchor stays in recent without opening another reader", async t => {
  const {state,tab,storage,key,launch} = setup(t);
  tab.panes[0].anchor = {entry:"native",offset:5};
  storage.setItem(key()+".anchor",JSON.stringify(anchor));
  await launch();
  assert.deepEqual(state.windows[0].tabs,[tab]);
  assert.deepEqual(state.windows[0].recent.map(t => t.panes[0].anchor),[anchor]);
  assert.equal(storage.getItem(key()+".anchor"),null);
});

test("a full local store cannot prevent recovery of conflicting and independent replies", async t => {
  const {state,tab,storage,key,launch} = setup(t);
  setPaneDraft(tab.panes[0],"native");
  const other = newTab(tab.panes[0].target,[tab]);
  other.owner = scope;
  state.windows[0].tabs.push(other);
  for (const copy of [tab,other]) storage.setItem(key(copy.id),JSON.stringify({draft:copy.id}));
  t.mock.method(storage,"setItem",() => { throw new Error("quota"); });
  await launch();
  await launch();
  assert.deepEqual(state.windows[0].tabs.map(t => t.panes[0].draft),["native",other.id,tab.id]);
});

test("a transfer into an already ready window gates only the arriving reader", async t => {
  const {state,tab,bridge,storage,key,emit,event} = setup(t);
  const incoming = newTab(tab.panes[0].target,[tab]);
  incoming.owner = scope;
  state.windows.push({id:"right",tabs:[incoming],selected:incoming.id,recent:[],pins:[]});
  const journal = key(JSON.stringify([incoming.id,"design"]));
  storage.setItem(journal,JSON.stringify({draft:"arrived",pending:"p"}));
  const root = document.createElement("div");
  const controls = connectTabs(bridge,() => {},assert.fail,() => {},scope);
  const stop = controls.start();
  t.after(stop);
  function Reader() {
    const ready = useRecovery(scope,state,controls);
    return <div>
      {ready === true ? "ready" : ready ? [...ready].join() : "waiting"}
      {ready && state.windows[0].tabs.map(tab =>
        ready instanceof Set && ready.has(tab.id) ? null : <input key={tab.id} value={tab.panes[0].draft}/>)}
    </div>;
  }
  await act(async () => { render(<Reader/>,root); await controls.flush(); });
  await settle(root);
  const original = root.querySelector("input");
  assert.ok(original);
  state.windows.pop();
  state.windows[0].tabs.push(incoming);
  state.revision++;
  await act(async () => {
    emit({...event,kind:"snapshot",state:structuredClone(state)});
    render(<Reader/>,root);
    assert.equal(root.textContent,incoming.id);
    assert.equal(root.querySelectorAll("input").length,1);
    await new Promise(resolve => setTimeout(resolve,0));
  });
  await settle(root);
  assert.ok(original === root.querySelector("input"));
  assert.equal(root.querySelectorAll("input")[1].value,"arrived");
  render(null,root);
  assert.equal(state.windows[0].tabs[1].panes[0].draft,"arrived");
  assert.equal(state.windows[0].tabs[1].panes[0].draftPendingId,"p");
});

test("a Director's other reading positions stay restorable without mounting more conversations", async t => {
  const {state,storage,key,tab,launch} = setup(t);
  for (const entry of ["a","b","c"]) {
    const journal = key(JSON.stringify([tab.id,entry]),scope,entry);
    storage.setItem(journal+".anchor",JSON.stringify({entry,offset:4}));
  }
  await launch();
  await launch();
  assert.deepEqual(state.windows[0].tabs,[tab]);
  assert.deepEqual(state.windows[0].recent.map(t => t.panes[0].anchor?.entry).sort(),["a","b","c"]);
});

test("a failed outbox rewrite retries against the same conflict copy after restart", async t => {
  const {state,storage,key,tab,says,launch} = setup(t);
  setPaneDraft(tab.panes[0],"native");
  storage.setItem(key(),JSON.stringify({draft:"reply",pending:"id"}));
  says.save({id:"id",pane:key(),session:"s",text:"",digest:await draftDigest("reply"),
    seq:"9",composed:"11",accepted:false});
  const quota = t.mock.method(storage,"setItem",() => { throw new Error("quota"); });
  await launch();
  const copy = state.windows[0].tabs[1];
  assert.equal(copy.panes[0].draft,"reply");
  assert.ok(storage.getItem(key()));
  assert.equal(says.read("id")?.pane,key());
  quota.mock.restore();
  await launch();
  assert.equal(state.windows[0].tabs.length,2);
  assert.equal(says.read("id")?.pane,copy.panes[0].id);
  assert.equal(storage.getItem(key()),null);
});
