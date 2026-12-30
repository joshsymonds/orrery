import assert from "node:assert/strict";
import { test, type TestContext } from "node:test";
import { render } from "preact";
import { act } from "preact/test-utils";
import { fixture } from "../desktop/fixture";
import { rowTarget, validWorkspace } from "../desktop/contracts";
import { strip } from "../desktop/sync";
import { newTab } from "../desktop/tabs";
import { renderWorkspace } from "../desktop/workspace";
import { installTestDom, removeTestDom } from "../testdom";
import { turn } from "../testwait";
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
  let current!: FieldTabs;
  let exits = 0;
  function Shell({desktop,scope = "local"}: {desktop?:FieldDesktop; scope?:string}) {
    current = useFieldTabs(scope, rows, desktop, {onInbox: () => { exits++; }});
    return <FieldStrip tabs={current} project="Current" onNew={() => current.draft("private", "Private folder")} />;
  }
  const tabs = () => current;
  const draw = (scope = "local") => act(() => render(<Shell scope={scope}/>,root));
  const electron = (enabled = true) => act(async () => {
    render(renderWorkspace({...model.app,rows}, {bridge:model.bridge,content:({view}) =>
      <div data-owner={view.owner?.pane} />}, enabled ? desktop => <Shell desktop={desktop}/> : undefined),root);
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
  return {root,model,rows,win,tabs,draw,electron,key,click,exits: () => exits};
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
  act(() => tabs().open(rows[1]));
  const b = tabs().selected;
  act(() => tabs().started("private",rows[0]));
  assert.equal(tabs().selected,b);
  assert.deepEqual(tabs().items.map(item => item.session),["A","B"]);
  rows[0] = {...rows[0], project:"/new/place", state:"done", unseen:true};
  draw();
  assert.ok(tabs().items[0].completed && tabs().items[0].unread && !tabs().items[0].waiting);
  assert.match(root.innerHTML,/Completed/);
  assert.match(root.innerHTML,/Unread/);
  act(() => tabs().open(rows[0]));
  assert.equal(tabs().items.length,2);
  const original = tabs().selected!;
  act(() => tabs().open(rows[0],true));
  const copy = tabs().selected!;
  assert.notEqual(copy,original);
  act(() => tabs().open(rows[0]));
  assert.equal(tabs().selected,copy);
  act(() => { key("w"); });
  assert.equal(tabs().items.length,2);
  act(() => { key("T",{ctrlKey:true,shiftKey:true}); });
  assert.equal(tabs().selected,copy);
  act(() => { for (const item of tabs().items) tabs().close(item.id); });
  assert.equal(tabs().selected,null);
  act(() => tabs().open(rows[0]));
  assert.equal(tabs().selected,original);
});

test("Native Field keeps private tabs out of sync and rapid gestures independent of host latency", async t => {
  const {model,win,rows,tabs,electron,key,click,root,exits} = setup(t);
  const [first,pin] = win.tabs;
  first.panes[0].draft = "local text";
  first.panes[0].anchor = {entry:"old",offset:3};
  const before = strip(win);
  const invoke = model.bridge.invoke;
  let resume!: () => void;
  const blocked = new Promise<void>(resolve => { resume = resolve; });
  model.bridge.invoke = async command => {
    if (command.kind === "update") await blocked;
    return invoke(command);
  };
  await electron();
  assert.ok(!root.querySelector("[data-owner]"));
  click("New conversation");
  act(() => {
    key("Tab"); key("Tab"); key("Tab");
  });
  assert.equal(tabs().selected,first.id);
  assert.deepEqual(strip(model.state.windows[0]),before);
  act(() => tabs().started("private",rows[2]));
  await act(async () => { resume(); await turn(); });
  assert.equal(tabs().selected,first.id);
  assert.deepEqual(tabs().items.map(item => item.session),["B","A","C"]);
  assert.ok(validWorkspace(model.state,model.state));
  const shared = strip(model.state.windows[0]);
  assert.equal(shared.length,3);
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
