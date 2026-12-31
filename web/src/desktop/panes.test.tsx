import { defaultBackground } from "./appearance";
import assert from "node:assert/strict";
import { test, type TestContext } from "node:test";
import { render } from "preact";
import { assertNone, installTestDom, removeTestDom } from "../testdom";
import type { Pane, Tab } from "./contracts";
import { renderSurface } from "./panes";

const pane = (id: string): Pane => ({
  id, target: { kind: "session", session: id }, availability: "ready", source: "solid", opacity: 0.8, anchor: null, draft: "",
});
const pair: Tab = { id: "tab", copy: "copy", label: null, accent: null, panes: [pane("a"), pane("b")], selectedPane: "b",
  divider: 0.5 };

function mount(t: TestContext, alpha = true) {
  const win = installTestDom();
  const root = document.createElement("div");
  t.after(() => {
    render(null, root);
    return removeTestDom(win);
  });
  let tab = pair;
  function draw(next: Tab) {
    tab = next;
    render(<div>{tab.panes.map(pane => <div key={pane.id}>{renderSurface({
      tab, pane, alpha, change: edit => draw(edit(tab)), retained: <strong>{pane.id}</strong>,
    })}</div>)}</div>, root);
  }
  draw(tab);
  function set(selector: string, index: number, value: string) {
    const control = root.querySelectorAll<HTMLInputElement>(selector)[index];
    control.value = value;
    control.dispatchEvent(new Event(selector === "select" ? "change" : "input", { bubbles: true }));
  }
  return { root, draw, set, tab: () => tab };
}

test("DesktopPanes without alpha draws solid and offers no source", t => {
  const { root, tab, draw } = mount(t, false);
  draw({ ...tab(), panes: [{ ...pane("a"), source: "desktop" }] });
  assert.equal(root.querySelector("strong")?.textContent, "a");
  assertNone(root.querySelector("select"), "a surface without alpha offers a source");
  assert.equal(root.querySelector("section")?.dataset.source, "solid");
});

test("DesktopPanes choose their sources independently", t => {
  const { root, set } = mount(t);
  assert.deepEqual(Array.from(root.querySelectorAll("select")[0].options, o => o.value), ["solid", "desktop"]);
  const choices = ["desktop", "solid"];
  for (const left of choices) for (const right of choices) {
    set("select", 0, left);
    set("select", 1, right);
    assert.deepEqual(Array.from(root.querySelectorAll("section"), s => s.dataset.source), [left, right]);
  }
});

test("DesktopPanes independent opacity", t => {
  const { root, set } = mount(t);
  set("select", 0, "desktop");
  set("select", 1, "desktop");
  const opacity = '[aria-label="Background opacity"]';
  set(opacity, 0, "0");
  set(opacity, 1, "43");
  const layers = () => Array.from(root.querySelectorAll<HTMLElement>(".desktop-tint"), e => e.style.opacity);
  assert.deepEqual(layers(), ["0", "0.43"]);
  set("select", 0, "solid");
  assert.deepEqual(layers(), ["1", "0.43"]);
  assert.equal(root.querySelector<HTMLElement>(".desktop-content")?.style.opacity, "");
});

test("DesktopPanes divider and pane close", t => {
  const { root, set, tab } = mount(t);
  set('[aria-label="Pane divider"]', 0, "39");
  assert.equal(tab().divider, 0.39);
  root.querySelector<HTMLButtonElement>('[aria-label="Close pane"]')!.click();
  assert.equal(tab().id, pair.id);
  assert.deepEqual(tab().panes, [pair.panes[1]]);
  assert.equal(tab().selectedPane, "b");
  assert.equal(root.querySelector(".desktop-content")?.textContent, "b");
});

test("Saving the default immediately includes pending opacity and source edits", t => {
  const dom = installTestDom();
  const root = document.createElement("div");
  t.after(async () => { render(null,root); await removeTestDom(dom); });
  const edits: ((tab:Tab)=>Tab)[] = [];
  const original:Tab = {...pair,panes:[{...pane("a"),source:"desktop"}],selectedPane:"a"};
  render(renderSurface({tab:original,pane:original.panes[0],retained:null,alpha:true,change:edit => edits.push(edit)}),root);
  const set = (selector:string,value:string,event:string) => {
    const el = root.querySelector<HTMLInputElement>(selector)!;
    el.value = value;
    el.dispatchEvent(new Event(event,{bubbles:true}));
  };
  set('[aria-label="Background opacity"]',"50","input");
  set('[aria-label="Tint color"]',"#243148","input");
  set("select","solid","change");
  const button = [...root.querySelectorAll("button")].find(b=>b.textContent==="Set as default for new tabs");
  assert.ok(button);
  button.click();
  const applied = edits.reduce((tab,edit)=>edit(tab),original);
  assert.equal(applied.panes[0].opacity,0.5);
  assert.deepEqual(defaultBackground(),{opacity:0.5,source:"solid",tint:"#243148"});
});
