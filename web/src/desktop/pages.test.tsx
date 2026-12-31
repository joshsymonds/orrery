import assert from "node:assert/strict";
import { test, type TestContext } from "node:test";
import { create } from "@bufbuild/protobuf";
import { render } from "preact";
import { act } from "preact/test-utils";
import { emptyBook, listAlerts } from "../alertbook";
import { AlertSchema } from "../gen/vada/v1/inbox_pb";
import { startedSession } from "../started";
import { installTestDom, removeTestDom } from "../testdom";
import { turn } from "../testwait";
import { menuItem } from "../testnavigation";
import { rowTarget } from "./contracts";
import { fixture } from "./fixture";
import { newTab } from "./tabs";
import { renderWorkspace } from "./workspace";

function pages(t: TestContext, width = 1100, noticeKey = "session:two") {
  const dom = installTestDom();
  dom.happyDOM.setViewport({ width, height: 800 });
  document.hasFocus = () => true;
  const root = document.createElement("div");
  document.body.append(root);
  t.after(async () => {
    await act(() => render(null, root));
    await removeTestDom(dom);
  });
  const { app, state, bridge } = fixture();
  const win = () => state.windows[0];
  const home = newTab({ kind: "inbox" }, []);
  Object.assign(win(), { tabs: [home], selected: home.id });
  app.rows = ["one", "two"].map(id => ({
    ...startedSession(id, 1), label: id, project: "/src/api", host: "local", repositoryId: "api",
  }));
  const alerts = listAlerts(emptyBook, [create(AlertSchema, {
    id: "notice", key: noticeKey, title: "Done", state: "done", time: BigInt(app.now),
  })]);
  const delays: number[] = [];
  const seenClock = {
    now: () => 0, setTimeout: (_: () => void, ms: number) => delays.push(ms), clearTimeout() {},
  };
  const draw = async () => {
    await act(async () => {
      render(renderWorkspace({ ...app, answered: true, alerts, seenClock }, { bridge }), root);
      await turn();
    });
    await act(turn);
  };
  const visible = (selector: string) => root.querySelector<HTMLElement>(".dt-view:not([hidden]) " + selector);
  const click = async (selector: string) => {
    const button = selector === "Conversations"
      ? [...root.querySelectorAll<HTMLButtonElement>(".dt-view:not([hidden]) .dt-tools button")].find(b=>b.textContent === selector)
      : visible(selector) ?? root.querySelector<HTMLElement>(selector);
    assert.ok(button, selector);
    await act(async () => { button.click(); await turn(); });
    await act(turn);
  };
  return { draw, click, visible, win, home, app, delays };
}

test("Project opens the existing native reader and leaves no inline reader in Conversations", async t => {
  const { draw, click, visible, win, home, app } = pages(t);
  const reader = newTab(rowTarget(app.rows[1]), []);
  reader.panes[0].draft = "kept";
  win().tabs.push(reader);
  await draw();
  await click("Conversations");
  await click("button.proj");
  await click('.pc-row[data-key="session:two"]');
  assert.equal(win().selected, reader.id);
  assert.equal(win().tabs.length, 2);
  assert.equal((visible(".dock-input textarea") as HTMLTextAreaElement).value, "kept");
  await click("[data-home] [role=tab]");
  assert.equal(win().selected, home.id);
  assert.equal(visible(".panes")?.dataset.inbox, "list");
  assert.ok(!visible(".reader"));
});

test("Wide Hosts lets Open Field return to the board", async t => {
  const { draw, click, visible } = pages(t);
  await draw();
  await click("Conversations");
  await click('[aria-label="Hosts"]');
  assert.ok(visible(".hosts-read"));
  await click(".field-entry");
  assert.ok(visible(".fp-board"));
});

test("Narrow notice opens its native session and leaves the list usable", async t => {
  const { draw, click, visible, win, app } = pages(t, 650);
  await draw();
  await click("Conversations");
  await click('[aria-label="Notices"]');
  await click(".ncentre .notice");
  assert.deepEqual(win().tabs.at(-1)?.panes[0].target, rowTarget(app.rows[1]));
  assert.ok(visible(".reader"));
  await click("[data-home] [role=tab]");
  assert.ok(visible(".list:not([hidden]) .row"));
  assert.ok(!visible(".reader"));
});

test("Field refresh does not schedule invisible Inbox moves", async t => {
  const { draw, click, visible, app, delays } = pages(t);
  await draw();
  app.rows = app.rows.map(row => ({ ...row, ended: true }));
  await draw();
  assert.ok(!delays.includes(280));
  await click("Conversations");
  assert.ok(!visible("[data-moving]"));
  app.rows = app.rows.map(row => ({ ...row, ended: false }));
  await draw();
  assert.ok(visible(".row[data-moving]"));
});

test("Opening a native reader while Field Find owns focus hands off to the editor", async t => {
  const { draw, click, visible, app } = pages(t);
  app.rows[1].serviceRole = "scheduler";
  await draw();
  await click(".fp-chats");
  assert.ok(document.activeElement === visible('[aria-label="Find conversation"]'));
  await click("[data-role=scheduler]");
  assert.ok(visible(".dock-input textarea"));
  assert.ok(document.activeElement === visible(".dock-input textarea"));
});

test("A reader sidebar navigates a new durable target in place and retains Back",async t => {
  const {draw,click,win,app} = pages(t);
  const source = newTab(rowTarget(app.rows[0]),[]);
  win().tabs.push(source);
  win().selected=source.id;
  await draw();
  await click(".dt-head button.more");
  await menuItem("Show Inbox sidebar");
  await click('.list [data-key="session:two"]');
  assert.equal(win().selected,source.id);
  assert.deepEqual(win().tabs[1].panes[0].target,rowTarget(app.rows[1]));
  await click('[aria-label="Go back"]');
  assert.deepEqual(win().tabs[1].panes[0].target,rowTarget(app.rows[0]));
});

test("A sidebar selects an existing reader without replacing the source pane or draft", async t => {
  const { draw, click, win, app } = pages(t);
  const source = newTab(rowTarget(app.rows[0]), []);
  source.panes[0].draft = "still editing";
  win().tabs.push(source,newTab(rowTarget(app.rows[1]),[source]));
  win().selected = source.id;
  await draw();
  await click(".dt-head button.more");
  await menuItem("Show Inbox sidebar");
  await click('.list [data-key="session:two"]');
  const original = win().tabs.find(tab => tab.id === source.id)!;
  assert.deepEqual(original.panes[0].target, rowTarget(app.rows[0]));
  assert.equal(original.panes[0].draft, "still editing");
  assert.deepEqual(win().tabs.find(tab => tab.id === win().selected)?.panes[0].target, rowTarget(app.rows[1]));
});

test("Field Find locates a marker whose existing split opens on its editor", async t => {
  const { draw, click, visible, win, app } = pages(t);
  const reader = newTab(rowTarget(app.rows[0]), []);
  const peer = newTab(rowTarget(app.rows[1]), []).panes[0];
  peer.draft = "saved";
  reader.panes.push(peer);
  win().tabs.push(reader);
  await draw();
  await click(".fp-chats");
  const input = visible('[aria-label="Find conversation"]') as HTMLInputElement;
  await act(() => {
    input.value = "two";
    input.dispatchEvent(new Event("input", { bubbles: true }));
  });
  await click(".fp-panel .fp-row");
  await click(".fp-node[data-highlight=true]");
  assert.equal(win().selected, reader.id);
  assert.equal(win().tabs[1].selectedPane, peer.id);
  const editor = visible(`[data-pane="${peer.id}"] .dock-input textarea`) as HTMLTextAreaElement;
  assert.equal(editor.value, "saved");
  assert.ok(document.activeElement === editor);
});

test("A notice matches the host and opens the current occupant without borrowing a former draft", async t => {
  const { draw, click, win, app } = pages(t, 650, "pane:remote:%7");
  app.rows = app.rows.map((row, index) => {
    const host = index ? "remote" : "local";
    return { ...row, host, kind: "pane", key: "pane:" + host + ":%7", id: "%7", archiveKind: "session" };
  });
  const old = newTab({ kind: "pane", host: "remote", pane: "%7", session: "former" }, []);
  old.panes[0].draft = "private";
  win().tabs.push(old);
  await draw();
  await click("Conversations");
  await click('[aria-label="Notices"]');
  await click(".ncentre .notice");
  const selected = win().tabs.find(tab => tab.id === win().selected)!;
  assert.deepEqual(selected.panes[0].target, rowTarget(app.rows[1]));
  assert.equal(selected.panes[0].draft, "");
  assert.equal(win().tabs.find(tab => tab.id === old.id)?.panes[0].draft, "private");
});

test("Reopening the selected sidebar row returns focus to its retained composer", async t => {
  const { draw, click, win, visible, app } = pages(t);
  const source = newTab(rowTarget(app.rows[0]), []);
  source.panes[0].draft = "kept";
  win().tabs.push(source);
  win().selected = source.id;
  await draw();
  const editor = visible(".dock-input textarea") as HTMLTextAreaElement;
  editor.setSelectionRange(1, 3);
  await click(".dt-head button.more");
  await menuItem("Show Inbox sidebar");
  const row = '.list [data-key="session:one"]';
  visible(row)!.focus();
  await click(row);
  assert.ok(document.activeElement === editor);
  assert.deepEqual([editor.selectionStart, editor.selectionEnd], [1, 3]);
});
