import assert from "node:assert/strict";
import {test} from "node:test";
import {installTestDom,removeTestDom} from "../testdom";
import {startedSession} from "../started";
import {rowTarget, type HostEvent} from "./contracts";
import {fixture} from "./fixture";
import {bindLivePane,restoreConversation} from "./restore";
import {connectTabs,newTab} from "./tabs";

test("Explicit duplicate and window transfer carry live identity only while verified",async t => {
  const dom = installTestDom();
  t.after(()=>removeTestDom(dom));
  const source = fixture();
  const dest = fixture();
  const row = {...startedSession("%1",1),host:"dock",kind:"pane" as const,archiveId:"",liveIdentity:"first"};
  const target = rowTarget(row);
  source.app.rows=dest.app.rows=[row];
  const initial = newTab(target,[]);
  initial.panes[0].anchor={entry:"scroll",offset:15};
  const pane = initial.panes[0];
  const originalAnchor = pane.anchor;
  pane.anchor=null;
  assert.ok(bindLivePane(pane,row,source.app));
  pane.anchor=originalAnchor;
  pane.draft="source only";
  const win=source.state.windows[0];
  Object.assign(win,{tabs:[initial],selected:initial.id});
  const from=connectTabs(source.bridge,()=>{},assert.fail,()=>{},"",()=>source.app);
  t.after(from.start());
  await from.flush();
  await from.open(target,"here",{original:initial,app:source.app});
  const copy=source.state.windows[0].tabs[1];
  assert.equal(copy.panes[0].draft,"");
  assert.deepEqual(copy.panes[0].anchor,originalAnchor);
  assert.equal(restoreConversation(copy.panes[0],source.app).availability,"ready");

  const destination=dest.bridge.scope.window;
  const origin={...source.state.windows[0],id:"right"};
  const to=connectTabs(dest.bridge,()=>{},assert.fail,()=>{},"",()=>dest.app);
  t.after(to.start());
  await to.flush();
  await from.move(initial.id,"new");
  const transfer=source.commands.find(c=>c.kind==="transfer");
  assert.ok(transfer && "live" in transfer);
  const event:HostEvent={...dest.event,kind:"offer",source:origin.id,tab:initial.id,
    live:transfer.live,transfer:transfer.transfer};
  dest.emit({...dest.event,kind:"snapshot",state:{...dest.state,revision:5,windows:[
    {id:destination,tabs:[],recent:[],pins:[],selected:null},origin,
  ]}});
  const invoke=dest.bridge.invoke;
  dest.bridge.invoke=async cmd=>{
    if (cmd.kind!=="ack") return invoke(cmd);
    assert.equal(cmd.decision,"accept");
    return {...dest.event,request:cmd.request,kind:"committed",revision:5,transfer:cmd.transfer};
  };
  dest.emit(event);
  await to.flush();
  assert.equal(restoreConversation(pane,dest.app).availability,"ready");
  dest.app.rows=[{...row,liveIdentity:"replacement"}];
  assert.notEqual(restoreConversation(pane,dest.app).availability,"ready");
  dest.app.rows=[row];
  assert.notEqual(restoreConversation(pane,dest.app).availability,"ready");
});
