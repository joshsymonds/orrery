import assert from "node:assert/strict";
import { test } from "node:test";

import { create } from "@bufbuild/protobuf";
import { type JSX, render } from "preact";
import { act } from "preact/test-utils";

import {
  ConversationContextSchema,
  ConversationStateSchema,
  HeadlessSessionSchema,
  HostEntrySchema,
  HostStatusResponseSchema,
} from "./gen/orrery/v1/orrery_pb";
import type { Conversation } from "./conversation";
import { Head, type HeadMenu, type HeadProps } from "./head";
import { rowsFrom, type Row } from "./rows";
import { assertNone, installTestDom, removeTestDom } from "./testdom";
import { styleDeclaration } from "./teststyle";

// withHead renders the element into a fresh test DOM, runs the check on its container, and removes the DOM.
async function withHead(
  element: JSX.Element,
  check: (container: HTMLElement) => void | Promise<void>,
): Promise<void> {
  const window = installTestDom();
  const container = document.createElement("div");
  try {
    render(element, container);
    await check(container);
  } finally {
    render(null, container);
    await removeTestDom(window);
  }
}

// click dispatches a click on the element and lets Preact draw what it changes.
async function click(element: Element): Promise<void> {
  await act(() => {
    element.dispatchEvent(new Event("click", { bubbles: true, cancelable: true }));
  });
}

const noop = () => {};

function makeRow(init: Partial<Row>): Row {
  return {
    putOff: false,
    tool: "",
    key: "pane:halyard:%14",
    id: "%14",
    archiveId: "rotaplan",
    kind: "pane",
    label: "Tide table cache warm-up",
    project: "/home/owner/code/tidepool",
    host: "halyard",
    state: "working",
    summary: "",
    question: "",
    questionHash: "",
    changed: 0,
    seen: 0,
    unseen: false,
    archived: false,
    archiveKind: "none",
    ...init,
  };
}

// conversationOf is a conversation whose state holds the goal and the context given.
function conversationOf(goal: string, tokens: bigint, window: bigint): Conversation {
  const state = create(ConversationStateSchema, {
    goal,
    context: create(ConversationContextSchema, { tokens, window }),
  });
  return { transcript: "", seq: 0n, items: [], oldest: 0n, more: false, state, unfinished: [], queued: [], unsent: [] };
}

const menuOf = (init: Partial<HeadMenu> = {}): HeadMenu => ({
  stripsShown: true,
  toggleStrips: noop,
  openWindow: noop,
  markSeen: noop,
  archive: null,
  pin: noop,
  ...init,
});

// headProps is the Head an open desktop conversation draws, with nothing asking and no strip host, unless init says so.
function headProps(init: Partial<HeadProps> = {}): HeadProps {
  return {
    row: makeRow({}),
    conversation: null,
    title: "Tide table cache warm-up",
    host: null,
    showStrip: false,
    onBack: noop,
    note: "",
    fold: "open",
    narrow: false,
    onFind: noop,
    onHide: noop,
    onShow: noop,
    menu: menuOf(),
    ...init,
  };
}

// more is the More button of the title row.
function more(container: HTMLElement): HTMLElement {
  const button = container.querySelector<HTMLElement>(".btn.more");
  assert.notEqual(button, null, "the More button is drawn");
  return button as HTMLElement;
}

// menuItems is each item of the open More menu, as its label and the key it is listed with.
function menuItems(container: HTMLElement): Array<{ label: string; key: string | null; element: HTMLElement }> {
  return Array.from(container.querySelectorAll<HTMLElement>(".head-menu [role='menuitem']")).map((element) => ({
    label: element.firstChild?.textContent ?? "",
    key: element.querySelector("kbd")?.textContent ?? null,
    element,
  }));
}

test("HeadTitle: show the listed harness until the stream names the running model, only while open", async () => {
  const session = create(HeadlessSessionSchema, { id: "example", harness: "codex" });
  const [row] = rowsFrom([], [], [session]);
  const props = headProps({ row });
  await withHead(<Head {...props} />, (container) => {
    assert.equal(container.querySelector(".session-engine")?.textContent, "Codex");
  });
  const conversation = {
    ...conversationOf("", 0n, 0n),
    state: create(ConversationStateSchema, { session: { ...session, model: "example-director" } }),
  };
  await withHead(<Head {...props} conversation={conversation} />, (container) => {
    assert.equal(container.querySelector(".session-engine")?.textContent, "Codex · example-director");
  });
  await withHead(<Head {...props} conversation={conversation} fold="reading" narrow />, (container) => {
    assertNone(container.querySelector(".session-engine"));
  });
});

test("HeadTitle: the place crumb is the row's directory, the page crumb is the title, and no state or blocker is drawn", async () => {
  await withHead(<Head {...headProps({ row: makeRow({ project: "/home/owner/code/tidepool" }) })} />, (container) => {
    assert.equal(container.querySelector(".crumb.place")?.textContent ?? null, "tidepool");
    assert.equal(container.querySelector(".crumb.here")?.textContent ?? null, "Tide table cache warm-up");
    assertNone(container.querySelector(".state"));
    assertNone(container.querySelector(".blocker"));
  });
});

test("HeadTitle: the place crumb names its host only while the machine's band is folded away, round 8's D7", async () => {
  const props = headProps({
    row: makeRow({ project: "/home/owner/code/tidepool" }),
    conversation: conversationOf("", 174000n, 200000n),
    host: { host: "halyard" },
    showStrip: true,
  });
  await withHead(<Head {...props} />, (container) => {
    assert.ok(container.querySelector(".machine-band") !== null, "the band is drawn");
    assert.equal(
      container.querySelector(".crumb.place")?.hasAttribute("data-host"),
      false,
      "the band names the machine, so the crumb does not",
    );
  });
  for (const folded of [{ showStrip: false }, { fold: "reading" as const, narrow: true }]) {
    await withHead(<Head {...props} {...folded} />, (container) => {
      assertNone(container.querySelector(".machine-band"), "the band is folded away");
      const place = container.querySelector(".crumb.place");
      assert.equal(place?.getAttribute("data-host") ?? null, "halyard");
      assert.equal(place?.textContent ?? null, "tidepool", "the host is drawn by the phone layout's style, not as text");
    });
  }
});

// loadedHost is a host with a stat of each kind the machine band draws.
const loadedHost = create(HostStatusResponseSchema, {
  host: "vermission",
  stats: [
    { label: "net", value: "↓551K ↑72K", level: "ok" },
    { label: "cpu", value: "93% 25/32", percent: 93, level: "warn" },
    { label: "ram", value: "19G", percent: 30, level: "ok" },
    { label: "disk io", value: "↓6K ↑2M", level: "ok" },
    { label: "disk", value: "50%", percent: 50, level: "ok" },
  ],
});

test("HeadBand: the context sits in the title row's line, named with its tokens, before Find and More", async () => {
  const props = headProps({ conversation: conversationOf("", 86000n, 1000000n), host: loadedHost, showStrip: true });
  await withHead(<Head {...props} />, (container) => {
    const context = container.querySelector(".convo-head > .title-row .line1 .ctx");
    assert.notEqual(context, null, "the context is in the title row's line");
    assert.equal(context?.querySelector(".name")?.textContent ?? null, "context");
    assert.equal(context?.querySelector(".pct")?.textContent ?? null, "9%");
    assert.equal(context?.querySelector(".used")?.textContent ?? null, "86k of 1M");
    const find = container.querySelector(".title-row .btn.find") as Node;
    const more = container.querySelector(".title-row .btn.more") as Node;
    assert.ok((context as Node).compareDocumentPosition(find) & Node.DOCUMENT_POSITION_FOLLOWING, "Find follows the context");
    assert.ok((context as Node).compareDocumentPosition(more) & Node.DOCUMENT_POSITION_FOLLOWING, "More follows the context");
    assert.equal(container.querySelectorAll(".ctx").length, 1, "the context is drawn once");
  });
});

test("HeadBand: the machine row is its own band after the title row, led by the word machine, then the host and each of its meters, round 8's D7", async () => {
  const props = headProps({
    conversation: conversationOf("Ship it.", 86000n, 1000000n),
    host: { host: loadedHost.host, stats: loadedHost.stats },
    showStrip: true,
  });
  await withHead(<Head {...props} />, (container) => {
    const titleRow = container.querySelector(".convo-head > .title-row");
    const band = container.querySelector(".convo-head > .machine-band");
    assert.notEqual(band, null, "the machine band is a child of the head");
    assertNone(titleRow?.querySelector(".pane-strip") ?? null, "the title row holds no machine row");
    assert.ok(titleRow?.nextElementSibling === band, "the band follows the title row");
    assert.ok((band?.nextElementSibling ?? null) === null, "nothing follows the band: the goal and the asks are not in the head");
    assert.ok(band?.firstElementChild?.matches(".machine-lead") === true, "the band begins with its lead");
    assert.equal(band?.querySelector(".machine-lead > .rowlabel")?.textContent ?? null, "machine", "the row says what it is");
    assert.equal(band?.querySelector(".machine-lead .pane-strip-host")?.textContent ?? null, "vermission");
    assert.ok(band?.querySelector(".pane-strip-host svg.icon") !== null, "the host is marked with the host icon");
    const meters = Array.from(band?.querySelectorAll<HTMLElement>(".meter") ?? []);
    assert.deepEqual(
      meters.map((meter) => [meter.querySelector(".name")?.textContent, meter.querySelector(".value")?.textContent, meter.className]),
      [
        ["net", "↓551K ↑72K", "meter series-1 level-ok"],
        ["cpu", "93% 25/32", "meter series-2 level-warn"],
        ["ram", "19G", "meter series-3 level-ok"],
        ["disk io", "↓6K ↑2M", "meter series-4 level-ok"],
        ["disk", "50%", "meter series-5 level-ok"],
      ],
      "each stat is a meter in the order the status gives, each in the next series colour, at its level",
    );
    assert.equal(meters[1]?.querySelector<HTMLElement>(".bar > i")?.style.width, "93%", "a meter's bar is filled to its percent");
    assertNone(band?.querySelector(".ctx") ?? null, "the context is not in the band");
  });
});

test("HeadBand: a row whose host does not answer draws the band with the word machine and its host offline, and no meter", async () => {
  const props = headProps({
    row: makeRow({ unreachable: true, host: "halyard" }),
    host: { host: "halyard", stats: loadedHost.stats },
    showStrip: true,
    entry: create(HostEntrySchema, { name: "halyard", reachable: false }),
    now: 1000,
  });
  await withHead(<Head {...props} />, (container) => {
    const band = container.querySelector(".convo-head > .machine-band");
    assert.equal(band?.querySelector(".rowlabel")?.textContent ?? null, "machine");
    assert.equal(band?.querySelector(".pane-strip-host .heard.offline")?.textContent ?? null, "offline · never heard");
    assert.equal(band?.querySelectorAll(".meter").length, 0, "a host that does not answer has no meters");
  });
});

test("HeadBand: a meter is a cell of the meter's width on the desk's band, and the band's word is in the label face's capitals", () => {
  assert.equal(styleDeclaration(".machine-band .meter", "width"), "var(--o-layout-meter-cell)");
  assert.equal(styleDeclaration(".machine-band .rowlabel", "text-transform"), "uppercase");
});

test("HeadBand: the context carries its name and tokens as its tooltip, for the widths that drop the word", async () => {
  const props = headProps({ conversation: conversationOf("", 86000n, 1000000n), host: loadedHost, showStrip: true });
  await withHead(<Head {...props} />, (container) => {
    assert.equal(container.querySelector(".title-row .ctx")?.getAttribute("title") ?? null, "context: 86k of a 1M window");
  });
});

test("HeadBand: with no host the head draws no machine band, and with the meters hidden it draws neither band nor context", async () => {
  const conversation = conversationOf("", 86000n, 1000000n);
  await withHead(<Head {...headProps({ conversation, host: null, showStrip: true })} />, (container) => {
    assertNone(container.querySelector(".machine-band"));
    assert.ok(container.querySelector(".title-row .ctx") !== null, "the context still draws");
  });
  await withHead(<Head {...headProps({ conversation, host: loadedHost, showStrip: false })} />, (container) => {
    assertNone(container.querySelector(".machine-band"));
    assertNone(container.querySelector(".ctx"));
  });
});

test("PhoneHead: a context with no tokens draws no context in the title row", async () => {
  const props = headProps({ conversation: conversationOf("", 0n, 200000n), showStrip: true, narrow: true });
  await withHead(<Head {...props} />, (container) => {
    assertNone(container.querySelector(".title-row .ctx"), "no empty context beside More");
  });
});

test("PhoneHead: folded, the title row keeps the context beside More, and the machine band is not drawn", async () => {
  const props = headProps({
    conversation: conversationOf("", 30000n, 200000n),
    host: loadedHost,
    showStrip: true,
    fold: "reading",
    narrow: true,
  });
  await withHead(<Head {...props} />, (container) => {
    assert.equal(container.querySelector(".convo-head")?.getAttribute("data-fold"), "reading", "the head is folded");
    assert.equal(container.querySelector(".title-row .ctx")?.getAttribute("data-level") ?? null, "ok");
    assertNone(container.querySelector(".machine-band"));
  });
});

test("HeadTitle: with no host the place crumb names none", async () => {
  const props = headProps({ conversation: conversationOf("", 174000n, 200000n), showStrip: false });
  await withHead(<Head {...props} />, (container) => {
    assert.equal(container.querySelector(".crumb.place")?.hasAttribute("data-host") ?? null, false);
  });
});

test("HeadTitle: Find is a raised button that says Find with its key, titled with what it does, and calls onFind, round 8's D7", async () => {
  let finds = 0;
  await withHead(
    <Head
      {...headProps({
        onFind: () => {
          finds += 1;
        },
      })}
    />,
    async (container) => {
      const find = container.querySelector<HTMLElement>(".title-row button.btn.find");
      assert.equal(find?.getAttribute("aria-label") ?? null, "Find in this conversation");
      assert.equal(find?.getAttribute("title") ?? null, "Find in this conversation");
      assert.equal(find?.querySelector("span")?.textContent ?? null, "Find", "Find says what it is in a word");
      assert.equal(find?.querySelector("kbd")?.textContent ?? null, null, "no shortcut hint");
      assert.ok(find?.querySelector("svg.icon") !== null, "with its magnifier");
      await click(find as HTMLElement);
      assert.equal(finds, 1);
    },
  );
});

test("HeadTitle: More is a raised button that says More, its tip naming what it holds, and opens a menu of its items with their keys, Open in a new window first", async () => {
  await withHead(<Head {...headProps({ menu: menuOf({ archive: noop }) })} />, async (container) => {
    assert.ok(more(container).matches("button.btn"), "More is raised, on the ground a button has");
    assert.equal(more(container).querySelector("span")?.textContent, "More", "More says what it is in a word");
    assert.equal(more(container).getAttribute("title"), "Open in a new window, archive, hide the machine");
    assert.equal(more(container).getAttribute("aria-expanded"), "false");
    await click(more(container));
    assert.equal(more(container).getAttribute("aria-expanded"), "true");
    assert.deepEqual(
      menuItems(container).map((item) => [item.label, item.key]),
      [
        ["Open in a new window", null],
        ["Find in this conversation", null],
        ["Hide the machine", null],
        ["Mark seen", null],
        ["Archive", null],
        ["Pin beside conversation", null],
      ],
    );
  });
});

test("HeadTitle: no control of the head is a bare icon: Find and More are raised buttons, their icons at the icon's size, round 8's D7", () => {
  assert.equal(styleDeclaration(".btn", "background"), "var(--o-surface-raised)", "a raised button's ground");
  assert.equal(styleDeclaration(".convo-head > .title-row .btn > .icon", "width"), "var(--o-size-icon)");
});

test("HeadTitle: each menu item runs its callback and closes the menu", async () => {
  const ran: string[] = [];
  const props = headProps({
    onFind: () => ran.push("find"),
    menu: menuOf({
      openWindow: () => ran.push("window"),
      toggleStrips: () => ran.push("meters"),
      markSeen: () => ran.push("unseen"),
      archive: () => ran.push("archive"),
      pin: () => ran.push("keys"),
    }),
  });
  await withHead(<Head {...props} />, async (container) => {
    const expected = ["window", "find", "meters", "unseen", "archive", "keys"];
    for (const [index, name] of expected.entries()) {
      await click(more(container));
      const item = menuItems(container)[index];
      assert.notEqual(item, undefined, `menu item ${index} is drawn`);
      await click(item?.element as HTMLElement);
      assert.equal(ran[index], name);
      assertNone(container.querySelector(".head-menu"), "choosing an item closes the menu");
    }
  });
});

test("HeadTitle: the machine's item says Show the machine while the machine's band is hidden", async () => {
  await withHead(<Head {...headProps({ menu: menuOf({ stripsShown: false }) })} />, async (container) => {
    await click(more(container));
    assert.equal(menuItems(container)[2]?.label, "Show the machine");
    assert.equal(menuItems(container)[2]?.key, null);
  });
});

test("HeadTitle: Archive is listed only when archive is given", async () => {
  await withHead(<Head {...headProps({ menu: menuOf({ archive: null }) })} />, async (container) => {
    await click(more(container));
    assert.equal(
      menuItems(container).some((item) => item.label === "Archive"),
      false,
      "no archive, no Archive item",
    );
  });
  await withHead(<Head {...headProps({ menu: menuOf({ archive: noop }) })} />, async (container) => {
    await click(more(container));
    assert.equal(
      menuItems(container).some((item) => item.label === "Archive"),
      true,
      "archive given, Archive item drawn",
    );
  });
});

test("HeadTitle: Hide the header is listed only when narrow, and runs onHide", async () => {
  let hides = 0;
  const onHide = () => {
    hides += 1;
  };
  await withHead(<Head {...headProps({ narrow: false, onHide })} />, async (container) => {
    await click(more(container));
    assert.equal(
      menuItems(container).some((item) => item.label === "Hide the header"),
      false,
      "wide, no Hide the header item",
    );
  });
  await withHead(<Head {...headProps({ narrow: true, onHide })} />, async (container) => {
    await click(more(container));
    const hide = menuItems(container).find((item) => item.label === "Hide the header");
    assert.equal(hide?.key ?? null, null, "Hide the header has no key");
    await click(hide?.element as HTMLElement);
    assert.equal(hides, 1);
  });
});

test("HeadTitle: folded on the phone, More holds Show the header in Hide the header's place, and it runs onShow", async () => {
  for (const fold of ["reading", "hidden"] as const) {
    let shows = 0;
    await withHead(<Head {...headProps({ narrow: true, fold, onShow: () => (shows += 1) })} />, async (container) => {
      await click(more(container));
      assert.equal(menuItems(container).some((item) => item.label === "Hide the header"), false);
      const show = menuItems(container).find((item) => item.label === "Show the header");
      assert.ok(show !== undefined, `${fold}, More offers Show the header`);
      await click(show.element);
      assert.equal(shows, 1);
    });
  }
});

test("HeadTitle: a note draws under the row as an alert", async () => {
  const note = "Could not archive this session: the server did not answer. Nothing changed.";
  await withHead(<Head {...headProps({ note })} />, (container) => {
    const alert = container.querySelector(".title-row + .page-note[role='alert']");
    assert.equal(alert?.textContent ?? null, note);
  });
});

test("HeadTitle: the open head draws no goal and no ask under the title row, round 8's D9", async () => {
  const goal = "Every port’s tide table is cached through December 17 and the warm-up is one command.";
  await withHead(
    <Head {...headProps({ conversation: conversationOf(goal, 0n, 0n) })} />,
    (container) => {
      const head = container.querySelector(".convo-head");
      assert.deepEqual(
        Array.from(head?.children ?? []).map((child) => child.className),
        ["title-row"],
        "the head is its title row alone",
      );
      assert.equal(head?.textContent?.includes(goal) ?? true, false, "the goal is not drawn");
    },
  );
});

test("HeadTitle: the project's name is a link that calls onProject, and is a label without it", async () => {
  let opened = 0;
  const row = makeRow({ project: "/home/josh/code/tidepool" });
  await withHead(<Head {...headProps({ row, onProject: () => (opened += 1) })} />, async (container) => {
    const name = container.querySelector<HTMLElement>(".crumbs .place");
    assert.equal(name?.tagName ?? null, "BUTTON");
    assert.equal(name?.textContent ?? null, "tidepool");
    await click(name as HTMLElement);
    assert.equal(opened, 1);
  });
  await withHead(<Head {...headProps({ row })} />, (container) => {
    assert.equal(container.querySelector(".crumbs .place")?.tagName ?? null, "SPAN");
  });
});

test("HeadTitle: with no onBack the title row draws no back button", async () => {
  await withHead(<Head {...headProps({ onBack: undefined })} />, (container) => {
    assertNone(container.querySelector(".title-row .back"));
  });
  await withHead(<Head {...headProps()} />, (container) => {
    assert.ok(container.querySelector(".title-row .back") !== null, "given onBack, the back button is drawn");
  });
});

test("PhoneHead: a folded head is the title row alone, with no line of asks or badges and no band, round 8's D9", async () => {
  const conversation = conversationOf("Ship the warm-up.", 174000n, 200000n);
  const host = create(HostStatusResponseSchema, {
    host: "halyard",
    stats: [{ label: "cpu", value: "71%", percent: 71, level: "warn" }],
  });
  const props = headProps({ conversation, host: { host: host.host, stats: host.stats }, showStrip: true, narrow: true });
  await withHead(<Head {...props} fold="open" />, (container) => {
    assert.ok(container.querySelector(".machine-band") !== null, "open draws the machine band");
  });
  for (const fold of ["reading", "hidden"] as const) {
    await withHead(<Head {...props} fold={fold} />, (container) => {
      const head = container.querySelector(".convo-head");
      assert.deepEqual(
        Array.from(head?.children ?? []).map((child) => child.className),
        ["title-row"],
        `${fold}, the head is its title row alone`,
      );
    });
  }
});

// phoneRule is a rule of the phone's media block, whose lines are indented by two spaces.
const phoneRule = (selector: string, property: string) => styleDeclaration(`  ${selector}`, property);

test("PhoneHead: on the phone Back and More are raised, More as its icon alone at the touch size, and Find is in More, round 8's D7", () => {
  assert.equal(phoneRule(".convo-head > .title-row .back", "background"), "var(--o-surface-raised)");
  assert.equal(phoneRule(".convo-head > .title-row .btn.more", "width"), "var(--o-size-control-touch)");
  assert.equal(phoneRule(".convo-head > .title-row .btn.more > span", "display"), "none");
  assert.equal(phoneRule(".convo-head > .title-row .btn.find", "display"), "none");
});

test("PhoneHead: the phone's machine band is its label and its meters in a grid of four, naming the host only when it does not answer", () => {
  assert.equal(phoneRule(".convo-head .machine-band", "grid-template-columns"), "repeat(4, minmax(0, 1fr))");
  assert.equal(phoneRule(".convo-head .machine-band .pane-strip-host:not(:has(.offline))", "display"), "none");
});
