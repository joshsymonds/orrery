import assert from "node:assert/strict";
import { test } from "node:test";

import { create, type MessageInitShape, toJson } from "@bufbuild/protobuf";
import { render } from "preact";
import { act } from "preact/test-utils";

import { App } from "./app";
import { createClients, createTransport } from "./client";
import {
  BackgroundTaskSchema,
  ConversationStateSchema,
  type HostStatusResponse,
  HostStatusResponseSchema,
} from "./gen/orrery/v1/orrery_pb";
import type { Address } from "./router";
import type { Row } from "./rows";
import { assertNone, installTestDom, removeTestDom, teardownOnce } from "./testdom";
import { styleDeclaration } from "./teststyle";
import { turn, until } from "./testwait";

// Each test's name carries the word PaneMotion or HeldLayout. The checks open the conversation's running things from their
// activity lines, then read the data-move the App draws on the held layout's elements, and the elements a move leaves mounted
// until their animationend, which each check dispatches itself. No check waits on the clock: a move's end is the animationend
// the element's animation fires, dispatched here as the browser fires it.

const now = 1000;
const desk = 1600;
const phone = 400;
const reducedQuery = "(prefers-reduced-motion: reduce)";

type Dom = ReturnType<typeof installTestDom>;

// FakeServer answers each unary call with an empty message, and holds each conversation stream open once it has sent the
// conversation's state, with the running things every test opens.
class FakeServer {
  readonly clients = createClients(createTransport({ baseUrl: "https://orrery.test", fetch: (input, init) => this.fetch(input, init) }));

  private async fetch(input: RequestInfo | URL, init?: RequestInit): Promise<Response> {
    const path = new URL(new Request(input, init).url).pathname;
    if (path.endsWith("/WatchConversation")) {
      const stream = new ReadableStream<Uint8Array>({ start: (controller) => controller.enqueue(envelope(running)) });
      return new Response(stream, { status: 200, headers: { "content-type": "application/connect+json" } });
    }
    return new Response("{}", { status: 200, headers: { "content-type": "application/json" } });
  }
}

// envelope frames a stream message as Connect's JSON streaming frames it: a flag of 0, the payload's length, the payload.
function envelope(message: object): Uint8Array {
  const payload = new TextEncoder().encode(JSON.stringify(message));
  const bytes = new Uint8Array(5 + payload.byteLength);
  new DataView(bytes.buffer).setUint32(1, payload.byteLength);
  bytes.set(payload, 5);
  return bytes;
}

function agent(id: string, subagentType: string, description: string): MessageInitShape<typeof BackgroundTaskSchema> {
  return { id, subagentType, description, type: "agent", status: "running", started: BigInt(now - 60) };
}

// running is the conversation's one message: three running agents, each opened from its line.
const running = {
  transcript: "s1.jsonl",
  seq: "1",
  reset: true,
  items: [],
  state: toJson(
    ConversationStateSchema,
    create(ConversationStateSchema, {
      background: [agent("a1", "Explore", "Map the rota"), agent("a2", "Plan", "Sort the holds"), agent("a3", "Check", "Run the tests")],
    }),
  ),
};

// sessionRow is the session s1, whose conversation the tests open.
function sessionRow(init: Partial<Row> = {}): Row {
  return {
    putOff: false,
    tool: "",
    key: "session:s1",
    id: "s1",
    kind: "session",
    label: "auth work",
    project: "/work/api",
    host: "",
    state: "done",
    summary: "",
    question: "",
    questionHash: "",
    changed: 0,
    seen: 0,
    unseen: false,
    archived: false,
    archiveKind: "session",
    archiveId: "s1",
    ...init,
  };
}

// runsMoves makes each element that carries a data-move run the animation style.css draws for it. The document lists those
// animations, each by the element it is on: a card and the chat column on their own element, and a neck on its ::before. As in
// the browser, an element's own getAnimations leaves its pseudo-elements out, so a neck's draw-back is seen only through the
// document. The window runs no CSS animation, so a leaving card or neck stays until the animationend a check dispatches ends it.
function runsMoves(window: Dom): void {
  const doc = window.document as unknown as { getAnimations: () => unknown[] };
  doc.getAnimations = () =>
    [...window.document.querySelectorAll("[data-move]")].map((element) => ({ effect: { target: element } }));
}

// reduceMotion makes the window match reduced motion, and leaves every other query to the window. App reads the query at mount.
function reduceMotion(window: Dom): void {
  type Query = ReturnType<Dom["matchMedia"]>;
  const matchMedia = window.matchMedia.bind(window);
  const reduced = (media: string): Query =>
    ({ media, matches: true, addEventListener: () => undefined, removeEventListener: () => undefined }) as unknown as Query;
  window.matchMedia = (query: string) => (query === reducedQuery ? reduced(query) : matchMedia(query));
}

// Setup is how a mount differs from the inbox at the desk: reduced motion, the Archived view, and the serving host's status.
interface Setup {
  reduced?: boolean;
  archived?: boolean;
  host?: HostStatusResponse;
}

// mountApp mounts App at width in a fresh DOM, open on the conversation of s1, and runs check with the container once the
// conversation's three activity lines are drawn. App is unmounted and the DOM removed when the test ends, or as soon as signal
// aborts first.
async function mountApp(
  signal: AbortSignal,
  width: number,
  check: (container: HTMLElement) => void | Promise<void>,
  { reduced = false, archived = false, host }: Setup = {},
): Promise<void> {
  const window = installTestDom();
  window.innerWidth = width;
  runsMoves(window);
  if (reduced) {
    reduceMotion(window);
  }
  const container = document.createElement("div");
  document.body.append(container);
  const { clients } = new FakeServer();
  const address: Address = { view: archived ? "archived" : "inbox", entry: { kind: "session", id: "s1" } };
  const teardown = teardownOnce(signal, async () => {
    await act(() => {
      render(null, container);
    });
    container.remove();
    await removeTestDom(window);
  });
  try {
    await act(() => {
      render(<App rows={[sessionRow({ archived })]} now={now} clients={clients} address={address} host={host} />, container);
    });
    await until(signal, () => container.querySelectorAll(".activity-line").length === 3, "the three activity lines", {
      step: () => act(turn),
    });
    await check(container);
  } finally {
    await teardown();
  }
}

// press clicks an element and lets Preact draw what the click changed.
async function press(element: HTMLElement): Promise<void> {
  await act(() => {
    element.dispatchEvent(new Event("click"));
  });
}

// openLine presses the activity line of the running thing with the id.
function openLine(container: HTMLElement, id: string): Promise<void> {
  return press(one(container, `.activity-line[data-key="${id}"]`));
}

// animationEnd fires the animationend an element's animation fires when it has run, and lets Preact draw what that changed. The
// event bubbles, as the browser's does, so the panes hear it.
async function animationEnd(element: HTMLElement): Promise<void> {
  await act(() => {
    element.dispatchEvent(new Event("animationend", { bubbles: true }));
  });
}

// one returns the first element under root that matches selector, which must be there.
function one(root: ParentNode, selector: string): HTMLElement {
  const found = root.querySelector<HTMLElement>(selector);
  assert.ok(found !== null, `no element matches ${selector}`);
  return found;
}

// titleOf is the title a held card or sheet names its running thing by.
function titleOf(held: HTMLElement): string | null {
  return one(held, ".held-title").textContent;
}

// foldBack is the Fold back control of the held card.
function foldBack(container: HTMLElement): HTMLElement {
  return one(container, 'article.held-card button[aria-label="Fold back"]');
}

test("PaneMotion open: opening a running thing marks the card, the conversation's neck and the chat column with data-move=open", (t) =>
  mountApp(t.signal, desk, async (container) => {
    await openLine(container, "a1");
    assert.equal(one(container, "article.held-card").getAttribute("data-move"), "open", "the card rises");
    assert.equal(one(container, '.list .row[data-held="convo"]').getAttribute("data-move"), "open", "the conversation's neck grows");
    assert.equal(one(container, "section.read.held").getAttribute("data-move"), "open", "the chat column moves to the right");
  }));

test("PaneMotion open: in the Archived view the running thing's row and the tab around it carry the move too", (t) =>
  mountApp(
    t.signal,
    desk,
    async (container) => {
      await openLine(container, "a1");
      const tab = one(container, '.list .convo-block[data-held="tab"]');
      assert.equal(tab.getAttribute("data-move"), "open", "the tab's ground fades in");
      const open = one(tab, '.row[data-held="open"]');
      assert.equal(open.dataset.key, "running:a1");
      assert.equal(open.getAttribute("data-move"), "open", "the running thing's neck grows");
      await animationEnd(one(container, "article.held-card"));
      assertNone(container.querySelector("article.held-card[data-move]"), "the card's animationend clears its data-move");
      assert.equal(open.getAttribute("data-move"), "open", "the neck has not ended");
    },
    { archived: true },
  ));

test("PaneMotion open: the chat moves from the middle on its own, and its animationend clears the column's open mark while the card keeps its own", (t) =>
  mountApp(t.signal, desk, async (container) => {
    await openLine(container, "a1");
    await animationEnd(one(container, 'section.read[data-move="open"] > .reader'));
    assertNone(container.querySelector("section.read[data-move]"), "the column's mark clears on the chat's animationend");
    assert.equal(one(container, "article.held-card").getAttribute("data-move"), "open", "the card is not moved by the chat's move");
  }));

test("PaneMotion switch: switching to another running thing keeps the old card with data-move=leave beside the new card with data-move=switch, until the old one's animationend removes it", (t) =>
  mountApp(t.signal, desk, async (container) => {
    await openLine(container, "a1");
    await openLine(container, "a2");
    const leaving = one(container, 'article.held-card[data-move="leave"]');
    assert.equal(titleOf(leaving), "Explore · Map the rota");
    assert.equal(container.querySelectorAll("article.held-card").length, 2, "the old card stays mounted beside the new one");
    assert.equal(titleOf(one(container, 'article.held-card[data-move="switch"]')), "Plan · Sort the holds", "the new card rises");
    await animationEnd(leaving);
    assertNone(container.querySelector('article.held-card[data-move="leave"]'), "the old card is removed on its animationend");
    assert.equal(container.querySelectorAll("article.held-card").length, 1, "only the new card remains");
    assert.equal(one(container, "article.held-card").getAttribute("data-move"), "switch", "the new card keeps its move until its own animationend");
  }));

test("PaneMotion switch: a switch that repeats the last one draws its move again, once the new card's animationend has cleared it", (t) =>
  mountApp(t.signal, desk, async (container) => {
    await openLine(container, "a1");
    await openLine(container, "a2");
    await animationEnd(one(container, 'article.held-card[data-move="leave"]'));
    await animationEnd(one(container, "article.held-card"));
    assertNone(container.querySelector("article.held-card[data-move]"), "the first switch has ended");
    await openLine(container, "a3");
    assert.equal(titleOf(one(container, 'article.held-card[data-move="switch"]')), "Check · Run the tests", "the second switch rises");
    assert.equal(container.querySelectorAll("article.held-card").length, 2, "the card it leaves stays mounted");
  }));

test("PaneMotion close: Fold back keeps the card with data-move=leave until its animationend, then the conversation is alone", (t) =>
  mountApp(t.signal, desk, async (container) => {
    await openLine(container, "a1");
    await press(foldBack(container));
    await animationEnd(one(container, 'article.held-card[data-move="leave"]'));
    assertNone(container.querySelector("article.held-card"), "the card is removed on its animationend");
    assertNone(container.querySelector("section.read.held"), "the conversation is alone");
    assert.ok(container.querySelector(".reader") !== null, "the conversation's reader is drawn");
  }));

test("PaneMotion close: while the card folds the chat carries data-move=close and leaves the held layout, so it moves to the middle", (t) =>
  mountApp(t.signal, desk, async (container) => {
    await openLine(container, "a1");
    await press(foldBack(container));
    assert.ok(container.querySelector('article.held-card[data-move="leave"]') !== null, "the card stays mounted while it folds");
    assert.equal(one(container, "section.read").getAttribute("data-move"), "close", "the chat carries the close move");
    assertNone(container.querySelector("section.read.held"), "the chat is no longer in the held layout while the card folds");
  }));

test("PaneMotion close: after Fold back the conversation's neck stays drawn as it draws back, and its own animationend takes it out", (t) =>
  mountApp(t.signal, desk, async (container) => {
    await openLine(container, "a1");
    await press(foldBack(container));
    await animationEnd(one(container, 'article.held-card[data-move="leave"]'));
    const neck = one(container, '.list .row[data-held="convo"][data-move="leave"]');
    await animationEnd(neck);
    assertNone(container.querySelector(".list [data-held]"), "the neck is taken out at its own animationend");
  }));

test("PaneMotion phone: the phone's sheet opens with data-move=open, and the chat does not move", (t) =>
  mountApp(t.signal, phone, async (container) => {
    await openLine(container, "a1");
    assert.equal(one(container, "section.held-sheet").getAttribute("data-move"), "open", "the sheet unfolds");
    assertNone(container.querySelector("section.read[data-move]"), "the chat does not move");
  }));

test("PaneMotion phone: the band under the head arrives over var(--o-move-state) while the sheet that hangs from it opens, and its own animationend clears its move", (t) =>
  mountApp(t.signal, phone, async (container) => {
    assert.equal(styleDeclaration('  .convo-head > .head-band[data-move="open"]', "animation"), "move-fade var(--o-move-state)");
    await openLine(container, "a1");
    const band = one(container, ".convo-head > .head-band");
    assert.equal(band.getAttribute("data-move"), "open", "the band arrives with the sheet");
    await animationEnd(band);
    assert.equal(band.hasAttribute("data-move"), false, "the band's animationend clears its own move");
    assert.equal(one(container, "section.held-sheet").getAttribute("data-move"), "open", "the sheet's move is its own");
  }));

test("PaneMotion reduced: under reduced motion opening and folding back set no data-move, and the card is gone at once after Fold back", (t) =>
  mountApp(
    t.signal,
    desk,
    async (container) => {
      await openLine(container, "a1");
      assert.ok(container.querySelector("article.held-card") !== null, "the running thing is held");
      assertNone(container.querySelector("[data-move]"), "opening draws no data-move");
      await press(foldBack(container));
      assertNone(container.querySelector("article.held-card"), "the card is gone at once after Fold back");
      assertNone(container.querySelector("[data-move]"), "folding back draws no data-move");
    },
    { reduced: true },
  ));

test("HeldLayout: at 1600 a held running thing leaves the inbox expanded, with no overlay and no rail", (t) =>
  mountApp(t.signal, desk, async (container) => {
    await openLine(container, "a1");
    const panes = one(container, ".panes");
    assert.equal(panes.classList.contains("overlay"), false);
    assert.equal(panes.dataset.inbox, "expanded");
    assertNone(container.querySelector("nav.rail.start"), "no rail is drawn");
  }));

test("HeldLayout: at 1000 a held running thing takes the inbox's room, so the inbox draws as its rail until Fold back", (t) =>
  mountApp(t.signal, 1000, async (container) => {
    const panes = one(container, ".panes");
    assert.equal(panes.classList.contains("overlay"), true, "the layout is overlaid");
    assert.equal(panes.dataset.inbox, "expanded", "the inbox is expanded with nothing held");
    await openLine(container, "a1");
    assert.equal(panes.dataset.inbox, "collapsed", "the inbox draws as its rail");
    assert.ok(container.querySelector("nav.rail.start") !== null, "the rail is drawn");
    assert.ok(container.querySelector('section[aria-label="reader"]:not([hidden])') !== null, "the conversation stays drawn");
    await press(foldBack(container));
    assert.equal(panes.dataset.inbox, "expanded", "Fold back draws the inbox as it was");
  }));

test("HeldLayout: a pinned conversation's column draws no activity line, so a line always acts on the conversation it names", (t) =>
  mountApp(t.signal, desk, async (container) => {
    await press(one(container, 'section[aria-label="reader"] .convo-head button[aria-label="More"]'));
    const pin = [...container.querySelectorAll<HTMLElement>('.convo-head [role="menuitem"]')].find((entry) =>
      entry.textContent?.startsWith("Pin"),
    );
    assert.ok(pin !== undefined, "More offers the pin");
    await press(pin);
    const pinned = one(container, 'section[aria-label="pinned reader"]:not([hidden])');
    assertNone(pinned.querySelector('[aria-label="running now"]'), "the pinned column draws no activity lines");
    assert.equal(container.querySelectorAll('[aria-label="running now"]').length, 1, "only the cursor's conversation draws its lines");
  }));

test("HeldLayout: at a phone's width the conversation's meters draw in the band under its title row", (t) =>
  mountApp(
    t.signal,
    412,
    (container) => {
      const meters = one(container, ".pane-strip");
      const titleRow = one(container, ".title-row");
      assert.notEqual(
        titleRow.compareDocumentPosition(meters) & Node.DOCUMENT_POSITION_FOLLOWING,
        0,
        "the meters come after the title row",
      );
    },
    { host: create(HostStatusResponseSchema, { host: "box" }) },
  ));
