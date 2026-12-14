import assert from "node:assert/strict";
import { test } from "node:test";
import { render } from "preact";
import { act } from "preact/test-utils";
import { InboxRow } from "../inboxrow";
import { installTestDom, removeTestDom } from "../testdom";
import { rowTarget, type Workspace } from "./contracts";
import { fixture } from "./fixture";
import { renderWorkspace } from "./workspace";
import { closeTab, connectTabs, describe, newTab, reopen, tabActions as TabActions, DesktopTabs } from "./tabs";

test("DesktopTabs equal titles and copies", async () => {
  const {app,state,bridge} = fixture();
  const rows = ["alpha","beta"].map(id => ({...app.rows[0],kind:"session" as const,id,archiveId:id,
    label:"Review",project:"/src/"+id}));
  state.windows[0].tabs = [];
  state.windows[0].selected = null;
  const controls = connectTabs(bridge,()=>{},assert.fail,()=>{});
  const stop = controls.start();
  await controls.open(rowTarget(rows[0]),"here");
  await controls.open(rowTarget(rows[1]),"here");
  await controls.open(rowTarget(rows[0]),"background");
  const [first,second,copy] = state.windows[0].tabs.slice(-3);
  assert.deepEqual([first,second,copy].map(t => {
    const {label,directory} = describe(t,rows);
    return [label,directory];
  }), [["Review","/src/alpha"],["Review","/src/beta"],["Review · 2","/src/alpha"]]);
  assert.equal(state.windows[0].selected,second.id);
  assert.notEqual(first.selectedPane,copy.selectedPane);
  assert.notEqual(first.copy,copy.copy);
  assert.equal(describe(copy,[...rows].reverse()).label,"Review · 2");
  stop();
});

test("DesktopTabs pointer gestures and pins", async t => {
  const dom = installTestDom();
  const root = document.createElement("div");
  document.body.append(root);
  t.after(() => { render(null,root); removeTestDom(dom); });
  const {app,state,bridge,commands,event,emit} = fixture();
  const w = state.windows[0];
  const row = app.rows[0];
  const actions:string[] = [];
  const warnings:string[] = [];
  const controls = connectTabs(bridge,()=>{},message => warnings.push(message),()=>{});
  const stop = controls.start();
  t.after(stop);
  w.pins.push(w.selected!);
  act(() => render(<TabActions.Provider value={(r,where) => actions.push(r.id+where)}>
    <InboxRow row={row} now={app.now} cursor={false} more={{open:false,items:[],toggle(){},close(){}}}
      onOpen={() => actions.push("open")} onSeen={() => actions.push("seen")} />
    <DesktopTabs app={app} window={w} bridge={bridge} controls={controls} windows={state.windows} views={[]} revision={1}/>
  </TabActions.Provider>,root));
  const gesture = (selector:string, type:string, button=0, ctrlKey=false) => {
    const node = root.querySelector(selector)!;
    act(() => { node.dispatchEvent(new window.MouseEvent(type,{bubbles:true,button,ctrlKey})); });
  };
  gesture("[data-row]","click",0,true);
  gesture("[data-row]","auxclick",1);
  gesture("[data-row]","click");
  gesture("[data-row]","dblclick");
  assert.deepEqual(actions,[row.id+"background",row.id+"background","open","seen"]);
  gesture("[data-pinned]","auxclick",1);
  gesture("[data-pinned]","contextmenu");
  assert.ok(root.querySelector('[role=menu] button:disabled:last-child'));
  assert.ok(!root.querySelector('[data-pinned] [aria-label="Close tab"]'));
  emit({...event,kind:"closing"});
  await controls.edit(win => closeTab(win,w.selected!));
  assert.deepEqual(warnings,["Unpin tabs before closing this window."]);
  assert.ok(!commands.some(command => command.kind === "close"));
  assert.equal(state.windows[0].recent.length,0);
  gesture("[role=menu] button","click");
  await controls.edit(win => closeTab(win,w.selected!));
  assert.equal(state.windows[0].recent[0].id,w.selected);
  emit({...event,kind:"closing"});
  await controls.edit(()=>{});
  assert.equal(commands.at(-1)?.kind,"close");
});

test("DesktopTabs transfer acknowledgement", async () => {
  const {state,bridge,emit,event,commands} = fixture();
  const source = state.windows[0];
  const tab = source.tabs[0];
  tab.panes.push(newTab({kind:"inbox"},[]).panes[0]);
  state.windows.push({id:"right",selected:null,tabs:[],pins:[],recent:[]});
  let shown: Workspace = state;
  const controls = connectTabs(bridge,next => { shown = next; },assert.fail,()=>{});
  const stop = controls.start();
  await controls.move(tab.id,"right");
  const request = commands.at(-1);
  assert.ok(request?.kind === "transfer" && request.destination === "right" && request.tab === tab.id);
  assert.deepEqual(shown.windows[0].tabs[0],tab);
  emit({...event,kind:"committed",transfer:request.transfer,revision:2});
  assert.deepEqual(shown.windows[0].tabs[0],tab);
  const next = structuredClone(state);
  next.revision++;
  next.windows[1].tabs.push(next.windows[0].tabs.shift()!);
  next.windows[1].selected = tab.id;
  next.windows[0].selected = next.windows[0].tabs[0].id;
  emit({...event,kind:"snapshot",state:next});
  assert.deepEqual(shown.windows[1].tabs,[tab]);
  assert.ok(!shown.windows[0].tabs.some(t => t.id === tab.id));
  emit({...event,kind:"offer",source:"right",tab:tab.id,transfer:"back"});
  await controls.edit(()=>{});
  const ack = commands.at(-1);
  assert.ok(ack?.kind === "ack" && ack.decision === "accept" && ack.transfer === "back");
  stop();
});

test("DesktopTabs undo same view", async () => {
  const {state,bridge} = fixture();
  const original = state.windows[0].tabs[0];
  original.panes[0].draft = "unsent";
  original.panes[0].anchor = {entry:"turn",offset:74};
  const controls = connectTabs(bridge,()=>{},assert.fail,()=>{});
  const stop = controls.start();
  await controls.edit(w => closeTab(w,original.id));
  assert.deepEqual(state.windows[0].recent,[original]);
  await controls.edit(w => reopen(w,original.id));
  const restored = state.windows[0];
  assert.equal(restored.selected,original.id);
  assert.deepEqual(restored.tabs.at(-1),original);
  assert.deepEqual(restored.recent,[]);
  stop();
});

test("DesktopTabs retained views share live inputs and only the active pane owns focus", async t => {
  const dom = installTestDom();
  const root = document.createElement("div");
  document.body.append(root);
  t.after(() => { render(null, root); removeTestDom(dom); });
  const {app, bridge, state, emit, event} = fixture();
  const win = state.windows[0];
  const active = win.tabs[0];
  const controls = renderWorkspace(app, {
    bridge,
    restore: () => ({availability:"ready",row:app.rows[0]}),
    content: ({view}) => {
      assert.ok(view.app.clients === app.clients && view.retained);
      return <span data-owner={view.owner?.pane}>{view.history.address.entry?.kind}</span>;
    },
    labels: ({view}) => <span data-label={view.tab.id}/>,
  });
  await act(async () => { render(controls, root); });
  // Drive the host subscription explicitly, independent of IPC scheduling.
  act(() => emit({...event, kind:"snapshot",state}));
  assert.equal(root.querySelectorAll(".dt-pane span").length,win.tabs.length);
  assert.equal(root.querySelector("[data-owner]")?.getAttribute("data-owner"),active.selectedPane);
  assert.equal(root.querySelector("[data-owner]")?.textContent,app.rows[0].kind);
  act(() => root.querySelector<HTMLButtonElement>('[aria-label="Window menu"]')!.click());
  assert.equal(root.querySelector("[data-label]")?.getAttribute("data-label"),active.id);
  act(() => emit({...event,kind:"deactivated"}));
  assert.equal(root.querySelectorAll("[data-owner]").length,0);
});
