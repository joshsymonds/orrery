import assert from "node:assert/strict";
import { test } from "node:test";

import { create } from "@bufbuild/protobuf";
import { type JSX, render } from "preact";
import { act } from "preact/test-utils";

import {
  ConversationContextSchema,
  ConversationStateSchema,
  HostStatusResponseSchema,
} from "./gen/orrery/v1/orrery_pb";
import type { Conversation } from "./conversation";
import { Head, type HeadMenu, type HeadProps } from "./head";
import type { Row } from "./rows";
import { installTestDom, removeTestDom } from "./testdom";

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
  markSeen: noop,
  archive: null,
  keys: noop,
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
    askingWords: "",
    badges: [],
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
  const button = container.querySelector<HTMLElement>(".icon.more");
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

test("HeadTitle: the place crumb is the row's directory, the page crumb is the title, and no state or blocker is drawn", async () => {
  await withHead(<Head {...headProps({ row: makeRow({ project: "/home/owner/code/tidepool" }) })} />, (container) => {
    assert.equal(container.querySelector(".crumb.place")?.textContent ?? null, "tidepool");
    assert.equal(container.querySelector(".crumb.here")?.textContent ?? null, "Tide table cache warm-up");
    assert.equal(container.querySelector(".state"), null);
    assert.equal(container.querySelector(".blocker"), null);
  });
});

test("HeadTitle: the place crumb names its host for the phone layout", async () => {
  const props = headProps({
    row: makeRow({ project: "/home/owner/code/tidepool" }),
    conversation: conversationOf("", 174000n, 200000n),
    host: { host: "halyard" },
    showStrip: true,
  });
  await withHead(<Head {...props} />, (container) => {
    const place = container.querySelector(".crumb.place");
    assert.equal(place?.getAttribute("data-host") ?? null, "halyard");
    assert.equal(place?.textContent ?? null, "tidepool", "the host is drawn by the phone layout's style, not as text");
  });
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
    const find = container.querySelector(".title-row .icon.find") as Node;
    const more = container.querySelector(".title-row .icon.more") as Node;
    assert.ok((context as Node).compareDocumentPosition(find) & Node.DOCUMENT_POSITION_FOLLOWING, "Find follows the context");
    assert.ok((context as Node).compareDocumentPosition(more) & Node.DOCUMENT_POSITION_FOLLOWING, "More follows the context");
    assert.equal(container.querySelectorAll(".ctx").length, 1, "the context is drawn once");
  });
});

test("HeadBand: the machine row is its own band after the title row, holding the host alone and no meter", async () => {
  const props = headProps({ conversation: conversationOf("Ship it.", 86000n, 1000000n), host: loadedHost, showStrip: true });
  await withHead(<Head {...props} />, (container) => {
    const titleRow = container.querySelector(".convo-head > .title-row");
    const band = container.querySelector(".convo-head > .machine-band");
    assert.notEqual(band, null, "the machine band is a child of the head");
    assert.equal(titleRow?.querySelector(".pane-strip"), null, "the title row holds no machine row");
    assert.equal(titleRow?.nextElementSibling, band, "the band follows the title row");
    assert.equal(band?.nextElementSibling ?? null, null, "nothing follows the band: the goal and the asks are not in the head");
    assert.equal(band?.querySelector(".pane-strip-host")?.textContent ?? null, "vermission");
    assert.notEqual(band?.querySelector(".pane-strip-host svg.icon"), null, "the host is marked with the host icon");
    assert.equal(band?.querySelectorAll(".meter").length, 0, "the band draws no meter");
    assert.equal(band?.querySelector(".ctx"), null, "the context is not in the band");
    assert.equal(container.querySelectorAll(".meter").length, 0, "the head draws no meter");
  });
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
    assert.equal(container.querySelector(".machine-band"), null);
    assert.notEqual(container.querySelector(".title-row .ctx"), null, "the context still draws");
  });
  await withHead(<Head {...headProps({ conversation, host: loadedHost, showStrip: false })} />, (container) => {
    assert.equal(container.querySelector(".machine-band"), null);
    assert.equal(container.querySelector(".ctx"), null);
  });
});

test("PhoneHead: a context with no tokens draws no context in the title row", async () => {
  const props = headProps({ conversation: conversationOf("", 0n, 200000n), showStrip: true, narrow: true });
  await withHead(<Head {...props} />, (container) => {
    assert.equal(container.querySelector(".title-row .ctx"), null, "no empty context beside More");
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
    assert.notEqual(container.querySelector(".compact"), null, "the head is folded");
    assert.equal(container.querySelector(".title-row .ctx")?.getAttribute("data-level") ?? null, "ok");
    assert.equal(container.querySelector(".machine-band"), null);
  });
});

test("HeadTitle: with no host the place crumb names none", async () => {
  const props = headProps({ conversation: conversationOf("", 174000n, 200000n), showStrip: false });
  await withHead(<Head {...props} />, (container) => {
    assert.equal(container.querySelector(".crumb.place")?.hasAttribute("data-host") ?? null, false);
  });
});

test("HeadTitle: find is titled Find  / and calls onFind", async () => {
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
      const find = container.querySelector<HTMLElement>("[title='Find  /']");
      assert.equal(find?.getAttribute("aria-label") ?? null, "Find in this conversation");
      await click(find as HTMLElement);
      assert.equal(finds, 1);
    },
  );
});

test("HeadTitle: More is titled Archive, hide meters, keys, and opens a menu of its items with their keys", async () => {
  await withHead(<Head {...headProps({ menu: menuOf({ archive: noop }) })} />, async (container) => {
    assert.equal(more(container).getAttribute("title"), "Archive, hide meters, keys");
    assert.equal(more(container).getAttribute("aria-expanded"), "false");
    await click(more(container));
    assert.equal(more(container).getAttribute("aria-expanded"), "true");
    assert.deepEqual(
      menuItems(container).map((item) => [item.label, item.key]),
      [
        ["Find in this conversation", "/"],
        ["Hide the meters", "m"],
        ["Mark seen", "x"],
        ["Archive", null],
        ["Keys", "?"],
      ],
    );
  });
});

test("HeadTitle: each menu item runs its callback and closes the menu", async () => {
  const ran: string[] = [];
  const props = headProps({
    onFind: () => ran.push("find"),
    menu: menuOf({
      toggleStrips: () => ran.push("meters"),
      markSeen: () => ran.push("unseen"),
      archive: () => ran.push("archive"),
      keys: () => ran.push("keys"),
    }),
  });
  await withHead(<Head {...props} />, async (container) => {
    const expected = ["find", "meters", "unseen", "archive", "keys"];
    for (const [index, name] of expected.entries()) {
      await click(more(container));
      const item = menuItems(container)[index];
      assert.notEqual(item, undefined, `menu item ${index} is drawn`);
      await click(item?.element as HTMLElement);
      assert.equal(ran[index], name);
      assert.equal(container.querySelector(".head-menu"), null, "choosing an item closes the menu");
    }
  });
});

test("HeadTitle: the meters item says Show the meters while the meters are hidden", async () => {
  await withHead(<Head {...headProps({ menu: menuOf({ stripsShown: false }) })} />, async (container) => {
    await click(more(container));
    assert.equal(menuItems(container)[1]?.label, "Show the meters");
    assert.equal(menuItems(container)[1]?.key, "m");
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
    <Head {...headProps({ conversation: conversationOf(goal, 0n, 0n), askingWords: "rota-export asks" })} />,
    (container) => {
      const head = container.querySelector(".convo-head");
      assert.deepEqual(
        Array.from(head?.children ?? []).map((child) => child.className),
        ["title-row"],
        "the head is its title row alone",
      );
      assert.equal(head?.textContent?.includes(goal) ?? true, false, "the goal is not drawn");
      assert.equal(head?.textContent?.includes("rota-export asks") ?? true, false, "the asks are not drawn");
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
    assert.equal(container.querySelector(".title-row .back"), null);
  });
  await withHead(<Head {...headProps()} />, (container) => {
    assert.notEqual(container.querySelector(".title-row .back"), null, "given onBack, the back button is drawn");
  });
});

test("PhoneHead: a folded head draws the title row and CompactHead, never the strip or band", async () => {
  const conversation = conversationOf("Ship the warm-up.", 174000n, 200000n);
  const host = create(HostStatusResponseSchema, {
    host: "halyard",
    stats: [{ label: "cpu", value: "71%", percent: 71, level: "warn" }],
  });
  const props = headProps({ conversation, host, showStrip: true, narrow: true, askingWords: "rota-export asks" });
  await withHead(<Head {...props} fold="open" />, (container) => {
    assert.notEqual(container.querySelector(".machine-band"), null, "open draws the machine band");
    assert.equal(container.querySelector(".compact"), null, "open draws no folded line");
  });
  await withHead(<Head {...props} fold="reading" />, (container) => {
    assertFolded(container);
  });
  await withHead(<Head {...props} fold="hidden" />, (container) => {
    assertFolded(container);
  });
});

// assertFolded checks what a folded head draws: the title row and the folded line, and no strip.
function assertFolded(container: HTMLElement): void {
  assert.notEqual(container.querySelector(".title-row"), null, "the title row is drawn");
  assert.notEqual(container.querySelector(".compact"), null, "the folded line is drawn");
  assert.equal(container.querySelector(".machine-band"), null, "the machine band is not drawn");
}

test("PhoneHead: a tap on the folded line calls onShow", async () => {
  let shows = 0;
  await withHead(
    <Head
      {...headProps({
        fold: "reading",
        narrow: true,
        onShow: () => {
          shows += 1;
        },
      })}
    />,
    async (container) => {
      await click(container.querySelector(".compact") as HTMLElement);
      assert.equal(shows, 1);
    },
  );
});

test("PhoneHead: with asking words the folded line is attention and draws them", async () => {
  await withHead(
    <Head {...headProps({ fold: "reading", narrow: true, askingWords: "rota-export asks" })} />,
    (container) => {
      assert.equal(container.querySelector(".compact")?.classList.contains("attention") ?? false, true);
      assert.equal(container.querySelector(".cask")?.textContent ?? null, "rota-export asks");
    },
  );
});
