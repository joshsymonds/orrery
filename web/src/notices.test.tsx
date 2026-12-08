import assert from "node:assert/strict";
import { test, type TestContext } from "node:test";

import { create } from "@bufbuild/protobuf";
import type { JSX } from "preact";
import { render } from "preact";
import { act } from "preact/test-utils";

import {
  type InAppNotice,
  InAppNoticeSchema,
  type NoticeKey,
  NoticeKeySchema,
} from "./gen/orrery/v1/notice_pb";
import { Notice, NoticeStack, noticeLifetimeMillis } from "./notices";
import { type NoticeAct, type NoticeFields, type NoticeHead, noticeAct, noticeHead } from "./noticewords";
import type { Row } from "./rows";
import { mockTimers } from "./testclock";
import { assertNone, installTestDom, removeTestDom } from "./testdom";
import { installResizeObserver, placeRect } from "./testlayout";
import { styleDeclaration } from "./teststyle";
import { turn } from "./testwait";

function paneKey(pane: string): NoticeKey {
  return create(NoticeKeySchema, { pane });
}

function notice(pane: string, title: string): InAppNotice {
  return create(InAppNoticeSchema, { key: paneKey(pane), state: "done", title, body: `${title} body` });
}

function alertKey(alert: string): NoticeKey {
  return create(NoticeKeySchema, { alert });
}

function alertNotice(alert: string, title: string): InAppNotice {
  return create(InAppNoticeSchema, { key: alertKey(alert), state: "done", title, body: `${title} body` });
}

// stateNotice is the notice under pane, titled title, in state. Its controls follow from the state.
function stateNotice(pane: string, title: string, state: string): InAppNotice {
  return create(InAppNoticeSchema, { key: paneKey(pane), state, title, body: `${title} body` });
}

// StackHandlers are the calls a stack makes that a test records.
interface StackHandlers {
  onOpen?: (notice: InAppNotice) => void;
  onRead?: (notice: InAppNotice) => void;
  onMore?: () => void;
  bringBackRow?: (notice: InAppNotice) => Row | undefined;
  onBringBack?: (row: Row) => Promise<string>;
  onDrawn?: (notices: InAppNotice[]) => void;
}

// stackOf is a NoticeStack of notices. Each notice's lead is a bell and its words are its title, and every age is "2m".
function stackOf(notices: InAppNotice[], handlers: StackHandlers = {}): JSX.Element {
  return (
    <NoticeStack
      notices={notices}
      head={(item) => ({ lead: { kind: "icon", icon: "bell" }, dir: "", what: item.title, tone: "" })}
      age={() => "2m"}
      act={(item) => noticeAct(item, [])}
      bringBackRow={handlers.bringBackRow ?? (() => undefined)}
      onOpen={handlers.onOpen ?? (() => undefined)}
      onBringBack={handlers.onBringBack ?? (() => Promise.resolve(""))}
      onRead={handlers.onRead ?? (() => undefined)}
      onMore={handlers.onMore ?? (() => undefined)}
      onDrawn={handlers.onDrawn}
    />
  );
}

// drawStack renders the stack of notices into container, in the current act.
function drawStack(container: HTMLElement, notices: InAppNotice[], handlers: StackHandlers = {}): void {
  render(stackOf(notices, handlers), container);
}

// rowsOf reads the rows the stack draws, in order.
function rowsOf(container: HTMLElement): HTMLElement[] {
  return [...container.querySelectorAll<HTMLElement>(".notices > .notice")];
}

// rowTitles reads the title of each row the stack draws, in order.
function rowTitles(container: HTMLElement): string[] {
  return rowsOf(container).map((row) => row.querySelector(".t")?.textContent ?? "");
}

// moreLink is the "N more in Notices" link of the stack, or null when it draws none.
function moreLink(container: HTMLElement): HTMLButtonElement | null {
  return container.querySelector<HTMLButtonElement>(".notices > button.notices-more");
}

// clickRowAt clicks the row's control, its Answer or Open, or its quiet Dismiss. The row must be drawn.
function clickRowAt(container: HTMLElement, index: number, label: "primary" | "Dismiss"): void {
  const row = rowsOf(container)[index];
  assert.ok(row, `no row at index ${index}`);
  const button =
    label === "Dismiss"
      ? [...row.querySelectorAll("button")].find((item) => item.textContent === "Dismiss")
      : row.querySelector<HTMLButtonElement>(".acts > button:not(.quiet)");
  assert.ok(button, `no ${label} control on row ${index}`);
  button.dispatchEvent(new Event("click", { bubbles: true }));
}

// advance moves the mocked clock forward by ms and flushes the renders its timers cause.
async function advance(t: TestContext, ms: number): Promise<void> {
  await act(() => {
    t.mock.timers.tick(ms);
  });
}

// withContainer runs check in a fresh DOM, and removes the DOM when check ends.
async function withContainer(check: (container: HTMLElement) => Promise<void>): Promise<void> {
  const window = installTestDom();
  const container = document.createElement("div");
  document.body.append(container);
  try {
    await check(container);
  } finally {
    await act(() => {
      render(null, container);
    });
    container.remove();
    await removeTestDom(window);
  }
}

test("NoticeStack: the first three notices draw as rows in the order given, and the rest are counted in a link", async (t) => {
  mockTimers(t, ["setTimeout"]);
  await withContainer(async (container) => {
    const five = ["one", "two", "three", "four", "five"].map((title, index) => notice(`%${index + 1}`, title));
    await act(() => {
      drawStack(container, five);
    });
    assert.deepEqual(rowTitles(container), ["one", "two", "three"], "the rows are not the first three notices");
    assert.equal(moreLink(container)?.textContent, "2 more in Notices", "the rest are not counted in the link");
  });
});

test("NoticeStack: the more link calls onMore, and a stack of three or fewer draws none", async (t) => {
  mockTimers(t, ["setTimeout"]);
  let more = 0;
  await withContainer(async (container) => {
    const four = ["one", "two", "three", "four"].map((title, index) => notice(`%${index + 1}`, title));
    await act(() => {
      drawStack(container, four, { onMore: () => (more += 1) });
    });
    await act(() => {
      moreLink(container)?.dispatchEvent(new Event("click", { bubbles: true }));
    });
    assert.equal(more, 1, "the more link did not call onMore once");
    await act(() => {
      drawStack(container, four.slice(0, 3));
    });
    assert.equal(moreLink(container), null, "a link is drawn with no notice left over");
  });
});

test("NoticeStack: Open the conversation and Open call onOpen with their notice", async (t) => {
  mockTimers(t, ["setTimeout"]);
  const opened: string[] = [];
  await withContainer(async (container) => {
    await act(() => {
      drawStack(container, [stateNotice("%1", "one", "waiting"), notice("%2", "two")], {
        onOpen: (item) => opened.push(item.title),
      });
    });
    assert.deepEqual(
      rowsOf(container).map((row) => row.querySelector(".acts > button:not(.quiet)")?.textContent),
      ["Open the conversation", "Open"],
      "the rows do not carry Open the conversation and Open",
    );
    await act(() => {
      clickRowAt(container, 0, "primary");
    });
    await act(() => {
      clickRowAt(container, 1, "primary");
    });
    assert.deepEqual(opened, ["one", "two"], "an act did not call onOpen with its notice");
  });
});

test("NoticeStack: Dismiss takes its row off at once, calls onRead with its notice, and opens nothing", async (t) => {
  mockTimers(t, ["setTimeout"]);
  const read: string[] = [];
  const opened: InAppNotice[] = [];
  await withContainer(async (container) => {
    await act(() => {
      drawStack(container, [notice("%1", "one"), notice("%2", "two")], {
        onRead: (item) => read.push(item.title),
        onOpen: (item) => opened.push(item),
      });
    });
    await act(() => {
      clickRowAt(container, 0, "Dismiss");
    });
    assert.deepEqual(rowTitles(container), ["two"], "Dismiss did not take its row off at once");
    assert.deepEqual(read, ["one"], "onRead was not called once with the notice");
    assert.deepEqual(opened, [], "Dismiss opened its notice");
  });
});

test("NoticeStack: an alert notice has Dismiss as its only control", async (t) => {
  mockTimers(t, ["setTimeout"]);
  await withContainer(async (container) => {
    await act(() => {
      drawStack(container, [alertNotice("disk-full", "disk nearly full")]);
    });
    assert.deepEqual(
      [...rowsOf(container)[0].querySelectorAll("button")].map((button) => button.textContent),
      ["Dismiss"],
      "an alert notice has an open control",
    );
  });
});

test("NoticeStack: a row leaves the stack 8 seconds after it first shows, and nothing is told of it", async (t) => {
  mockTimers(t, ["setTimeout"]);
  const read: InAppNotice[] = [];
  const opened: InAppNotice[] = [];
  await withContainer(async (container) => {
    await act(() => {
      drawStack(container, [notice("%1", "one")], { onRead: (item) => read.push(item), onOpen: (item) => opened.push(item) });
    });
    await advance(t, noticeLifetimeMillis - 1);
    assert.deepEqual(rowTitles(container), ["one"], "the row left before 8 seconds");
    await advance(t, 1);
    assert.deepEqual(rowTitles(container), [], "the row was still drawn at 8 seconds");
    assert.deepEqual(read, [], "onRead was called for the timed-out row");
    assert.deepEqual(opened, [], "onOpen was called for the timed-out row");
  });
});

test("NoticeStack: a fourth notice starts its own 8 seconds when it moves into the three rows", async (t) => {
  mockTimers(t, ["setTimeout"]);
  await withContainer(async (container) => {
    const four = ["one", "two", "three", "four"].map((title, index) => notice(`%${index + 1}`, title));
    await act(() => {
      drawStack(container, four);
    });
    assert.equal(moreLink(container)?.textContent, "1 more in Notices");
    await advance(t, noticeLifetimeMillis);
    assert.deepEqual(rowTitles(container), ["four"], "the fourth notice did not move into the rows");
    await advance(t, noticeLifetimeMillis - 1);
    assert.deepEqual(rowTitles(container), ["four"], "the fourth notice left before its own 8 seconds");
    await advance(t, 1);
    assert.deepEqual(rowTitles(container), [], "the fourth notice was still drawn at its own 8 seconds");
  });
});

test("NoticeStack: a notice that leaves the list and is shown again under its key shows again", async (t) => {
  mockTimers(t, ["setTimeout"]);
  await withContainer(async (container) => {
    await act(() => {
      drawStack(container, [notice("%1", "one")]);
    });
    await act(() => {
      clickRowAt(container, 0, "Dismiss");
    });
    await act(() => {
      drawStack(container, [notice("%1", "one, changed")]);
    });
    assert.deepEqual(rowTitles(container), [], "the notice came back while still on the list after its Dismiss");
    await act(() => {
      drawStack(container, []);
    });
    await act(() => {
      drawStack(container, [notice("%1", "one")]);
    });
    assert.deepEqual(rowTitles(container), ["one"], "a notice shown again after it left the list did not show");
  });
});

test("NoticeStack: after each commit, onDrawn receives the rows the stack draws, the first three still on it", async (t) => {
  mockTimers(t, ["setTimeout"]);
  const drawn: string[][] = [];
  await withContainer(async (container) => {
    const four = ["one", "two", "three", "four"].map((title, index) => notice(`%${index + 1}`, title));
    const onDrawn = (notices: InAppNotice[]) => {
      drawn.push(notices.map((item) => item.title));
    };
    await act(() => {
      drawStack(container, four, { onDrawn });
    });
    assert.deepEqual(drawn[drawn.length - 1], ["one", "two", "three"], "onDrawn did not receive the three rows drawn");
    await act(() => {
      clickRowAt(container, 0, "Dismiss");
    });
    assert.deepEqual(drawn[drawn.length - 1], ["two", "three", "four"], "onDrawn did not receive the rows left after a Dismiss");
  });
});

test("NoticeStack: onDrawn receives a fourth notice once the lifetime moves it into the rows, and none once they all leave", async (t) => {
  mockTimers(t, ["setTimeout"]);
  const drawn: string[][] = [];
  await withContainer(async (container) => {
    const four = ["one", "two", "three", "four"].map((title, index) => notice(`%${index + 1}`, title));
    await act(() => {
      drawStack(container, four, { onDrawn: (notices) => drawn.push(notices.map((item) => item.title)) });
    });
    await advance(t, noticeLifetimeMillis);
    assert.deepEqual(drawn[drawn.length - 1], ["four"], "onDrawn did not receive the fourth notice moved into the rows");
    await advance(t, noticeLifetimeMillis);
    assert.deepEqual(drawn[drawn.length - 1], [], "onDrawn received a row after its lifetime ended");
  });
});

test("NoticeStack: unmounting clears the pending lifetime timer of each row", async (t) => {
  mockTimers(t, ["setTimeout"]);
  const scheduled = t.mock.method(globalThis, "setTimeout");
  const cleared = t.mock.method(globalThis, "clearTimeout");
  await withContainer(async (container) => {
    await act(() => {
      drawStack(container, [notice("%1", "one")]);
    });
    const lifetime = scheduled.mock.calls.find((call) => call.arguments[1] === noticeLifetimeMillis);
    assert.ok(lifetime, "a row's first draw schedules its lifetime timer");
    await act(() => {
      render(null, container);
    });
    assert.ok(
      cleared.mock.calls.some((call) => call.arguments[0] === lifetime.result),
      "unmounting does not clear the lifetime timer, so the row's timer outlives the stack",
    );
  });
});

// putOffRow is the listed row of the pane id, put off and waiting, which a notice's Bring it back takes.
function putOffRow(id: string): Row {
  return {
    key: id,
    id,
    archiveId: "",
    kind: "pane",
    label: id,
    project: "",
    host: "",
    state: "waiting",
    summary: "",
    question: "",
    questionHash: "",
    tool: "",
    changed: 0,
    seen: 0,
    unseen: false,
    archived: false,
    putOff: true,
    archiveKind: "none",
  };
}

// bringBackAt clicks the Bring it back control of the row at index, and lets the reply to the call settle. The row must
// be drawn with that control.
async function bringBackAt(container: HTMLElement, index: number): Promise<void> {
  const row = rowsOf(container)[index];
  assert.ok(row, `no row at index ${index}`);
  const button = [...row.querySelectorAll("button")].find((item) => item.textContent === "Bring it back");
  assert.ok(button, `no Bring it back control on row ${index}`);
  await act(async () => {
    button.dispatchEvent(new Event("click", { bubbles: true }));
    await turn();
  });
}

// refusalOf reads the reason drawn on the row at index, or null when that row draws none.
function refusalOf(container: HTMLElement, index: number): string | null {
  const row = rowsOf(container)[index];
  assert.ok(row, `no row at index ${index}`);
  return row.querySelector(".refusal")?.textContent ?? null;
}

test("NoticeStack: a row whose Bring it back is refused shows the server's reason on that row, and not on another row", async (t) => {
  mockTimers(t, ["setTimeout"]);
  await withContainer(async (container) => {
    const handlers: StackHandlers = {
      bringBackRow: (item) => putOffRow(item.title),
      onBringBack: (row) => Promise.resolve(row.id === "one" ? "the question was already answered" : ""),
    };
    await act(() => {
      drawStack(container, [notice("%1", "one"), notice("%2", "two")], handlers);
    });
    await bringBackAt(container, 0);
    assert.equal(refusalOf(container, 0), "the question was already answered", "the refused row draws no reason");
    assert.equal(refusalOf(container, 1), null, "the other row draws the refused row's reason");
  });
});

test("NoticeStack: a row whose Bring it back is taken shows no refused reason, and leaves another row's reason as it is", async (t) => {
  mockTimers(t, ["setTimeout"]);
  await withContainer(async (container) => {
    const handlers: StackHandlers = {
      bringBackRow: (item) => putOffRow(item.title),
      onBringBack: (row) => Promise.resolve(row.id === "one" ? "the question was already answered" : ""),
    };
    await act(() => {
      drawStack(container, [notice("%1", "one"), notice("%2", "two")], handlers);
    });
    await bringBackAt(container, 0);
    await bringBackAt(container, 1);
    assert.equal(refusalOf(container, 0), "the question was already answered", "a taken Bring it back cleared a reason");
    assert.equal(refusalOf(container, 1), null, "a row whose Bring it back is taken draws a reason");
  });
});

test("NoticeStack: a later Bring it back the server takes clears the reason a refused one drew on its row", async (t) => {
  mockTimers(t, ["setTimeout"]);
  await withContainer(async (container) => {
    const replies = ["the question was already answered", ""];
    await act(() => {
      drawStack(container, [notice("%1", "one")], {
        bringBackRow: (item) => putOffRow(item.title),
        onBringBack: () => Promise.resolve(replies.shift() ?? ""),
      });
    });
    await bringBackAt(container, 0);
    assert.equal(refusalOf(container, 0), "the question was already answered", "the refusal drew no reason");
    await bringBackAt(container, 0);
    assert.equal(refusalOf(container, 0), null, "the taken Bring it back left the refused reason on its row");
  });
});

test("NoticeStack: a refused row's reason is forgotten when the row leaves the stack", async (t) => {
  mockTimers(t, ["setTimeout"]);
  await withContainer(async (container) => {
    const handlers: StackHandlers = {
      bringBackRow: (item) => putOffRow(item.title),
      onBringBack: () => Promise.resolve("the question was already answered"),
    };
    await act(() => {
      drawStack(container, [notice("%1", "one")], handlers);
    });
    await bringBackAt(container, 0);
    assert.equal(refusalOf(container, 0), "the question was already answered", "the refusal drew no reason");
    await act(() => {
      drawStack(container, [], handlers);
    });
    await act(() => {
      drawStack(container, [notice("%1", "one")], handlers);
    });
    assert.equal(refusalOf(container, 0), null, "the row drew a reason it had when it left the stack");
  });
});

// drawPage renders a page the stack sits in, as App does: .panes holds the inbox's title row in .list, a hidden page's
// title row, the page's title row with its strip, and the stack.
function drawPage(container: HTMLElement, notices: InAppNotice[]): void {
  render(
    <div class="panes">
      <div class="list">
        <header class="title-row" />
      </div>
      <div class="read" hidden>
        <header class="title-row" />
      </div>
      <header class="title-row">
        <div class="pane-strip" />
      </header>
      {stackOf(notices)}
    </div>,
    container,
  );
}

test("NoticeStack: the stack sits under the page's title row, its strip included, and not inside it", async (t) => {
  mockTimers(t, ["setTimeout"]);
  await withContainer(async (container) => {
    await act(() => {
      drawPage(container, [notice("%1", "one")]);
    });
    const panes = container.querySelector<HTMLElement>(".panes");
    const page = container.querySelector<HTMLElement>(".panes > .title-row");
    const stack = container.querySelector<HTMLElement>(".notices");
    assert.ok(panes && page && stack, "the page draws no .panes, title row or stack");
    placeRect(panes, { top: 100, bottom: 700, right: 1000 });
    placeRect(page, { top: 100, bottom: 260, right: 1000 });
    await act(() => {
      drawPage(container, [notice("%1", "one")]);
    });
    assert.equal(stack.style.top, "160px", "the stack does not start at the title row's bottom, relative to .panes");
    assert.equal(stack.parentElement, panes, "the stack is not a child of .panes");
    assert.equal(page.contains(stack), false, "the stack is inside the title row");
  });
});

test("NoticeStack: the stack sits under the visible title row furthest right, not one in the list or hidden", async (t) => {
  mockTimers(t, ["setTimeout"]);
  await withContainer(async (container) => {
    await act(() => {
      drawPage(container, [notice("%1", "one")]);
    });
    const panes = container.querySelector<HTMLElement>(".panes");
    const listRow = container.querySelector<HTMLElement>(".list > .title-row");
    const hiddenRow = container.querySelector<HTMLElement>(".read > .title-row");
    const page = container.querySelector<HTMLElement>(".panes > .title-row");
    assert.ok(panes && listRow && hiddenRow && page, "the page draws no title rows");
    placeRect(panes, { top: 100, bottom: 700, right: 1000 });
    placeRect(listRow, { top: 100, bottom: 500, right: 1200 });
    placeRect(hiddenRow, { top: 100, bottom: 400, right: 1100 });
    placeRect(page, { top: 100, bottom: 260, right: 900 });
    await act(() => {
      drawPage(container, [notice("%1", "one")]);
    });
    assert.equal(container.querySelector<HTMLElement>(".notices")?.style.top, "160px", "the stack is under another title row");
  });
});

test("NoticeStack: the stack is placed again when the page resizes", async (t) => {
  mockTimers(t, ["setTimeout"]);
  await withContainer(async (container) => {
    const observer = installResizeObserver();
    try {
      await act(() => {
        drawPage(container, [notice("%1", "one")]);
      });
      const panes = container.querySelector<HTMLElement>(".panes");
      const page = container.querySelector<HTMLElement>(".panes > .title-row");
      const stack = container.querySelector<HTMLElement>(".notices");
      assert.ok(panes && page && stack, "the page draws no .panes, title row or stack");
      placeRect(panes, { top: 100, bottom: 700, right: 1000 });
      placeRect(page, { top: 100, bottom: 300, right: 900 });
      for (const callback of observer.resized) {
        callback();
      }
      assert.equal(stack.style.top, "200px", "a resize did not place the stack under the title row");
    } finally {
      observer.restore();
    }
  });
});

// drawNotice renders one Notice into container, in the current act. Its props default as a stack row's do, with a
// two-minute age and a one-line body.
interface NoticeDraw {
  head: NoticeHead;
  when?: string;
  body?: string;
  act?: NoticeAct;
  onAct?: () => void;
  onRead?: () => void;
  flat?: boolean;
  unread?: boolean;
  onClick?: () => void;
}

function drawNotice(container: HTMLElement, draw: NoticeDraw): void {
  render(
    <Notice
      head={draw.head}
      when={draw.when ?? "2m"}
      body={draw.body ?? "a body"}
      act={draw.act}
      onAct={draw.onAct}
      onRead={draw.onRead}
      flat={draw.flat}
      unread={draw.unread}
      onClick={draw.onClick}
    />,
    container,
  );
}

// noticeRoot is the one notice container draws.
function noticeRoot(container: HTMLElement): HTMLElement {
  const root = container.querySelector<HTMLElement>(".notice");
  assert.ok(root, "no notice is drawn");
  return root;
}

// controlTexts reads the labels of the buttons inside root, in order.
function controlTexts(root: HTMLElement): string[] {
  return [...root.querySelectorAll("button")].map((button) => button.textContent ?? "");
}

// clickControl clicks the button of root labelled label.
function clickControl(root: HTMLElement, label: string): void {
  const button = [...root.querySelectorAll("button")].find((item) => item.textContent === label);
  assert.ok(button, `no ${label} button`);
  button.dispatchEvent(new Event("click", { bubbles: true }));
}

test("NoticeStack: an epic's notice is led by its mark", async () => {
  await withContainer(async (container) => {
    await act(() => {
      drawNotice(container, {
        head: {
          lead: { kind: "mark", detail: { centre: "running", requirements: [] } },
          dir: "",
          what: "rota-export asks you a question",
          tone: "attention",
        },
      });
    });
    assert.equal(noticeRoot(container).firstElementChild?.getAttribute("class"), "epicmark");
  });
});

test("NoticeStack: a pane's or session's notice is led by its state glyph, which names the state", async () => {
  await withContainer(async (container) => {
    await act(() => {
      drawNotice(container, {
        head: { lead: { kind: "glyph", state: "waiting" }, dir: "tidepool", what: "waiting on you", tone: "attention" },
      });
    });
    const lead = noticeRoot(container).firstElementChild;
    assert.equal(lead?.getAttribute("class"), "glyph", "the lead is not a state glyph");
    assert.equal(lead?.getAttribute("data-state"), "waiting", "the glyph does not draw the notice's state");
  });
});

test("NoticeStack: an alert's lead is an icon, drawn as the head's icon", async () => {
  await withContainer(async (container) => {
    await act(() => {
      drawNotice(container, { head: { lead: { kind: "icon", icon: "bell" }, dir: "", what: "a bell alert", tone: "" } });
    });
    const bell = noticeRoot(container).firstElementChild;
    assert.equal(bell?.getAttribute("class"), "icon", "the lead is not an icon");
    assert.ok(bell?.querySelector("path")?.getAttribute("d"), "the icon draws no path");
  });
});

test("Notices: an account question's notice draws as a limit notice with no control", async () => {
  const question: NoticeFields = {
    key: create(NoticeKeySchema, { account: "acct-1@1794855660" }),
    state: "limited",
    title: "work account limited",
  };
  await withContainer(async (container) => {
    await act(() => {
      drawNotice(container, { head: { lead: { kind: "icon", icon: "clock" }, dir: "", what: "", tone: "live" } });
    });
    const clockPath = noticeRoot(container).querySelector("path")?.getAttribute("d");
    await act(() => {
      drawNotice(container, { head: noticeHead(question, [], []), act: noticeAct(question, []) });
    });
    const root = noticeRoot(container);
    assert.equal(root.firstElementChild?.getAttribute("class"), "icon", "the lead is not an icon");
    assert.equal(root.querySelector("path")?.getAttribute("d"), clockPath, "the lead is not the limit's clock");
    assert.equal(root.getAttribute("data-tone"), "live", "the notice is not a live limit");
    assert.equal(root.querySelector(".t")?.textContent, "work account limited", "the notice does not read its title");
    assert.deepEqual(controlTexts(root), ["Dismiss"], "the account question has a control other than Dismiss");
  });
});

test("NoticeStack: the directory is drawn in its own element, and the words follow it", async () => {
  await withContainer(async (container) => {
    await act(() => {
      drawNotice(container, {
        head: { lead: { kind: "glyph", state: "waiting" }, dir: "tidepool", what: "waiting on you", tone: "attention" },
      });
    });
    const title = noticeRoot(container).querySelector(".t");
    assert.equal(title?.querySelector(".dirn")?.textContent, "tidepool", "the directory is not in the place element");
    assert.equal(title?.textContent, "tidepool waiting on you", "the words do not follow the directory");
  });
});

test("NoticeStack: the directory is drawn in the place colour, as style.css's .notice .t .dirn rule sets it", () => {
  assert.equal(styleDeclaration(".notice .t .dirn", "color"), "var(--o-role-place)");
});

test("NoticeStack: the stack sits at the right of the reading area, so style.css's .notices rule sets right and no left", () => {
  assert.notEqual(styleDeclaration(".notices", "right"), undefined, "the stack's rule sets no right");
  assert.equal(styleDeclaration(".notices", "left"), undefined, "the stack's rule sets a left");
});

test("NoticeStack: a head with no directory draws its words alone", async () => {
  await withContainer(async (container) => {
    await act(() => {
      drawNotice(container, {
        head: { lead: { kind: "icon", icon: "bell" }, dir: "", what: "halyard disk nearly full", tone: "bad" },
      });
    });
    const title = noticeRoot(container).querySelector(".t");
    assertNone(title?.querySelector(".dirn"), "an empty directory is drawn");
    assert.equal(title?.textContent, "halyard disk nearly full");
  });
});

test("NoticeStack: the second line is when, then the body's first line", async () => {
  await withContainer(async (container) => {
    await act(() => {
      drawNotice(container, {
        head: { lead: { kind: "icon", icon: "bell" }, dir: "", what: "a bell alert", tone: "" },
        when: "3h",
        body: "first line\nsecond line",
      });
    });
    const root = noticeRoot(container);
    assert.equal(root.querySelector(".when")?.textContent, "3h", "the age is not drawn as when");
    assert.equal(root.querySelector(".b")?.textContent, "first line", "the body's first line is not the second line");
  });
});

test("NoticeStack: Answer is the primary control and a click calls onAct", async () => {
  await withContainer(async (container) => {
    let acted = 0;
    await act(() => {
      drawNotice(container, {
        head: { lead: { kind: "glyph", state: "waiting" }, dir: "tidepool", what: "waiting on you", tone: "attention" },
        act: "Answer",
        onAct: () => (acted += 1),
      });
    });
    const root = noticeRoot(container);
    const answer = [...root.querySelectorAll("button")].find((button) => button.textContent === "Answer");
    assert.ok(answer?.classList.contains("primary"), "Answer is not the primary control");
    await act(() => {
      clickControl(root, "Answer");
    });
    assert.equal(acted, 1, "Answer did not call onAct once");
  });
});

test("NoticeStack: Open is an ordinary control, not the primary one", async () => {
  await withContainer(async (container) => {
    await act(() => {
      drawNotice(container, {
        head: { lead: { kind: "glyph", state: "done" }, dir: "tidepool", what: "done", tone: "" },
        act: "Open",
      });
    });
    const open = [...noticeRoot(container).querySelectorAll("button")].find((button) => button.textContent === "Open");
    assert.ok(open, "no Open control");
    assert.equal(open.classList.contains("primary"), false, "Open is drawn as the primary control");
  });
});

test("NoticeStack: a notice with no act has Dismiss as its only control", async () => {
  await withContainer(async (container) => {
    await act(() => {
      drawNotice(container, { head: { lead: { kind: "icon", icon: "bell" }, dir: "", what: "an alert", tone: "bad" }, act: null });
    });
    assert.deepEqual(controlTexts(noticeRoot(container)), ["Dismiss"]);
  });
});

test("NoticeStack: Dismiss is quiet, and a click calls onRead and not onAct", async () => {
  await withContainer(async (container) => {
    const calls: string[] = [];
    await act(() => {
      drawNotice(container, {
        head: { lead: { kind: "glyph", state: "waiting" }, dir: "tidepool", what: "waiting on you", tone: "attention" },
        act: "Answer",
        onAct: () => calls.push("act"),
        onRead: () => calls.push("read"),
      });
    });
    const root = noticeRoot(container);
    const read = [...root.querySelectorAll("button")].find((button) => button.textContent === "Dismiss");
    assert.ok(read?.classList.contains("quiet"), "Dismiss is not the quiet control");
    await act(() => {
      clickControl(root, "Dismiss");
    });
    assert.deepEqual(calls, ["read"], "Dismiss did not call onRead alone");
  });
});

test("NoticeStack: a row's controls are its act, then a quiet Dismiss that takes it off the stack, and no ×, round 8's notices", async () => {
  await withContainer(async (container) => {
    await act(() => {
      drawNotice(container, {
        head: { lead: { kind: "glyph", state: "waiting" }, dir: "tidepool", what: "waiting on you", tone: "attention" },
        act: "Open the conversation",
      });
    });
    assert.deepEqual(controlTexts(noticeRoot(container)), ["Open the conversation", "Dismiss"]);
  });
});

test("NoticeStack: a notice's act is primary while it is attention, and plain otherwise, whatever its words", async () => {
  await withContainer(async (container) => {
    for (const [tone, primary] of [
      ["attention", true],
      ["ok", false],
      ["", false],
    ] as const) {
      await act(() => {
        drawNotice(container, {
          head: { lead: { kind: "icon", icon: "doc" }, dir: "tidepool", what: "a contract for you", tone },
          act: "Read",
        });
      });
      const read = [...noticeRoot(container).querySelectorAll("button")].find((button) => button.textContent === "Read");
      assert.equal(read?.classList.contains("primary"), primary, `a ${tone || "plain"} notice's Read`);
    }
  });
});

test("NoticeStack: the rail and the lead take the notice's tone, which data-tone names, attention peach and ok green", async () => {
  await withContainer(async (container) => {
    await act(() => {
      drawNotice(container, { head: { lead: { kind: "icon", icon: "check" }, dir: "", what: "tide-alerts finished", tone: "ok" } });
    });
    assert.equal(noticeRoot(container).getAttribute("data-tone"), "ok");
  });
  assert.equal(styleDeclaration('.notice[data-tone="attention"]', "--rail"), "var(--o-role-attention)");
  assert.equal(styleDeclaration('.notice[data-tone="ok"]', "--rail"), "var(--o-role-ok)");
  assert.equal(styleDeclaration(".notice[data-tone] > .icon, .notice[data-tone] > .glyph", "color"), "var(--rail)");
});

test("NoticeCentre: a centre row keeps its rail, and its title is bold, as a stack row's is, round 8's notices", () => {
  assert.equal(styleDeclaration(".notice .t", "font-weight"), "var(--o-font-weight-bold)");
  assert.match(styleDeclaration(".notice.flat", "border-left") ?? "", /var\(--o-size-rail\) solid var\(--rail\)/);
});

test("NoticeStack: the stack is a status block", async () => {
  await withContainer(async (container) => {
    await act(() => {
      drawNotice(container, { head: { lead: { kind: "icon", icon: "bell" }, dir: "", what: "a bell alert", tone: "" } });
    });
    assert.equal(noticeRoot(container).getAttribute("role"), "status");
  });
});

test("NoticeStack: a flat notice is one button that calls onClick, with no control inside it", async () => {
  await withContainer(async (container) => {
    let clicks = 0;
    await act(() => {
      drawNotice(container, {
        head: { lead: { kind: "glyph", state: "done" }, dir: "tidepool", what: "done", tone: "" },
        flat: true,
        onClick: () => (clicks += 1),
      });
    });
    const root = noticeRoot(container);
    assert.equal(root.tagName, "BUTTON", "the flat notice is not the one button");
    assert.equal(container.querySelectorAll("button").length, 1, "the flat notice holds controls inside it");
    await act(() => {
      root.dispatchEvent(new Event("click", { bubbles: true }));
    });
    assert.equal(clicks, 1, "the flat notice did not call onClick once");
  });
});

test("NoticeStack: an unread flat notice is marked unread, and a read one is not", async () => {
  await withContainer(async (container) => {
    const head: NoticeHead = { lead: { kind: "glyph", state: "done" }, dir: "tidepool", what: "done", tone: "" };
    await act(() => {
      drawNotice(container, { head, flat: true, unread: true });
    });
    assert.ok(noticeRoot(container).classList.contains("unread"), "an unread notice is not marked");
    await act(() => {
      drawNotice(container, { head, flat: true, unread: false });
    });
    assert.equal(noticeRoot(container).classList.contains("unread"), false, "a read notice is marked unread");
  });
});
