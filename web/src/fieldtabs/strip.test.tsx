import assert from "node:assert/strict";
import { test, type TestContext } from "node:test";
import { render } from "preact";
import { act } from "preact/test-utils";
import { fixture } from "../desktop/fixture";
import { installTestDom, removeTestDom } from "../testdom";
import { FieldStrip, useFieldTabs, type FieldTabs } from "./index";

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
  const copies: string[][] = [];
  let current!: FieldTabs;
  function Shell({scope = "local",listed = rows}: {scope?:string; listed?:typeof rows}) {
    current = useFieldTabs(scope, listed, {onCopy:(from,to) => { copies.push([from,to]); }});
    return <FieldStrip tabs={current} project="Current" onNew={() => current.draft("private", "Private folder")} />;
  }
  const tabs = () => current;
  const draw = (scope = "local") => act(() => render(<Shell scope={scope} listed={[...rows]}/>,root));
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
  return {root,rows,copies,tabs,draw,key,click};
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
  assert.ok(window.sessionStorage.getItem('vada.field.tabs.["local",null]'));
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
  const {root,tabs,click,draw} = setup(t);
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
  assert.ok(root.querySelector(".ft-field"));
  assert.equal(tabs().selected,"private");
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
