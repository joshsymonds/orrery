import assert from "node:assert/strict";
import { test, type TestContext } from "node:test";
import { createClient, createRouterTransport } from "@connectrpc/connect";
import { Tabs, type TabsSyncRequest } from "../gen/vada/v1/tabs_pb";
import { render } from "preact";
import { act } from "preact/test-utils";
import { fixture } from "../desktop/fixture";
import { rowTarget, validWorkspace } from "../desktop/contracts";
import { strip } from "../desktop/sync";
import { newTab, reopen } from "../desktop/tabs";
import { renderWorkspace } from "../desktop/workspace";
import { installTestDom, removeTestDom } from "../testdom";
import { turn, until } from "../testwait";
import { FieldStrip, useFieldTabs, type FieldDesktop, type FieldTabs } from "./index";

function setup(t: TestContext) {
  const dom = installTestDom();
  const root = document.createElement("div");
  document.body.append(root);
  t.after(async () => {
    act(() => render(null, root));
    await removeTestDom(dom);
  });
  const model = fixture();
  const rows = ["A", "B", "C"].map((name, index) => ({
    ...model.app.rows[0], id:name, archiveId:name, key:"session:"+name, kind:"session" as const,
    label:"Same", project:"/work/"+name, state:index === 0 ? "waiting" : "working", unseen:false,
    archived:false, putOff:false, ended:false,
  }));
  const win = model.state.windows[0];
  win.tabs = rows.slice(0,2).map(row => newTab(rowTarget(row), []));
  win.pins = [win.tabs[1].id];
  win.selected = win.tabs[0].id;
  const copies: string[][] = [];
  let current!: FieldTabs;
  let exits = 0;
  function Shell({desktop,scope = "local",listed = rows}: {desktop?:FieldDesktop; scope?:string; listed?:typeof rows}) {
    current = useFieldTabs(scope, listed, desktop, {onInbox: () => { exits++; }, onCopy:(from,to) => { copies.push([from,to]); }});
    return <FieldStrip tabs={current} project="Current" onNew={() => current.draft("private", "Private folder")} />;
  }
  const tabs = () => current;
  const draw = (scope = "local") => act(() => render(<Shell scope={scope} listed={[...rows]}/>,root));
  const requests: TabsSyncRequest[] = [];
  const sync = createClient(Tabs, createRouterTransport(router => {
    let shared = strip(win);
    router.service(Tabs, {sync(request) {
      requests.push(request);
      if (request.initial || request.before.length || request.after.length) shared = request.after;
      return {tabs:shared};
    }});
  }));
  const electron = (enabled = true, syncing = false, listed = rows) => act(async () => {
    render(renderWorkspace({...model.app,rows:listed}, {bridge:model.bridge,tabs:syncing ? sync : undefined,content:({view}) =>
      <div data-owner={view.owner?.pane} />}, enabled ? desktop => <Shell desktop={desktop} listed={listed}/> : undefined),root);
    await turn();
  });
  const key = (key: string, init: KeyboardEventInit = {ctrlKey:true}) => {
    const e = new KeyboardEvent("keydown", {bubbles:true, cancelable:true, key, ...init});
    document.dispatchEvent(e);
    return e.defaultPrevented;
  };
  const click = (name: string) => act(() => {
    const button = root.querySelector<HTMLButtonElement>('button[aria-label="'+name+'"]');
    assert.ok(button);
    button.click();
  });
  return {root,model,rows,win,requests,copies,tabs,draw,electron,key,click,exits: () => exits};
}

test("Field strip keeps Field first, cycles in pinned order and restores browser identities per principal", t => {
  const {root,rows,tabs,draw,key,click} = setup(t);
  draw();
  assert.equal(root.querySelector("button")?.textContent, "Field");
  act(() => {
    tabs().open(rows[0]);
    tabs().open(rows[1]);
  });
  const [a,b] = tabs().items;
  act(() => tabs().pin(b.id));
  click("New conversation");
  assert.deepEqual(tabs().items.map(item => item.id), [b.id,a.id,"private"]);
  act(() => {
    assert.ok(key("Tab"));
    assert.ok(key("]",{metaKey:true,shiftKey:true}));
    assert.ok(key("Tab"));
  });
  assert.equal(tabs().selected,a.id);
  act(() => {
    key("{",{metaKey:true,shiftKey:true});
    key("w");
  });
  assert.equal(tabs().selected,b.id);
  act(() => { key("Tab",{ctrlKey:true,shiftKey:true}); });
  assert.equal(tabs().selected,null);
  act(() => { key("w"); });
  assert.equal(tabs().items.length,3);
  act(() => { key("Tab",{ctrlKey:true,shiftKey:true}); });
  assert.equal(tabs().selected,"private");
  act(() => render(null,root));
  draw();
  assert.equal(tabs().selected,"private");
  assert.deepEqual(tabs().items.map(item => item.id),[b.id,a.id,"private"]);
  draw("other");
  assert.deepEqual(tabs().items,[]);
});

test("Ordinary opens reuse exact session after a move, explicit copies survive close, late starts leave B selected", t => {
  const {rows,tabs,draw,key,click,root} = setup(t);
  draw();
  click("New conversation");
  act(() => { tabs().open(rows[1]); });
  const b = tabs().selected;
  act(() => tabs().started("private",rows[0]));
  assert.equal(tabs().selected,b);
  assert.deepEqual(tabs().items.map(item => item.session),["A","B"]);
  rows[0] = {...rows[0], project:"/new/place", state:"done", unseen:true};
  draw();
  assert.ok(tabs().items[0].completed && tabs().items[0].unread && !tabs().items[0].waiting);
  assert.match(root.innerHTML,/Completed/);
  assert.match(root.innerHTML,/Unread/);
  act(() => { tabs().open(rows[0]); });
  assert.equal(tabs().items.length,2);
  const original = tabs().selected!;
  act(() => { tabs().open(rows[0],true); });
  const copy = tabs().selected!;
  assert.notEqual(copy,original);
  act(() => { tabs().open(rows[0]); });
  assert.equal(tabs().selected,copy);
  act(() => { key("w"); });
  assert.equal(tabs().items.length,2);
  act(() => { key("T",{ctrlKey:true,shiftKey:true}); });
  assert.equal(tabs().selected,copy);
  act(() => { for (const item of tabs().items) tabs().close(item.id); });
  assert.equal(tabs().selected,null);
  act(() => { tabs().open(rows[0]); });
  assert.equal(tabs().selected,original);
});

test("Native Field keeps private tabs out of sync and rapid gestures independent of host latency", async t => {
  const {model,win,rows,tabs,electron,key,click,root,requests,exits} = setup(t);
  const [first,pin] = win.tabs;
  first.panes[0].draft = "local text";
  first.panes[0].anchor = {entry:"old",offset:3};
  const before = strip(win);
  const projections: ReturnType<typeof strip>[] = [];
  const invoke = model.bridge.invoke;
  let resume!: () => void;
  const blocked = new Promise<void>(resolve => { resume = resolve; });
  model.bridge.invoke = async command => {
    if (command.kind === "update") {
      projections.push(strip(command.next));
      await blocked;
    }
    return invoke(command);
  };
  await electron(true,true);
  assert.ok(!root.querySelector("[data-owner]"));
  click("New conversation");
  await act(async () => { key("Tab"); key("Tab"); await turn(); });
  assert.deepEqual(projections,[before]);
  act(() => { key("Tab"); });
  assert.equal(tabs().selected,first.id);
  assert.deepEqual(strip(model.state.windows[0]),before);
  act(() => tabs().started("private",rows[2]));
  await act(async () => { resume(); await turn(); });
  assert.equal(tabs().selected,first.id);
  assert.deepEqual(tabs().items.map(item => item.session),["B","A","C"]);
  assert.ok(validWorkspace(model.state,model.state));
  const shared = strip(model.state.windows[0]);
  assert.equal(shared.length,3);
  assert.deepEqual(projections,[before,before,shared]);
  await until(t.signal, () => requests.some(r => r.after.length === 3),"confirmed tab sync");
  assert.deepEqual(requests.filter(r => r.after.length).map(r => r.after),[before,shared]);
  assert.doesNotMatch(JSON.stringify(requests), /private|Private folder|old|local text|inbox":true/);
  assert.doesNotMatch(JSON.stringify(shared), /private|Private folder|old|local text|inbox":true/);
  assert.deepEqual(model.state.windows[0].tabs[0].panes[0],first.panes[0]);
  await act(async () => { tabs().close(pin.id); key("t"); await turn(); });
  assert.equal(exits(),1);
  assert.equal(model.state.windows[0].tabs.at(-1)?.panes[0].target.kind,"inbox");
  await electron(false);
  assert.ok(root.querySelector("[data-owner]"));
  assert.ok(root.querySelector(".dt-bar"));
});

test("Field shortcuts yield to overlays and IME", t => {
  const {tabs,draw,key,click,root} = setup(t);
  draw();
  click("New conversation");
  const menu = document.createElement("div");
  menu.setAttribute("role","menu");
  root.append(menu);
  assert.ok(!key("Tab"));
  menu.hidden = true;
  assert.ok(!key("Tab",{ctrlKey:true,isComposing:true}));
  assert.ok(!key("Tab",{ctrlKey:true,altKey:true}));
  assert.equal(tabs().selected,"private");
});

test("Only the last queued selection precedes New Inbox while the host is slow", async t => {
  const {model,win,tabs,electron,exits} = setup(t);
  const [a,b] = win.tabs;
  const invoke = model.bridge.invoke;
  let resume!: () => void;
  const blocked = new Promise<void>(resolve => { resume = resolve; });
  model.bridge.invoke = async command => {
    if (command.kind === "update") await blocked;
    return invoke(command);
  };
  await electron();
  await act(async () => { tabs().select(b.id); await turn(); });
  act(() => {
    for (let i = 0; i < 10; i++) {
      tabs().cycle(1);
      tabs().cycle(-1);
    }
    tabs().cycle(1);
    tabs().newInbox();
  });
  assert.equal(tabs().selected,a.id);
  assert.equal(exits(),0);
  await act(async () => { resume(); await turn(); });
  const updates = model.commands.filter(c => c.kind === "update");
  assert.deepEqual(updates.map(c => c.next.selected),[b.id,a.id,model.state.windows[0].tabs.at(-1)!.id]);
  assert.equal(exits(),1);
});

test("A reader reopened in Inbox can close again without losing local drafts on reload", async t => {
  const {model,win,tabs,electron,click} = setup(t);
  const reader = win.tabs[0].id;
  await electron();
  click("New conversation");
  await act(async () => { tabs().close(reader); await turn(); });
  await electron(false);
  reopen(model.state.windows[0],reader);
  model.state.revision++;
  act(() => model.emit({...model.event,kind:"snapshot",state:structuredClone(model.state)}));
  await electron();
  assert.ok(tabs().items.some(item => item.id === reader));
  await act(async () => { tabs().close(reader); await turn(); });
  await electron(false);
  await electron();
  assert.equal(tabs().selected,"private");
  await act(async () => { tabs().reopen(); await turn(); });
  assert.equal(tabs().selected,reader);
  assert.ok(tabs().items.some(item => item.id === "private"));
});

test("A starter is in the cycle, a nested picker owns keys, and closing can be undone across reload", t => {
  const {root,key,tabs,click,draw} = setup(t);
  draw();
  click("New conversation");
  const form = document.createElement("section");
  form.setAttribute("role","dialog");
  form.setAttribute("aria-label","Start a session");
  root.append(form);
  const picker = document.createElement("div");
  picker.setAttribute("role","dialog");
  form.append(picker);
  assert.ok(!key("Tab"));
  picker.remove();
  act(() => { assert.ok(key("Tab")); });
  assert.equal(tabs().selected,null);
  form.remove();
  act(() => { key("[",{metaKey:true,shiftKey:true}); key("w"); });
  assert.equal(tabs().items.length,0);
  act(() => render(null,root));
  draw();
  act(() => tabs().reopen());
  assert.equal(tabs().selected,"private");
  assert.equal(tabs().items[0].project,"Private folder");
});

test("Identical late confirmations never replace the next starter or revive a closed one", t => {
  const {rows,tabs,draw,root} = setup(t);
  draw();
  act(() => { tabs().draft("a","One"); tabs().draft("b","Two"); });
  act(() => render(null,root));
  draw();
  act(() => {
    tabs().started("a",rows[0]);
    tabs().started("a",rows[0]);
  });
  assert.equal(tabs().selected,"b");
  assert.deepEqual(tabs().items.map(tab => tab.kind),["reader","draft"]);
  act(() => {
    tabs().close("b");
    tabs().started("b",rows[1]);
  });
  assert.deepEqual(tabs().items.map(tab => tab.session),["A"]);
});

test("Transfer removes only the moved copy and preserves the local draft and the native Inbox", async t => {
  const {model,win,rows,tabs,electron,click} = setup(t);
  const home = newTab({kind:"inbox"},win.tabs);
  win.tabs.push(home);
  win.selected = home.id;
  model.state.windows.push({id:"right",tabs:[],selected:null,recent:[],pins:[]});
  await electron();
  assert.equal(tabs().items.length,2);
  await act(async () => { tabs().open(rows[0],true); await turn(); });
  const copy = tabs().selected!;
  click("New conversation");
  await act(async () => { tabs().move!(copy,"right"); await turn(); });
  assert.ok(model.commands.some(c => c.kind === "transfer" && c.destination === "right" && c.tab === copy));
  const [left,right] = model.state.windows;
  const moved = left.tabs.find(tab => tab.id === copy)!;
  left.tabs = left.tabs.filter(tab => tab !== moved);
  left.selected = home.id;
  right.tabs.push(moved);
  right.selected = moved.id;
  model.state.revision++;
  act(() => model.emit({...model.event,kind:"snapshot",state:structuredClone(model.state)}));
  assert.deepEqual(tabs().items.map(tab => tab.session),["B","A",undefined]);
  assert.equal(tabs().selected,"private");
  assert.equal(left.tabs.filter(tab => tab.id === home.id).length,1);
});

function openMenu(root: HTMLElement) {
  act(() => {
    root.querySelector(".ft-tab")!.dispatchEvent(new window.MouseEvent("contextmenu",{bubbles:true,clientX:100}));
  });
}

test("Tab actions own plain Escape before the picker or starter beneath the menu", t => {
  const {root,click,draw,tabs} = setup(t);
  draw();
  click("New conversation");
  let cancelled = false;
  const picker = (event: KeyboardEvent) => {
    if (event.key === "Escape" && !event.defaultPrevented && !event.isComposing) cancelled = true;
  };
  document.addEventListener("keydown",picker,true);
  openMenu(root);
  const prompt = document.createElement("textarea");
  root.append(prompt);
  prompt.focus();
  act(() => { prompt.dispatchEvent(new KeyboardEvent("keydown",{key:"Escape",isComposing:true,bubbles:true})); });
  assert.ok(root.querySelector('[role="menu"]'));
  act(() => { prompt.dispatchEvent(new KeyboardEvent("keydown",{key:"Escape",bubbles:true,cancelable:true})); });
  document.removeEventListener("keydown",picker,true);
  assert.ok(!cancelled && !root.querySelector('[role="menu"]'));
  assert.equal(tabs().selected,"private");
});

test("Browser New Inbox opens a separate Inbox without copying this Field session", t => {
  const {root,tabs,click,draw,exits} = setup(t);
  const opened: unknown[][] = [];
  window.open = (...args) => { opened.push(args); return null; };
  window.location.hash = "#/inbox/session/A";
  draw();
  click("New conversation");
  openMenu(root);
  const action = Array.from(root.querySelectorAll<HTMLButtonElement>('[role="menuitem"]'))
    .find(button => button.textContent === "New Inbox tab")!;
  act(() => action.click());
  assert.deepEqual(opened,[["https://vada.test/#/inbox","_blank","noopener"]]);
  assert.equal(exits(),0);
  assert.equal(tabs().selected,"private");
});

test("Only the fullscreen side of a native split contributes status", async t => {
  const {win,rows,tabs,electron} = setup(t);
  const [a,b] = win.tabs;
  rows[0] = {...rows[0],state:"done",unseen:true};
  b.panes.push(a.panes[0]);
  win.tabs = [b];
  win.selected = b.id;
  await electron();
  const [item] = tabs().items;
  assert.equal(item.session,"B");
  assert.ok(!item.completed && !item.waiting && !item.unread);
  await act(async () => { tabs().open(rows[0]); await turn(); });
  assert.equal(tabs().items[0].session,"A");
  assert.ok(tabs().items[0].completed && tabs().items[0].unread);
});

test("Confirmed starter survives reload before its queued native edit reaches the host", async t => {
  const {win,rows,tabs,electron,model,root,click} = setup(t);
  const invoke = model.bridge.invoke;
  model.bridge.invoke = command => command.kind === "update" ? new Promise(() => {}) : invoke(command);
  await electron();
  await act(async () => { tabs().select(win.tabs[1].id); await turn(); });
  click("New conversation");
  act(() => tabs().started("private",rows[2]));
  const selected = tabs().selected!;
  assert.equal(tabs().items.find(item => item.id === selected)?.session,"C");
  assert.equal(model.state.windows[0].tabs.length,2);
  act(() => render(null,root));
  model.bridge.invoke = invoke;
  await electron(true,false,rows.slice(0,2));
  assert.equal(tabs().selected,selected);
  assert.equal(model.state.windows[0].tabs.length,2);
  await electron();
  assert.equal(tabs().selected,selected);
  assert.equal(model.state.windows[0].selected,selected);
  assert.deepEqual(tabs().items.map(item => item.session),["B","A","C"]);
  await act(async () => { tabs().close(selected); await turn(); });
  act(() => render(null,root));
  await electron();
  assert.deepEqual(tabs().items.map(item => item.session),["B","A"]);
});

test("Opening returns the exact tab immediately and Duplicate carries the menu source", t => {
  const {root,tabs,rows,draw,copies} = setup(t);
  draw();
  let original: string | undefined;
  act(() => { original = tabs().open(rows[0]); });
  assert.equal(original,tabs().selected);
  act(() => { tabs().open(rows[0],true); });
  const other = tabs().selected!;
  assert.deepEqual(copies,[[original,other]]);
  openMenu(root);
  const duplicate = Array.from(root.querySelectorAll<HTMLButtonElement>('[role="menuitem"]'))
    .find(button => button.textContent === "Duplicate tab")!;
  act(() => duplicate.click());
  const copy = tabs().selected!;
  assert.notEqual(copy,other);
  assert.deepEqual(copies,[[original,other],[original,copy]]);
  act(() => { assert.equal(tabs().open(rows[0]),copy); });
});

test("Edited confirmation keeps its draft and opens one background reader after switching and reload", t => {
  const {root,tabs,rows,draw} = setup(t);
  draw();
  act(() => { tabs().draft("edited","A"); tabs().open(rows[1]); });
  const selected = tabs().selected;
  act(() => render(null,root));
  draw();
  act(() => { tabs().started("edited",rows[0],true); tabs().started("edited",rows[0],true); });
  assert.equal(tabs().selected,selected);
  assert.deepEqual(tabs().items.map(item => item.session ?? item.id),["edited","A","B"]);
  act(() => { tabs().select("edited"); tabs().started("edited",rows[2],true); });
  assert.equal(tabs().selected,"edited");
  assert.equal(tabs().items.filter(item => item.session === "C").length,1);
});

test("Cycling and a local starter do not rescan rows unrelated to open tabs", t => {
  const {tabs,rows,draw} = setup(t);
  let reads = 0;
  for (let i = 0; i < 500; i++) {
    rows.push({...rows[0],get id() { if (i >= 30) reads++; return "other-"+i; }});
  }
  draw();
  act(() => { for (let i = 0; i < 30; i++) tabs().open(rows[i],true); });
  reads = 0;
  act(() => tabs().draft("test","Here"));
  act(() => tabs().cycle(1));
  assert.equal(reads,0);
});
