import { create } from "@bufbuild/protobuf";
import { HeadlessSessionSchema, HostStatusResponseSchema, SessionsWatchConversationResponseSchema } from "../gen/vada/v1/vada_pb";
import { rowsFrom } from "../rows";
import assert from "node:assert/strict";
import { test } from "node:test";
import { render } from "preact";
import { act } from "preact/test-utils";
import { InboxRow } from "../inboxrow";
import { until } from "../testwait";
import * as nav from "../testnavigation";
import { assertNone, installTestDom, removeTestDom } from "../testdom";
import { rowTarget, type Workspace } from "./contracts";
import { fixture } from "./fixture";
import { bindLivePane } from "./restore";
import accents from "./accents.json";
import { drawing } from "./ribbons";
import { renderWorkspace } from "./workspace";
import { closeTab, connectTabs, describe, newTab, reopen, tabActions as TabActions, DesktopTabs } from "./tabs";

test("New tabs alternate accents without reordering saved colors or assigning a glyph to a custom color", () => {
  const colors = Object.values(accents);
  const marks = ["Valley", "Slant", "Orbit", "Wave", "Arch", "Diamond", "Fan", "Return", "Petal", "Rise"];
  const open: ReturnType<typeof newTab>[] = [];
  for (const index of [0, 2, 4, 1, 3, 6, 5, 7, 8, 9]) {
    if (index >= colors.length) continue;
    const tab = newTab({kind:"inbox"}, open);
    assert.equal(tab.accent, colors[index]);
    assert.equal(drawing(tab.accent!.toUpperCase())?.name, marks[index]);
    open.push(tab);
  }
  assert.equal(drawing("#abcdef"), undefined);
  assert.equal(drawing(null), undefined);
});

test("Empty windows get a native Field, including after close and transfer", async t => {
  const dom = installTestDom();
  const root = document.createElement("div");
  document.body.append(root);
  t.after(() => { render(null,root); removeTestDom(dom); });
  const {app,state,bridge,commands,emit,event} = fixture();
  app.rows[0].project = "/home/user/Personal/vada/";
  app.rows[0].archiveId = "saved";
  const win = state.windows[0];
  win.recent = win.tabs.splice(0);
  win.selected = null;
  const home = () => {
    assert.equal(root.querySelectorAll("[data-home]").length,1);
    assert.ok(!root.textContent?.includes("Open Inbox"));
    assert.ok(root.querySelector("[data-home-row]"));
    assert.match(document.title,/^Field .* · Vada$/);
    assert.equal(state.windows[0].selected,state.windows[0].tabs[0].id);
    assert.equal(state.windows[0].tabs.length,1);
  };
  await act(async () => {
    render(renderWorkspace(app,{bridge,content:({view}) =>
      view.owner && view.pane.target.kind === "inbox" ?
        <button data-home-row onClick={() => view.openConversation!(app.rows[0])}/> : <span/>}),root);
    await flushBridge();
  });
  await act(flushBridge);
  home();
  const field = state.windows[0].tabs[0];
  assert.equal(commands.filter(c => c.kind === "update").length,1);
  const click = (selector: string) => act(async () => {
    root.querySelector<HTMLButtonElement>(selector)!.click();
    await flushBridge();
  });
  await click("[data-home-row]");
  const conversation = state.windows[0].tabs[1];
  assert.deepEqual(conversation.panes[0].target,rowTarget(app.rows[0]));
  assert.equal(root.querySelectorAll("[data-tab]").length,2);
  const tab = root.querySelector<HTMLElement>("[data-tab]:not([data-home])")!;
  assert.equal(tab.querySelector(".dt-lines small")?.textContent,"vada");
  assert.ok(tab.title.endsWith(app.rows[0].project));
  await click("[data-tab]:not([data-home]) [aria-label='Close tab']");
  home();
  assert.deepEqual(state.windows[0].recent,[conversation,...win.recent]);
  await click(".dt-undo");
  assert.deepEqual(state.windows[0].tabs,[field,conversation]);
  const source = state.windows[0];
  state.windows.push({...source,id:"destination",recent:[]});
  source.tabs = [];
  source.selected = null;
  state.revision++;
  act(() => emit({...event,kind:"snapshot",state:structuredClone(state)}));
  await act(flushBridge);
  home();
  assert.equal(commands.filter(c => c.kind === "update").length,5);
  assert.deepEqual(source.recent,win.recent);
});

test("Pane state survives Undo and is released after the pane leaves the window", async t => {
  const dom = installTestDom();
  const root = document.createElement("div");
  document.body.append(root);
  t.after(() => { render(null,root); removeTestDom(dom); });
  const {app,state,bridge,emit,event} = fixture();
  const win = state.windows[0];
  const first = win.tabs[0];
  let selected!: import("./context").ViewContext;
  await act(async () => {
    render(renderWorkspace(app, {bridge, content: ({view}) => {
      if (view.owner) selected = view;
      return <span/>;
    }}), root);
    await flushBridge();
  });
  const publish = () => act(async () => {
    state.revision++;
    emit({...event, kind:"snapshot", state:structuredClone(state)});
    await flushBridge();
  });
  act(() => selected.toggleSidebar!());
  assert.equal(selected.sidebar, true);
  closeTab(win, first.id);
  await publish();
  reopen(win, first.id);
  await publish();
  assert.equal(selected.pane.id, first.selectedPane);
  assert.equal(selected.sidebar, true);
  closeTab(win, first.id);
  win.recent = [];
  await publish();
  win.tabs.push(first);
  win.selected = first.id;
  await publish();
  assert.equal(selected.pane.id, first.selectedPane);
  assert.equal(selected.sidebar, false);
});

test("Plus appends a fresh Field from any selection without moving other tabs", async t => {
  const dom = installTestDom();
  const root = document.createElement("div");
  document.body.append(root);
  t.after(() => { render(null,root); removeTestDom(dom); });
  const {app,state,bridge} = fixture();
  const original = state.windows[0].tabs[0];
  original.panes[0].draft = "Keep my draft";
  await act(async () => {
    render(renderWorkspace(app,{bridge,content:({view}) => <span>{view.pane.target.kind}</span>}),root);
    await flushBridge();
  });
  const plus = root.querySelector<HTMLButtonElement>('[aria-label="New tab"]')!;
  for (const index of [0, 1]) {
    const before = state.windows[0].tabs.map(tab => tab.id);
    await act(async () => {
      root.querySelectorAll<HTMLButtonElement>("[role=tab]")[index].click();
      await flushBridge();
      plus.click();
      await flushBridge();
    });
    const win = state.windows[0];
    assert.deepEqual(win.tabs.map(tab => tab.id), [...before, win.selected]);
    assert.deepEqual(win.tabs.at(-1)!.panes[0].target,{kind:"inbox"});
    assert.deepEqual(win.tabs[0],original);
    assertNone(root.querySelector("[data-home] .dt-lines small"));
    assertNone(root.querySelector(".dt-popup"));
  }
});

test("Background opens keep click order, and duplicates and reopened tabs append", async t => {
  const {state, bridge, app} = fixture();
  const controls = connectTabs(bridge, () => {}, assert.fail, () => {});
  t.after(controls.start());
  const win = () => state.windows[0];
  const ids = () => win().tabs.map(tab => tab.id);
  const original = ids();
  const first = win().tabs[0];
  const targets = app.rows.slice(0, 2).map(rowTarget);
  for (const target of targets) await controls.open(target, "background");
  assert.deepEqual(ids().slice(0, original.length), original);
  assert.deepEqual(win().tabs.slice(-2).map(tab => tab.panes[0].target), targets);
  assert.equal(win().selected, first.id);
  const before = ids();
  await controls.open(targets[0], "here", {original:first});
  assert.deepEqual(ids(), [...before, win().selected]);
  const duplicate = win().selected;
  await controls.edit(w => closeTab(w, first.id));
  await controls.edit(w => reopen(w, first.id));
  assert.deepEqual(ids(), [...before.slice(1), duplicate, first.id]);
});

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
  const unpin = Array.from(root.querySelectorAll("button")).find(b => b.textContent === "Unpin tab");
  assert.ok(unpin);
  act(() => { unpin.click(); });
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
    content: ({view, retained}) => {
      assert.ok(view.app.clients === app.clients && retained);
      assert.equal(Object.values(view).includes(retained), false, "pane callbacks must not retain the rendered tree");
      return <span data-owner={view.owner?.pane}>{view.history.address.entry?.kind}</span>;
    },
    labels: ({view}) => <span data-label={view.tab.id}/>,
  });
  await act(async () => { render(controls, root); await flushBridge(); });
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

// Let the serialized bridge promises drain before act flushes the render.
function flushBridge() {
  return new Promise<void>(resolve => {
    const {port1,port2} = new MessageChannel();
    port1.onmessage = () => {
      port1.close();
      port2.close();
      resolve();
    };
    port2.postMessage(null);
  });
}

async function historyFixture(t: import("node:test").TestContext) {
  const dom = installTestDom();
  const root = document.createElement("div");
  document.body.append(root);
  t.after(() => { render(null, root); removeTestDom(dom); });
  const {app, bridge, state, commands} = fixture();
  const [a,b,d] = ["A","B","D"].map((archiveId,i) => ({
    ...app.rows[i], kind:"pane" as const, host:"original", id:"%"+i, archiveId,
  }));
  app.rows = [a,b,d];
  const tab = newTab(rowTarget(a),[]);
  tab.panes.push({...newTab(rowTarget(b),[]).panes[0],draft:"other pane"});
  state.windows[0].tabs = [tab];
  state.windows[0].selected = tab.id;
  let reader!: import("./context").ViewContext;
  const seen: typeof reader.pane.target[] = [];
  const show = async (...rows: typeof app.rows) => {
    app.rows = rows;
    await act(async () => {
      render(renderWorkspace(app,{bridge,content:({view}) => {
        if (view.owner) {
          reader = view;
          seen.push(view.pane.target);
        }
        return <span/>;
      }}),root);
      await flushBridge();
    });
  };
  await show(a,b,d);
  const select = (row: typeof a, mode: "push" | "replace") => act(async () => {
    reader.history.onAddress({view:"inbox",entry:{kind:"pane",host:row.host,pane:row.id}},mode);
    await flushBridge();
  });
  const button = (direction: string) => root.querySelector<HTMLButtonElement>(`[aria-label="Go ${direction}"]`)!;
  const go = (direction: string) => act(async () => { button(direction).click(); await flushBridge(); });
  const panes = () => state.windows[0].tabs[0].panes;
  const updates = () => commands.flatMap(c => c.kind === "update" ? [c.next.tabs[0].panes] : []);
  return {a,b,d,show,select,go,button,panes,updates,seen,reader:()=>reader,root};
}

test("Saving a draft and scroll position leaves retained readers alone", async t => {
  const h = await historyFixture(t);
  const renders = h.seen.length;
  await act(async () => {
    h.reader().onDraft("first", "seen");
    h.reader().onDraft("second", "seen");
    h.reader().onReading({entry:"reply",offset:21});
    await flushBridge();
  });
  assert.equal(h.seen.length, renders);
  assert.equal(h.updates().length, 1, "one save for the whole burst");
  assert.equal(h.panes()[0].draft, "second");
  assert.equal(h.panes()[0].draftPromptId, "seen");
  assert.deepEqual(h.panes()[0].anchor, {entry:"reply",offset:21});
});

test("Desktop draft and anchor bursts drain before a close, retaining the last edit of each field", async t => {
  const { state, bridge, commands } = fixture();
  const controls = connectTabs(bridge, () => {}, assert.fail, () => {});
  t.after(controls.start());
  await flushBridge();
  const tab = state.windows[0].tabs[0];
  controls.save("draft", w => { w.tabs[0].panes[0].draft = "first"; });
  await flushBridge();
  assert.equal(state.windows[0].tabs[0].panes[0].draft, "first");
  for (let n = 1; n <= 50; n++) {
    controls.save("anchor", w => { w.tabs[0].panes[0].anchor = {entry:"msg", offset:n}; });
    controls.save("draft", w => { w.tabs[0].panes[0].draft = "text " + n; });
  }
  await controls.edit(w => closeTab(w, tab.id));
  const saved = state.windows[0].recent.find(t => t.id === tab.id)!.panes[0];
  assert.equal(saved.draft, "text 50");
  assert.deepEqual(saved.anchor, {entry:"msg", offset:50});
  assert.equal(commands.filter(c => c.kind === "update").length, 3);
});

test("Desktop archive closes just the matching pane, then the last tab returns to Field", async t => {
  const h = await historyFixture(t);
  const archive = (row: typeof h.a) => act(async () => {
    h.reader().onArchived!(row);
    await flushBridge();
  });
  await archive(h.d);
  assert.equal(h.panes().length, 2);
  await archive(h.a);
  assert.equal(h.panes().length, 1);
  assert.deepEqual(h.reader().pane.target, rowTarget(h.b));
  assert.equal(h.reader().pane.draft, "other pane");
  await archive(h.b);
  await act(flushBridge);
  assert.equal(h.reader().pane.target.kind, "inbox");
  assert.equal(h.root.querySelectorAll("[data-home]").length, 1);
});

test("A late archive cannot close a pane now reading another conversation", async t => {
  const h = await historyFixture(t);
  const landed = h.reader().onArchived!;
  await h.select(h.d, "push");
  await act(async () => {
    landed(h.a);
    await flushBridge();
  });
  assert.equal(h.panes().length, 2);
  assert.deepEqual(h.reader().pane.target, rowTarget(h.d));
});

test("DesktopHistory Back rejects reused pane and recovers original session", async t => {
  const h = await historyFixture(t);
  const {a,b} = h;
  await h.select(b,"push");
  await act(async () => {
    h.reader().onDraft("unfinished");
    h.reader().onReading({entry:"message",offset:7});
    await flushBridge();
  });
  const current = structuredClone(h.panes()[0]);
  assert.equal(current.draft,"unfinished");
  assert.deepEqual(current.anchor,{entry:"message",offset:7});
  const count = h.updates().length;
  const c = {...a,archiveId:"C"};
  await h.show(c,b);
  await h.go("back");
  assert.equal(h.updates().length,count);
  assert.match(h.root.querySelector('[role="alert"]')?.textContent ?? "",/unavailable/i);
  assert.deepEqual(h.panes()[0],current);
  assert.deepEqual(h.reader().pane.target,rowTarget(b));
  assert.equal(h.button("back").disabled,false);
  assert.equal(h.button("forward").disabled,true);
  const recovered = {...a,kind:"session" as const,id:"A"};
  await h.show(c,b,recovered);
  await h.go("back");
  assert.deepEqual(h.panes()[0].target,rowTarget(recovered));
  assert.deepEqual(h.reader().history.address.entry,{kind:"session",id:"A"});
  assertNone(h.root.querySelector('[role="alert"]'));
  await h.go("forward");
  assert.deepEqual(h.panes()[0].target,rowTarget(b));
});

test("DesktopHistory Forward preserves durable session and pane isolation", async t => {
  const h = await historyFixture(t);
  const {a,b,d} = h;
  const other = structuredClone(h.panes()[1]);
  await h.select(b,"push");
  await h.select(d,"replace");
  await h.go("back");
  assert.deepEqual(h.panes()[0].target,rowTarget(a));
  const count = h.updates().length;
  const c = {...d,archiveId:"C"};
  const moved = {...d,host:"new",id:"%9"};
  await h.show(a,b,c,moved,{...moved,id:"%10"});
  await h.go("forward");
  assert.equal(h.updates().length,count);
  assert.match(h.root.querySelector('[role="alert"]')?.textContent ?? "",/unavailable/i);
  assert.deepEqual(h.reader().pane.target,rowTarget(a));
  assert.equal(h.button("forward").disabled,false);
  await h.show(a,b,c,moved);
  await h.go("forward");
  assert.deepEqual(h.panes()[0].target,rowTarget(moved));
  assert.deepEqual(h.reader().pane.target,rowTarget(moved));
  for (const panes of h.updates()) {
    assert.deepEqual(panes[1],other);
    assert.notDeepEqual(panes[0].target,rowTarget(c));
  }
  for (const target of h.seen) assert.notDeepEqual(target,rowTarget(c));
});

test("DesktopTabs cycles in strip order only in the active desktop window", async t => {
  const dom = installTestDom();
  const root = document.createElement("div");
  document.body.append(root);
  t.after(() => { render(null, root); removeTestDom(dom); });
  const {app, bridge, state, emit, event} = fixture();
  const [first, pin, last] = state.windows[0].tabs;
  state.windows[0].pins = [pin.id];
  await act(async () => {
    render(renderWorkspace(app, {bridge, content: () => <textarea/>}), root);
    await flushBridge();
  });
  const selected = () => state.windows[0].selected;
  const key = (key: string, init: KeyboardEventInit, handled = false) => {
    const e = new KeyboardEvent("keydown", {key, bubbles:true, cancelable:true, ...init});
    if (handled) e.preventDefault();
    root.querySelector(".dt-view:not([hidden]) textarea")!.dispatchEvent(e);
    return e.defaultPrevented;
  };
  const meta = {metaKey:true, shiftKey:true};
  const ctrl = {ctrlKey:true};
  async function cycle(name: string, init: KeyboardEventInit, id: string) {
    await act(async () => {
      assert.ok(key(name,init));
      await flushBridge();
    });
    assert.equal(selected(),id);
  }
  await cycle("Tab",{...ctrl,shiftKey:true},pin.id);
  await cycle("{",meta,last.id);
  await cycle("}",meta,pin.id);
  await cycle("Tab",ctrl,first.id);
  await act(async () => {
    assert.ok(key("Tab",ctrl));
    assert.ok(key("Tab",ctrl));
    await flushBridge();
  });
  assert.equal(selected(),pin.id);
  assert.ok(!key("Tab",{}));
  assert.ok(!key("Tab",{shiftKey:true}));
  assert.ok(!key("Tab",{...ctrl,altKey:true}));
  assert.ok(!key("Tab",{...ctrl,isComposing:true}));
  assert.ok(!key("{",{shiftKey:true}));
  assert.ok(!key("}",{...meta,ctrlKey:true}));
  assert.ok(!key("t",{...ctrl,altKey:true}));
  key("Tab",ctrl,true);
  act(() => root.querySelector<HTMLButtonElement>('[aria-label="Window menu"]')!.click());
  assert.ok(!key("Tab",ctrl));
  act(() => {
    root.querySelector<HTMLButtonElement>('[aria-label="Window menu"]')!.dispatchEvent(
      new KeyboardEvent("keydown",{key:"Escape",bubbles:true}));
  });
  assertNone(root.querySelector('[role="menu"]'));
  act(() => emit({...event,kind:"deactivated"}));
  assert.ok(!key("Tab",ctrl));
  await flushBridge();
  assert.equal(selected(),pin.id);
  act(() => emit({...event,kind:"activated"}));
  await cycle("Tab",ctrl,first.id);
  await cycle("w",ctrl,pin.id);
  assert.equal(state.windows[0].recent[0].id, first.id);
  await cycle("T",{...ctrl,shiftKey:true},first.id);
  assert.equal(state.windows[0].recent.length, 0);
  await act(async () => {
    assert.ok(key("t",ctrl));
    await flushBridge();
  });
  const inbox = state.windows[0].tabs.at(-1)!;
  assert.equal(selected(), inbox.id);
  assert.equal(inbox.panes[0].target.kind, "inbox");
  await cycle("w",{metaKey:true},first.id);
  await cycle("T",meta,inbox.id);
});

test("An unpinned Field jumps to an open conversation with its original draft and color", async () => {
  const {state,bridge,app,commands} = fixture();
  const w = state.windows[0];
  const target = rowTarget({...app.rows[0],archiveId:"durable"});
  w.tabs[0].panes[0].target = target;
  const home = newTab({kind:"inbox"},w.tabs);
  home.accent = accents.Iris;
  home.panes[0].opacity = 0.65;
  w.tabs[0].panes[0].draft = "Private to the first copy";
  w.tabs.splice(1,0,home);
  w.selected = home.id;
  const controls = connectTabs(bridge,()=>{},assert.fail,()=>{});
  const stop = controls.start();
  try {
    await controls.open(target,"select");
    const result = state.windows[0];
    assert.equal(result.selected,w.tabs[0].id);
    assert.deepEqual(result.tabs,w.tabs);
    assert.deepEqual(result.recent,[]);
    assert.equal(commands.filter(c=>c.kind==="update").length,1);
  } finally { stop(); }
});

test("New tabs use the full palette, spare manual colors, and ignore closed tabs", async () => {
  const {state,bridge} = fixture();
  const win = state.windows[0];
  win.recent = win.tabs.splice(0);
  win.selected = null;
  const controls = connectTabs(bridge,()=>{},assert.fail,()=>{});
  const stop = controls.start();
  try {
    const fresh = () => controls.open({kind:"inbox"},"here");
    await fresh();
    assert.equal(state.windows[0].tabs[0].accent,win.recent[0].accent);
    await controls.edit(w=>{w.tabs[0].accent=accents.Sky;});
    for (let i=1; i<Object.keys(accents).length; i++) await fresh();
    const tabs = state.windows[0].tabs;
    assert.equal(tabs[0].accent,accents.Sky);
    assert.deepEqual(new Set(tabs.map(t=>t.accent)),new Set(Object.values(accents)));
    await controls.open({kind:"inbox"},"here",{original:tabs[0]});
    assert.notEqual(state.windows[0].tabs.at(-1)!.accent,tabs[0].accent);
    await controls.edit(w=>{ w.tabs[0].accent=null; });
    await fresh();
    assert.equal(state.windows[0].tabs.at(-1)!.accent,accents.Sky);
    assert.equal(state.windows[0].tabs[0].accent,null);
  } finally { stop(); }
});

test("Pinned Field stays open and background copies have independent drafts and colors", async () => {
  const {state, bridge, app} = fixture();
  const home = newTab({kind:"inbox"},[]);
  const win = state.windows[0];
  win.tabs = [home];
  win.pins = [home.id];
  win.selected = home.id;
  const controls = connectTabs(bridge,()=>{},assert.fail,()=>{});
  const stop = controls.start();
  try {
    const target = rowTarget({...app.rows[0],archiveId:"durable"});
    await controls.open(target,"select");
    const original = state.windows[0].selected;
    assert.notEqual(original,home.id);
    await controls.edit(w => {
      w.tabs[1].panes[0].draft = "Still here";
      w.selected = home.id;
    });
    await controls.open(target,"select");
    assert.equal(state.windows[0].selected,original);
    assert.equal(state.windows[0].tabs.length,2);
    await controls.open(target,"background");
    const result = state.windows[0];
    assert.equal(result.selected,original);
    assert.deepEqual(result.tabs.map(t => t.panes[0].draft),["","Still here",""]);
    assert.deepEqual(result.tabs[0],home);
    assert.equal(new Set(result.tabs.map(t=>t.accent)).size,3);
  } finally { stop(); }
});

test("DesktopTabs separate unread activity from waiting on either side of a split", async t => {
  const dom = installTestDom();
  const root = document.createElement("div");
  document.body.append(root);
  t.after(() => { render(null, root); removeTestDom(dom); });
  const {app, bridge, state} = fixture();
  const win = state.windows[0];
  const [split, other] = win.tabs;
  const right = other.panes[0];
  split.panes.push(right);
  win.tabs = [split];
  const rows = app.rows.slice(0,2).map(r => ({...r, state:"working", unseen:false, archived:false, putOff:false}));
  // Give both sides the same verified openings as a real Field gesture.
  rows.forEach((row,i) => {
    if (row.kind !== "pane" || row.archiveId) return;
    row.liveIdentity = "occupant-"+i;
    assert.ok(bindLivePane(split.panes[i],row,{...app,rows}));
  });
  rows[0].unseen = true;
  const draw = async () => {
    await act(async () => {
      render(renderWorkspace({...app, rows:[...rows]}, {bridge, content:() => <span/>}), root);
      await flushBridge();
    });
  };
  const status = () => root.querySelector('[role="tab"]')?.getAttribute("aria-description");
  await draw();
  assert.equal(status(), "Unread activity");
  assertNone(root.querySelector("[data-waiting]"));
  rows[0].state = "stopped";
  await draw();
  assert.equal(status(), "Stopped · Unread activity");
  assert.ok(root.querySelector("[data-tab][data-stopped][data-unread]"));
  rows[0].unseen = false;
  await draw();
  assert.equal(status(), "Stopped");
  rows[0].unseen = true;
  rows[0].state = "working";
  rows[1].state = "waiting";
  rows[1].question = JSON.stringify({questions:[{question:"Which build?"}]});
  await draw();
  assert.equal(status(), "Waiting for you");
  assert.equal(root.querySelector("[data-tab][data-waiting]")?.getAttribute("data-tab"), split.id);
  assert.deepEqual(Array.from(root.querySelectorAll(".dt-pane[data-waiting]"), el => el.getAttribute("data-pane")), [right.id]);
  const count = root.querySelector<HTMLButtonElement>('.dt-waiting')!;
  assert.equal(count.getAttribute("aria-label"), "1 waiting for you");
  act(() => count.click());
  assert.match(root.querySelector(".dt-waiting-list small")!.textContent!, /Which build\?$/);
  await act(async () => {
    root.querySelector<HTMLButtonElement>('.dt-popup button')!.click();
    await flushBridge();
  });
  assert.equal(state.windows[0].tabs.length, 1);
  assert.equal(state.windows[0].tabs[0].selectedPane, right.id);
  rows[1].putOff = true;
  await draw();
  assert.equal(status(), "Unread activity");
  assertNone(root.querySelector("[data-waiting]"));
  assertNone(root.querySelector(".dt-waiting"));
  rows[1].putOff = false;
  rows[1].archived = true;
  rows[0].unseen = false;
  await draw();
  assert.equal(status(), null);
  assertNone(root.querySelector("[data-waiting]"));
});

test("A desktop send can checkpoint the last edit before the burst timer fires", async t => {
  const h = await historyFixture(t);
  h.reader().onDraft("first");
  await flushBridge();
  h.reader().onDraft("complete");
  await h.reader().flushDraft?.();
  assert.equal(h.panes()[0].draft, "complete");
});

test("Service conversations name the selected side of a split", () => {
  const {app} = fixture();
  const [scheduler, shipper] = ["scheduler", "shipper"].map((serviceRole, i) => ({
    ...app.rows[i], id: serviceRole + "-thread", kind: "session" as const, serviceRole, label: "old label",
    project: i ? "/src/one" : "", host: "dock",
  }));
  const tab = newTab(rowTarget(scheduler), []);
  const right = newTab(rowTarget(shipper), []).panes[0];
  tab.panes.push(right);
  tab.selectedPane = right.id;
  assert.equal(describe(tab, [scheduler, shipper]).label, "Shipper");
  tab.selectedPane = tab.panes[0].id;
  assert.equal(describe(tab, [scheduler, shipper]).label, "Scheduler");
});

async function openConversations(root: HTMLElement) {
  const buttons = root.querySelectorAll<HTMLButtonElement>(".dt-view:not([hidden]) .dt-tools button");
  const conversations = [...buttons].find(button => button.textContent?.trim() === "Conversations");
  assert.ok(conversations, "missing Conversations in the active Field");
  await act(async () => { conversations.click(); await flushBridge(); });
}

test("Service conversations retain Inbox, project status and ordered fleet policy as it changes", async t => {
  const dom = installTestDom();
  const root = document.createElement("div");
  document.body.append(root);
  t.after(() => { render(null,root); removeTestDom(dom); });
  const {app, state, bridge} = fixture();
  Object.assign(state.windows[0], {tabs: [], selected: null});
  const rows = (policy: string) => rowsFrom([], [], [
    create(HeadlessSessionSchema, {id:"work", label:"Shipper", repositoryId:"one", dir:"/other/sub", host:"other", started:40n}),
    create(HeadlessSessionSchema, {id:"ship", serviceRole:"shipper", repositoryId:"one", dir:"/src/api", host:"dock", roleStatus:"Held for review"}),
    create(HeadlessSessionSchema, {id:"fleet", serviceRole:"scheduler", roleStatus:"Fleet · 2 hosts",
      schedulerHosts:policy ? [{name:"halyard",status:"Available"}, {name:"dock",status:policy}] : []}),
  ]);
  const host = create(HostStatusResponseSchema, {host:"halyard", hosts:[
    {name:"halyard", reachable:true}, {name:"dock", reachable:true},
  ]});
  const draw = (policy: string) => act(async () => {
    render(renderWorkspace({...app, host, rows:rows(policy), answered:true}, {bridge}), root);
    await flushBridge();
  });
  const inbox = () => root.querySelector(".dt-view:not([hidden]) .inbox-rows")!;
  await draw("");
  await act(flushBridge);
  await openConversations(root);
  assert.match(inbox().firstElementChild!.textContent!, /Fleet · 2 hosts/);
  assert.ok(inbox().querySelector(".service-hosts") === null);
  await draw("Available");
  assert.deepEqual([...inbox().querySelectorAll("[data-row]")].map(el => el.getAttribute("data-key")),
    ["session:fleet", "session:ship", "session:work"]);
  const policies = () => [...inbox().querySelectorAll(".service-host")].map(el =>
    [el.querySelector("strong")?.textContent, el.querySelector("span")?.textContent]);
  assert.deepEqual(policies(), [["halyard","Available"], ["dock","Available"]]);
  await draw("Reserved until 9");
  assert.deepEqual(policies(), [["halyard","Available"], ["dock","Reserved until 9"]]);
  assert.equal(inbox().querySelector("[data-key='session:work'] .host-label")?.textContent, "other");
  const ship = inbox().querySelector<HTMLElement>(".dir-kids > [data-key='session:ship']")!;
  assert.match(ship.textContent!, /Held for review/);
  await act(async () => { ship.click(); await flushBridge(); });
  assert.deepEqual(state.windows[0].tabs.map(tab => tab.panes[0].target),
    [{kind:"inbox"}, {kind:"session", session:"ship"}]);
  assert.ok(root.querySelector("[role=tab][aria-selected=true] [data-service=shipper]"));
  assert.equal(root.querySelector("[role=tab][aria-selected=true]")?.getAttribute("aria-label"), "Shipper — /src/api · dock");
});

async function shipperInbox(t: import("node:test").TestContext) {
  const dom = installTestDom();
  const root = document.createElement("div");
  document.body.append(root);
  t.after(() => { render(null, root); removeTestDom(dom); });
  const { app, state, bridge } = fixture();
  const at = BigInt(app.now);
  const listing = (seen: bigint) => rowsFrom([], [], [
    create(HeadlessSessionSchema, { id: "ship", serviceRole: "shipper", repositoryId: "one", dir: "/api",
      state: "idle", changed: at, seen }),
    create(HeadlessSessionSchema, { id: "work", repositoryId: "one", dir: "/api", state: "idle", changed: at, seen: at }),
  ]);
  const initial = listing(at - 1n);
  const tab = newTab(rowTarget(initial[0]), []);
  Object.assign(state.windows[0], { tabs: [tab], selected: tab.id });
  const draw = (rows: typeof initial) => act(async () => {
    render(renderWorkspace({ ...app, rows, answered: true }, { bridge }), root);
    await flushBridge();
  });
  const count = () => root.querySelector(".inbox-attn .fchip.new b")?.textContent;
  const unseen = () => !!root.querySelector(".inbox-rows [data-service=shipper][data-unseen]");
  await draw(initial);
  await nav.control(".dt-head button.more");
  await nav.menuItem("Show Inbox sidebar");
  assert.equal(count(), "1");
  assert.ok(unseen());
  return {
    root, control: app.clients.control, count, unseen,
    redraw: () => draw(initial),
    reply: () => draw(listing(at - 1n)),
  };
}

test("A same-second Shipper reply returns to the mounted Inbox count and new filter", async t => {
  const { root, count, unseen, redraw, reply } = await shipperInbox(t);
  await nav.markSeen();
  await redraw();
  assert.equal(count(), undefined, "the successful read clears the count before a refresh");
  assert.ok(!unseen());

  // The next list may already include the new reply, with no intervening seen list.
  await reply();
  assert.equal(count(), "1", "the server reports a new reply at the same changed time");
  assert.ok(unseen());
  await nav.control(".inbox-attn .fchip.new");
  assert.deepEqual([...root.querySelectorAll(".inbox-rows [data-row]")].map(el => el.getAttribute("data-key")),
    ["session:ship"]);
});

test("A delayed Seen response cannot undo the read of a same-second Shipper reply", async t => {
  const { control, count, unseen, reply } = await shipperInbox(t);
  const seen = control.seen;
  let finish!: () => void;
  const delayed = new Promise<void>(resolve => { finish = resolve; });
  const calls: unknown[] = [];
  control.seen = async request => {
    calls.push(request.id);
    const first = calls.length === 1;
    const response = await seen(request);
    if (first) await delayed;
    return response;
  };

  await nav.markSeen();
  assert.deepEqual(calls, ["ship"]);
  assert.ok(unseen());
  await reply();
  assert.equal(count(), "1");
  await nav.markSeen();
  await act(flushBridge);
  assert.deepEqual(calls, ["ship", "ship"]);
  assert.equal(count(), undefined, "the second read succeeds first");
  assert.ok(!unseen());

  await act(async () => { finish(); await flushBridge(); });
  assert.equal(count(), undefined, "the older success must leave the newer read intact");
  assert.ok(!unseen());
  await reply();
  assert.equal(count(), "1");
  assert.ok(unseen());
});

test("Opening the Shipper from a project leaves the Inbox on its list", async t => {
  const dom = installTestDom();
  const root = document.createElement("div");
  document.body.append(root);
  t.after(() => { render(null,root); removeTestDom(dom); });
  const {app, state, bridge} = fixture();
  const tab = newTab({kind:"inbox"}, []);
  Object.assign(state.windows[0], {tabs:[tab], selected:tab.id});
  const draw = (roleStatus:string) => act(async () => {
    const rows = rowsFrom([], [], [
      create(HeadlessSessionSchema, {id:"work", label:"Shipper", repositoryId:"one", dir:"/src/api"}),
      create(HeadlessSessionSchema, {id:"ship", serviceRole:"shipper", repositoryId:"one", dir:"/src/api", roleStatus}),
    ]);
    render(renderWorkspace({...app, rows, answered:true}, {bridge}), root);
    await flushBridge();
  });
  const click = (selector: string) => act(async () => {
    root.querySelector<HTMLElement>(selector)!.click();
    await flushBridge();
  });
  await draw("Idle");
  await openConversations(root);
  await click("button.proj");
  const role = () => root.querySelector('.pconvs [data-key="session:ship"]')!;
  assert.match(role().textContent!, /Idle/);
  assert.ok(role().querySelector("svg[data-service=shipper]"));
  await draw("Held");
  assert.match(role().textContent!, /Held/);
  await click('.pconvs [data-key="session:ship"]');
  assert.ok(root.querySelector(".dt-view:not([hidden]) .dt-head [data-service=shipper]"));
  await click("[data-home] [role=tab]");
  assert.equal(root.querySelector(".dt-view:not([hidden]) .panes")?.getAttribute("data-inbox"), "list");
});

test("A restored Shipper keeps its tab identity and exact history in a split and duplicate", async t => {
  const dom = installTestDom();
  const root = document.createElement("div");
  document.body.append(root);
  t.after(() => { render(null, root); removeTestDom(dom); });
  const { app, state, bridge } = fixture();
  const tab = newTab({ kind: "session", session: "a" }, []);
  Object.assign(tab.panes[0], { draft: "lift that one", draftPromptId: "why" });
  Object.assign(state.windows[0], { tabs: [tab], selected: tab.id });
  const ship = { serviceRole: "shipper", repositoryId: "mapped", dir: "/src/api", host: "dock" };
  app.rows = rowsFrom([], [], [create(HeadlessSessionSchema, { ...ship, id: "canonical" })]);
  const requested: unknown[] = [];
  app.clients.sessions.watchConversation = async function* ({ id }, options) {
    requested.push(id);
    const signal = options!.signal!;
    yield create(SessionsWatchConversationResponseSchema, {
      transcript: id, seq: 1n, state: { session: { ...ship, id } },
      items: [{ kind: "prompt", promptId: "why", text: "Why held?" }, { kind: "reply", text: "Waiting for review." }],
    });
    if (!signal.aborted) await new Promise<void>(resolve => signal.addEventListener("abort", () => resolve()));
  };
  await act(async () => {
    render(renderWorkspace({ ...app, answered: true }, { bridge }), root);
    await flushBridge();
  });
  const selected = () => root.querySelector<HTMLElement>("[role=tab][aria-selected=true]")!;
  const check = async (count: number) => {
    await until(t.signal, () => root.querySelectorAll(".dt-view:not([hidden]) .reader .reply").length === (count === 1 ? 1 : 2),
      "restored history in each visible pane", { step: () => act(flushBridge) });
    const panes = root.querySelectorAll(".dt-view:not([hidden]) .dt-pane");
    const pane = panes[panes.length - 1];
    assert.match(pane.textContent!, /Waiting for review/);
    assert.equal(pane.querySelector("textarea")?.value, count === 1 ? "lift that one" : "");
    assert.deepEqual(requested, Array(count).fill("a"));
    assert.match(selected().getAttribute("aria-label")!, /^Shipper( · 2)? — \/src\/api · dock$/);
    assert.ok(selected().querySelector("svg[data-service=shipper]"));
    assert.deepEqual(app.rows.map(row => row.id), ["canonical"]);
  };
  await act(flushBridge);
  await check(1);
  for (const action of ["Split conversation", "Duplicate tab"]) {
    await act(() => { selected().dispatchEvent(new Event("contextmenu", { bubbles: true })); });
    await act(async () => {
      [...root.querySelectorAll("button")].find(button => button.textContent === action)!.click();
      await flushBridge();
    });
    await check(action === "Split conversation" ? 2 : 4);
  }
});
