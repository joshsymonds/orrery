import assert from "node:assert/strict";
import { test, type TestContext } from "node:test";
import { render } from "preact";
import { parseRoute } from "../magnum/route";
import { installTestDom, removeTestDom } from "../testdom";
import type { DesktopSession, MagnumProviders } from "./context";
import type { Tab } from "./contracts";
import { renderSurface } from "./panes";
import { openLayout } from "./providers";

const unexpected = (): never => { throw new Error("Unexpected host call"); };
const bridge = { scope: { window: "w", service: "https://service.test", profile: "test" },
  invoke: unexpected, subscribe: unexpected };
const empty: Tab = { id: "tab", copy: "copy", label: null, accent: null, panes: [], selectedPane: "", divider: 0.5 };
const work = parseRoute("#design:a+conv:b")!;
const providers: MagnumProviders = {
  timeline: () => "Timeline", conversation: () => "Conversation", field: () => "Map",
};

function mount(t: TestContext, session: DesktopSession = { bridge, magnum: providers }, hash = "#design:a+conv:b") {
  const win = installTestDom();
  const root = document.createElement("div");
  t.after(() => {
    render(null, root);
    return removeTestDom(win);
  });
  let index = 0;
  let tab = openLayout(empty, parseRoute(hash)!, providers, () => String(++index))!;
  function draw(next: Tab) {
    tab = next;
    render(<div>{tab.panes.map(pane => <div key={pane.id}>{renderSurface({
      session, tab, pane, alpha: true, change: edit => draw(edit(tab)), retained: <strong>Live</strong>,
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

test("DesktopPanes absent providers", t => {
  const { root, tab, draw } = mount(t, { bridge }, "#conv:b");
  assert.equal(openLayout(empty, work, {}, unexpected), null);
  const pane = tab().panes[0];
  draw({ ...tab(), panes: [{ ...pane, source: "field", target: { kind: "session", session: "b" } }] });
  assert.equal(root.querySelector("strong")?.textContent, "Live");
  assert.deepEqual(Array.from(root.querySelectorAll("option"), o => o.value), ["solid", "desktop"]);
  assert.equal(root.querySelector("section")?.dataset.source, "solid");
});

test("DesktopPanes nine source combinations", t => {
  const { root, set } = mount(t);
  const choices = ["desktop", "field", "solid"];
  for (const left of choices) for (const right of choices) {
    set("select", 0, left);
    set("select", 1, right);
    assert.deepEqual(Array.from(root.querySelectorAll("section"), s => s.dataset.source), [left, right]);
    assert.deepEqual(Array.from(root.querySelectorAll("section"), s => s.querySelector(".desktop-field")?.textContent),
      [left, right].map(source => source === "field" ? "Map" : undefined));
  }
});

test("DesktopPanes independent opacity", t => {
  const { root, set } = mount(t);
  set("select", 0, "desktop");
  set("select", 1, "field");
  const opacity = '[aria-label="Background opacity"]';
  set(opacity, 0, "0");
  set(opacity, 1, "43");
  const layers = () => Array.from(root.querySelectorAll<HTMLElement>(".desktop-tint"), e => e.style.opacity);
  assert.deepEqual(layers(), ["0", "0.43"]);
  set("select", 0, "solid");
  assert.deepEqual(layers(), ["1", "0.43"]);
  assert.equal(root.querySelector<HTMLElement>(".desktop-content")?.style.opacity, "");
});

test("DesktopPanes field input", t => {
  let hits = 0;
  const field = () => <button onClick={() => hits++}>Map</button>;
  const { root, set } = mount(t, { bridge, magnum: { ...providers, field } }, "#conv:b");
  set("select", 0, "field");
  root.querySelector<HTMLButtonElement>(".desktop-surface > .desktop-field button")!.click();
  assert.equal(hits, 1);
  assert.equal(root.querySelector<HTMLElement>(".desktop-panel .desktop-field")?.style.pointerEvents, "none");
  assert.ok(root.querySelector(".desktop-panel .desktop-field[inert]"));
});

test("DesktopPanes pair transfer and pane close", t => {
  const { root, set, tab, draw } = mount(t);
  set('[aria-label="Pane divider"]', 0, "39");
  const left = root.querySelector<HTMLElement>(".desktop-content")!;
  left.scrollTop = 84;
  left.dispatchEvent(new Event("scroll"));
  const moved = structuredClone(tab());
  draw({ ...empty });
  draw(moved);
  assert.equal(tab().divider, 0.39);
  assert.equal(root.querySelector(".desktop-content")?.scrollTop, 84);
  assert.deepEqual(Array.from(root.querySelectorAll(".desktop-content"), e => e.textContent), ["Timeline", "Conversation"]);
  root.querySelector<HTMLButtonElement>('[aria-label="Close pane"]')!.click();
  assert.equal(tab().id, moved.id);
  assert.deepEqual(tab().panes, [moved.panes[1]]);
  assert.equal(root.querySelector(".desktop-content")?.textContent, "Conversation");
});
