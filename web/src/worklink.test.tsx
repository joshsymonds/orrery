import assert from "node:assert/strict";
import { test, type TestContext } from "node:test";

import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { type JSX, render } from "preact";
import { act } from "preact/test-utils";

import { type Contract, ContractSchema } from "./gen/orrery/v1/contracts_pb";
import { type Design, DesignContractSchema, DesignSchema } from "./gen/orrery/v1/designs_pb";
import { type Epic, EpicSchema, EpicsGetResponseSchema } from "./gen/orrery/v1/epics_pb";
import { App } from "./app";
import { createClients, createTransport } from "./client";
import { epicsView, type EpicsView, noEpics } from "./epics";
import { Head } from "./head";
import type { Address } from "./router";
import type { Row } from "./rows";
import type { SeenClock, SeenWindow } from "./seen";
import { iconPath } from "./glyphs";
import { assertNone, assertSame, installTestDom, removeTestDom, teardownOnce } from "./testdom";
import { styleDeclaration } from "./teststyle";
import { turn, until } from "./testwait";
import { type WorkLinkItem, workLinksOf } from "./work";
import { WorkLink } from "./worklink";

// Each test draws into a container on the document, and reads the DOM only. The session is s1, and the things it works on are
// built from the fixtures below, through workLinksOf, as the middle conversation's head is.

const session = "s1";
const repository = "widgets-5d0c1a7";
const noop = () => undefined;
const now = 1000;
const wideWidth = 1024;

// withDom gives the check a container on the document, and removes the container and the DOM however the check ends.
async function withDom(check: (container: HTMLElement) => void | Promise<void>): Promise<void> {
  const window = installTestDom();
  const container = document.createElement("div");
  document.body.appendChild(container);
  try {
    await check(container);
  } finally {
    render(null, container);
    container.remove();
    await removeTestDom(window);
  }
}

// draw renders the element into the container, and flushes its effects.
function draw(container: HTMLElement, element: JSX.Element): void {
  act(() => {
    render(element, container);
  });
}

// all returns the elements under root that match selector, in document order.
function all(root: ParentNode, selector: string): HTMLElement[] {
  return Array.from(root.querySelectorAll<HTMLElement>(selector));
}

// one returns the first element under root that matches selector, which must be there.
function one(root: ParentNode, selector: string): HTMLElement {
  const found = root.querySelector<HTMLElement>(selector);
  assert.ok(found !== null, `no element matches ${selector}`);
  return found;
}

// makeEpic is a live epic of the repository that session steers, unless init says otherwise.
function makeEpic(slug: string, init: MessageInitShape<typeof EpicSchema> = {}): Epic {
  return create(EpicSchema, {
    id: `${repository}/${slug}`,
    repository,
    slug,
    outcome: "",
    live: true,
    steering: session,
    ...init,
  });
}

// makeContract is a proposed contract that session proposed, whose id is its repository and slug joined.
function makeContract(slug: string, init: MessageInitShape<typeof ContractSchema> = {}): Contract {
  return create(ContractSchema, {
    id: `${repository}/${slug}`,
    repository,
    title: slug,
    care: "limited",
    state: "proposed",
    version: 1n,
    openDecisions: 0n,
    conversation: session,
    ...init,
  });
}

// makeDesign is a design that session works, which holds the contracts given.
function makeDesign(id: string, title: string, contracts: MessageInitShape<typeof DesignContractSchema>[] = []): Design {
  return create(DesignSchema, { id, title, conversation: session, created: 10n, state: "", ofOne: false, contracts });
}

// heldBy is a design's contract that holds the epic with the slug given, as a design's contract names it.
function heldBy(slug: string): MessageInitShape<typeof DesignContractSchema> {
  return { id: `${repository}/${slug}`, epic: `${repository}/${slug}`, title: slug, repository };
}

// viewOf is the epics view of the epics given, each detailed by the questions it asks, if any.
function viewOf(epics: Epic[], asking: string[] = []): EpicsView {
  return epicsView(
    epics,
    new Map(
      epics
        .filter((epic) => asking.includes(epic.slug))
        .map((epic) => [epic.id, create(EpicsGetResponseSchema, { epic, questions: [{ id: "Q1", text: "Use Postgres?" }] })]),
    ),
  );
}

// row is the conversation the head draws: a pane that holds nothing the head reads.
function row(): Row {
  return {
    key: "api",
    id: "%1",
    archiveId: session,
    kind: "pane",
    label: "orrery",
    project: "/work/orrery",
    host: "den",
    state: "working",
    summary: "",
    question: "",
    questionHash: "",
    tool: "",
    changed: 200,
    seen: 200,
    unseen: false,
    archived: false,
    archiveKind: "session",
    putOff: false,
  };
}

// headWith draws the middle conversation's head with the work links given, at the width given.
function headWith(links: WorkLinkItem[] | undefined, narrow: boolean): JSX.Element {
  return (
    <Head
      row={row()}
      conversation={null}
      title="Orrery work links"
      host={null}
      showStrip={false}
      onBack={noop}
      note=""
      fold="open"
      narrow={narrow}
      onFind={noop}
      onHide={noop}
      onShow={noop}
      menu={{ stripsShown: false, toggleStrips: noop, openWindow: noop, markSeen: noop, archive: null, keys: noop }}
      workLinks={links === undefined ? undefined : { items: links, onOpen: noop, onAll: noop }}
    />
  );
}

// namesOf is the name each link of root draws, in order, leaving out "+n".
function namesOf(root: ParentNode): string[] {
  return all(root, ".wlink:not(.all) .nm").map((name) => name.textContent ?? "");
}

// links is every link of root but "+n", in order.
function linksOf(root: ParentNode): HTMLElement[] {
  return all(root, ".wlink:not(.all)");
}

test("WorkLink: the links follow the title inside the title row", async () => {
  await withDom((container) => {
    const links = workLinksOf(session, [makeDesign("d1", "Round 8 links")], noEpics, []);
    draw(container, headWith(links, false));

    const title = one(container, ".title-row .crumb.here");
    const drawn = one(container, ".title-row .wlinks");
    assert.ok(title.compareDocumentPosition(drawn) & Node.DOCUMENT_POSITION_FOLLOWING, "the links come after the title");
    assertNone(drawn.closest(".crumbs"), "the links are not a crumb");
    assert.equal(title.textContent, "Orrery work links");
  });
});

test("WorkLink: under 760px the links stand on the crumbs' first line after the project's name, and the title keeps its own line", async () => {
  await withDom((container) => {
    const links = workLinksOf(session, [makeDesign("orrery-0668c87/round8-links", "Round 8 links")], noEpics, []);
    draw(container, headWith(links, true));

    const crumbs = one(container, ".title-row .crumbs");
    assert.deepEqual(
      Array.from(crumbs.children)
        .filter((child) => !child.classList.contains("sep"))
        .map((child) => child.className),
      ["crumb place project-name", "crumb work", "crumb here"],
      "the project, then the links, then the title",
    );
    assert.deepEqual(namesOf(one(crumbs, ".crumb.work")), ["round8-links"]);
    assertNone(container.querySelector(".title-row .acts .wlinks"), "the commands hold no links on the phone");
  });
});

test("WorkLink: a design link names its short name, and a designless epic's link its slug, round 8's D22", async () => {
  await withDom((container) => {
    // The rail epic is held by the design, so only the picker, which no design holds, is a link of its own.
    const design = makeDesign("orrery-0668c87/round8-links", "Round 8 links", [heldBy("rail")]);
    const view = viewOf([makeEpic("rail"), makeEpic("picker")]);
    draw(container, <WorkLink items={workLinksOf(session, [design], view, [])} narrow={false} onOpen={noop} onAll={noop} />);

    assert.deepEqual(namesOf(container), ["round8-links", "picker"]);
    const [designLink, epicLink] = linksOf(container);
    assert.equal(designLink.getAttribute("title"), "Open round8-links");
    assert.equal(epicLink.getAttribute("title"), "Open picker");
  });
});

test("WorkLink: a design's face is one dot per contract in its tone, the design's mark while it has none, round 8's designFace", async () => {
  await withDom((container) => {
    const design = makeDesign("orrery-0668c87/tide-alerts", "Tide alerts", [
      { ...heldBy("feed"), state: "accepted", epicPhase: "released", position: 1n },
      { ...heldBy("office"), state: "accepted", epicPhase: "building", position: 2n },
      { id: `${repository}/history`, state: "proposed", position: 3n },
    ]);
    const empty = makeDesign("orrery-0668c87/quiet-hours", "Quiet hours");
    draw(container, <WorkLink items={workLinksOf(session, [design, empty], noEpics, [])} narrow={false} onOpen={noop} onAll={noop} />);
    // The designs are linked by when they were made, then by id: quiet-hours, then tide-alerts.
    const [withMark, withDots] = linksOf(container);
    assert.deepEqual(
      all(withDots, ".dotgrid > i").map((dot) => dot.dataset.tone),
      ["ok", "live", "attention"],
      "released, building and proposed, in position order",
    );
    assert.equal(withMark.querySelector("svg.design-mark path")?.getAttribute("d"), iconPath("design"), "a design with no contract is its mark");
  });
});

test("WorkLink: an epic's face is its rim, and a contract's its doc in its state's tone", async () => {
  await withDom((container) => {
    const items = workLinksOf(session, [], viewOf([makeEpic("rail")]), [makeContract("picker-spec")]);
    draw(container, <WorkLink items={items} narrow={false} onOpen={noop} onAll={noop} />);
    const [epicLink, contractLink] = linksOf(container);
    assert.ok(epicLink.querySelector("svg.epicmark") !== null, "the epic leads with its rim");
    assert.equal(contractLink.querySelector<HTMLElement>(".wlink-doc")?.dataset.tone, "attention", "a proposed contract's doc is attention");
  });
});

test("WorkLink: only the stand-in design of a contract proposed with no design is left out; a real design with one contract is linked", async () => {
  await withDom((container) => {
    const lone = makeContract("picker-spec");
    const standIn = create(DesignSchema, {
      id: lone.id,
      title: "picker-spec",
      conversation: session,
      created: 5n,
      ofOne: true,
      contracts: [{ id: lone.id, state: "proposed", position: 1n }],
    });
    const realOfOne = create(DesignSchema, {
      id: "orrery-0668c87/one-thing",
      title: "One thing",
      conversation: session,
      created: 6n,
      ofOne: true,
      contracts: [{ id: `${repository}/only`, state: "proposed", position: 1n }],
    });
    const items = workLinksOf(session, [standIn, realOfOne], noEpics, [lone]);
    assert.deepEqual(
      items.map((item) => item.key),
      ["design:orrery-0668c87/one-thing", `contract:${lone.id}`],
      "the real design is linked, and the stand-in's contract is linked on its own",
    );
  });
});

test("WorkLink: a dot stands between the title and the links, and the links are on the body's ground in the body face, bold", () => {
  assert.equal(styleDeclaration(".wlink", "font-weight"), "var(--o-font-weight-bold)");
  assert.equal(styleDeclaration(".wlink", "color"), "var(--o-ink-1)");
  assert.equal(styleDeclaration(".wlink.all", "font-weight"), "var(--o-font-weight-regular)");
});

test("WorkLink: three things give two links and +1 at the desk, and one link and +2 under 760px", async () => {
  await withDom((container) => {
    const items = workLinksOf(session, [makeDesign("d1", "Round 8 links")], viewOf([makeEpic("rail")]), [
      makeContract("picker-spec"),
    ]);
    assert.equal(items.length, 3);

    draw(container, <WorkLink items={items} narrow={false} onOpen={noop} onAll={noop} />);
    assert.equal(linksOf(container).length, 2, "two links at the desk");
    assert.equal(one(container, ".wlink.all").textContent, "+1");

    draw(container, <WorkLink items={items} narrow={true} onOpen={noop} onAll={noop} />);
    assert.equal(linksOf(container).length, 1, "one link under 760px");
    assert.equal(one(container, ".wlink.all").textContent, "+2");
  });
});

test("WorkLink: no link holds a chevron, a state word or an ask", async () => {
  await withDom((container) => {
    // The epic asks, the contract has a decision open, and the design is working: none of that is drawn on a link.
    const items = workLinksOf(
      session,
      [makeDesign("d1", "Round 8 links")],
      viewOf([makeEpic("rail")], ["rail"]),
      [makeContract("picker-spec", { openDecisions: 2n })],
    );
    draw(container, <WorkLink items={items} narrow={false} onOpen={noop} onAll={noop} />);

    const links = linksOf(container);
    assert.equal(links.length, 2);
    for (const [index, link] of links.entries()) {
      assert.equal(link.children.length, 2, "a link is its face and its name, and nothing else");
      assert.equal(link.lastElementChild?.textContent, items[index].name, "its name is its words");
      assert.equal(link.querySelector(".chevron, .pill, .st, .sub"), null, "no chevron, pill, state or ask");
    }
  });
});

test("WorkLink: a conversation that works on nothing draws no links", async () => {
  await withDom((container) => {
    draw(container, <WorkLink items={[]} narrow={false} onOpen={noop} onAll={noop} />);
    assertNone(container.querySelector(".wlinks"), "no span for nothing");

    const items = workLinksOf("", [makeDesign("d1", "Round 8 links")], noEpics, [makeContract("picker-spec")]);
    draw(container, headWith(items, false));
    assertNone(container.querySelector(".title-row .wlinks"), "an empty session draws no links, whatever the epics and designs hold");
  });
});

test("WorkLink: +n is no dropdown: its press calls onAll, which holds the list of all of them, and no menu is drawn", async () => {
  await withDom((container) => {
    let alls = 0;
    const items = workLinksOf(session, [makeDesign("d1", "Round 8 links")], viewOf([makeEpic("rail")]), [
      makeContract("picker-spec"),
    ]);
    draw(container, <WorkLink items={items} narrow={false} onOpen={noop} onAll={() => (alls += 1)} />);
    const more = one(container, ".wlink.all");
    assert.equal(more.getAttribute("title"), "All 3 things this conversation is working on");
    act(() => {
      more.click();
    });
    assert.equal(alls, 1);
    assertNone(container.querySelector(".menu, [role='menu']"), "no menu opens");
  });
});

test("WorkLink: the lit key lights the link of the thing the sheet holds, or the design that holds it, and +n while the sheet holds the list", async () => {
  await withDom((container) => {
    const design = makeDesign("orrery-0668c87/round8-links", "Round 8 links", [heldBy("rail")]);
    const items = workLinksOf(session, [design], viewOf([makeEpic("rail"), makeEpic("picker"), makeEpic("tiles")]), []);
    draw(container, <WorkLink items={items} narrow={false} lit={`epic:${repository}/rail`} onOpen={noop} onAll={noop} />);
    assert.deepEqual(
      linksOf(container).map((link) => link.getAttribute("aria-current")),
      ["true", null],
      "the design is lit while its epic is held",
    );
    draw(container, <WorkLink items={items} narrow={false} lit="designs:api" onOpen={noop} onAll={noop} />);
    assert.equal(one(container, ".wlink.all").getAttribute("aria-current"), "true", "+n is lit while the list is held");
  });
});

// quietFetch answers the app's calls with an empty body, and a conversation's stream with a body that stays open, so no
// conversation arrives and no timer runs.
async function quietFetch(input: RequestInfo | URL, init?: RequestInit): Promise<Response> {
  const request = new Request(input, init);
  if (new URL(request.url).pathname.endsWith("/WatchConversation")) {
    return new Response(new ReadableStream<Uint8Array>({ start() {} }), {
      status: 200,
      headers: { "content-type": "application/connect+json" },
    });
  }
  return new Response("{}", { status: 200, headers: { "content-type": "application/json" } });
}

// withApp mounts App at the desk over the row, epics and designs given, in a fresh DOM, and runs check with its container.
// App is unmounted and the DOM removed when the test ends, or as soon as signal aborts first.
async function withApp(
  signal: AbortSignal,
  setup: { rows: Row[]; epics: EpicsView; designs: Design[] },
  check: (container: HTMLElement) => void | Promise<void>,
): Promise<void> {
  const window = installTestDom();
  window.innerWidth = wideWidth;
  const container = document.createElement("div");
  document.body.append(container);
  const clients = createClients(createTransport({ baseUrl: "https://orrery.test", fetch: quietFetch }));
  const teardown = teardownOnce(signal, async () => {
    await act(() => {
      render(null, container);
    });
    container.remove();
    await removeTestDom(window);
  });
  try {
    await act(() => {
      render(<App rows={setup.rows} epics={setup.epics} designs={setup.designs} now={now} clients={clients} />, container);
    });
    await check(container);
  } finally {
    await teardown();
  }
}

// press sends a key to the document, as the owner's key does.
async function press(key: string): Promise<void> {
  await act(() => {
    document.dispatchEvent(new KeyboardEvent("keydown", { key, cancelable: true }));
  });
}

// recordScrolls replaces scrollIntoView on the test window's elements with one that records the element it is called on:
// happy-dom has no layout, so its own does nothing. The record holds the elements in the order they were scrolled.
function recordScrolls(t: TestContext): Element[] {
  const scrolled: Element[] = [];
  t.mock.method(HTMLElement.prototype, "scrollIntoView", function (this: Element) {
    scrolled.push(this);
  });
  return scrolled;
}

test("WorkLink: pressing an epic link opens its epic panel", (t) =>
  withApp(
    t.signal,
    {
      rows: [row()],
      epics: viewOf([makeEpic("rail"), makeEpic("picker")]),
      designs: [makeDesign("d1", "Round 8 links", [heldBy("rail")])],
    },
    (container) => {
      assertNone(container.querySelector('article.held-card[data-kind="epic"]'), "no epic card before the press");
      act(() => {
        one(container, '.wlink[title="Open picker"]').click();
      });
      assert.ok(
        container.querySelector('article.held-card[data-kind="epic"]') !== null,
        "pressing the epic's link holds its card",
      );
    },
  ));

test("WorkLink: +n holds the list of all the conversation works on as the card set into it, titled by how many things, and a row opens its thing in the list's place", (t) =>
  withApp(
    t.signal,
    {
      rows: [row()],
      epics: viewOf([makeEpic("rail"), makeEpic("picker")]),
      designs: [
        makeDesign("orrery-0668c87/first", "First", [heldBy("rail")]),
        makeDesign("orrery-0668c87/second", "Second"),
        makeDesign("orrery-0668c87/third", "Third"),
      ],
    },
    async (container) => {
      assertSame(one(container, ".title-row .wlink.all").textContent, "+2");
      await act(() => one(container, ".title-row .wlink.all").click());
      const card = one(container, 'article.held-card[data-kind="designs"]');
      assertSame(card.querySelector(".held-kind")?.textContent, "designs");
      assertSame(card.querySelector(".held-title")?.textContent, "4 things", "three designs and the epic no design holds");
      assert.deepEqual(
        all(card, ".hrow.design .dtab .nm").map((name) => name.textContent),
        ["first", "second", "third"],
      );
      assert.ok(container.querySelector('.inbox .convo-block[data-held="tab"]') !== null, "the conversation's block is the tab");
      assert.ok(container.querySelector('.inbox .row[data-held="convo"]') !== null, "the conversation's row is the neck");
      assertNone(container.querySelector('.inbox [data-held="open"]'), "no row is the open one: the list is the whole block");
      await act(() => all(card, ".hrow.design")[1].click());
      assertNone(container.querySelector('article.held-card[data-kind="designs"]'), "the list is let go");
      assert.ok(
        container.querySelector('article.held-card[data-kind="design"][aria-label="second"]') !== null,
        "the row's design is held in its place",
      );
    },
  ));

test("WorkLink: the list's Fold back lets it go, and the conversation is alone again", (t) =>
  withApp(
    t.signal,
    {
      rows: [row()],
      epics: viewOf([makeEpic("picker")]),
      designs: [makeDesign("orrery-0668c87/first", "First"), makeDesign("orrery-0668c87/second", "Second")],
    },
    async (container) => {
      await act(() => one(container, ".title-row .wlink.all").click());
      assert.ok(container.querySelector('article.held-card[data-kind="designs"]') !== null, "the list is held");
      await act(() => one(container, 'article.held-card[data-kind="designs"] .fold-back').click());
      assertNone(container.querySelector("article.held-card"), "Fold back lets the list go");
      assert.ok(container.querySelector(".title-row .wlink.all") !== null, "the title names its work again");
    },
  ));

test("WorkLink: pressing a design link brings its tab into the inbox", (t) =>
  withApp(
    t.signal,
    {
      rows: [row()],
      epics: viewOf([makeEpic("rail"), makeEpic("picker")]),
      designs: [makeDesign("d1", "Round 8 links", [heldBy("rail")])],
    },
    async (container) => {
      const scrolled = recordScrolls(t);
      await press("b");
      assertSame(container.querySelector(".panes")?.getAttribute("data-inbox"), "collapsed", "the inbox is collapsed");
      act(() => {
        one(container, '.wlink[title="Open d1"]').click();
      });
      assert.ok(container.querySelector('article.held-card[data-kind="design"]') !== null, "the press holds the design's card");
      const tab = one(container, '.design-tab[data-key="design:d1"]');
      assert.deepEqual(scrolled, [tab], "the design's tab is scrolled into view");
    },
  ));

const phoneWidth = 412;
const deskWidth = 1600;
const sessionAddress: Address = { view: "inbox", entry: { kind: "session", id: session } };

// Stream is a watch stream the App opened on the fake transport, and controller feeds it while it is open.
interface Stream {
  controller: ReadableStreamDefaultController<Uint8Array> | null;
}

// streamingFetch answers the app's unary calls with an empty body, and holds each watch stream open, for the check to feed.
function streamingFetch(streams: Stream[]): (input: RequestInfo | URL, init?: RequestInit) => Promise<Response> {
  return async (input, init) => {
    const request = new Request(input, init);
    if (!new URL(request.url).pathname.endsWith("/WatchConversation")) {
      return new Response("{}", { status: 200, headers: { "content-type": "application/json" } });
    }
    const stream: Stream = { controller: null };
    streams.push(stream);
    const body = new ReadableStream<Uint8Array>({
      start: (controller) => {
        stream.controller = controller;
      },
    });
    return new Response(body, { status: 200, headers: { "content-type": "application/connect+json" } });
  };
}

// emit feeds one message, framed as Connect's JSON streaming frames it, to a stream the App still holds open.
function emit(stream: Stream, message: object): void {
  assert.ok(stream.controller !== null, "the stream is open");
  const payload = new TextEncoder().encode(JSON.stringify(message));
  const bytes = new Uint8Array(5 + payload.byteLength);
  bytes[0] = 0;
  new DataView(bytes.buffer).setUint32(1, payload.byteLength);
  bytes.set(payload, 5);
  stream.controller.enqueue(bytes);
}

// runningState is the session's conversation as its stream reports it: a running agent and a running shell.
function runningState(): object {
  return {
    transcript: "s1.jsonl",
    seq: "1",
    reset: true,
    items: [],
    state: {
      background: [
        {
          id: "agent-1",
          type: "agent",
          description: "Find the caller",
          subagentType: "Explore",
          activity: "Grep keeperFor",
          status: "running",
          started: String(now - 125),
        },
        { id: "shell-1", type: "shell", description: "just dev", status: "running", started: "0" },
      ],
    },
  };
}

// sessionRow is the headless session s1, the row the page shows for the conversation the work links name.
function sessionRow(): Row {
  return {
    key: `session:${session}`,
    id: session,
    archiveId: session,
    kind: "session",
    archiveKind: "session",
    label: "notes",
    project: "/work/api",
    host: "",
    state: "working",
    summary: "",
    question: "",
    questionHash: "",
    tool: "",
    changed: 0,
    seen: 0,
    unseen: false,
    archived: false,
    putOff: false,
  };
}

// withStreamedApp mounts App over the rows and epics at the width given, in a fresh DOM, and runs check with the container
// and the streams it opened. App is unmounted and the DOM removed when the test ends, or as soon as signal aborts first.
async function withStreamedApp(
  signal: AbortSignal,
  setup: { width: number; rows: Row[]; epics: EpicsView; address?: Address },
  check: (container: HTMLElement, streams: Stream[]) => void | Promise<void>,
): Promise<void> {
  const window = installTestDom();
  window.innerWidth = setup.width;
  const container = document.createElement("div");
  document.body.append(container);
  const streams: Stream[] = [];
  const clients = createClients(createTransport({ baseUrl: "https://orrery.test", fetch: streamingFetch(streams) }));
  // The page's dwell clock never fires, and its window reports no input, so no seen write is made.
  const seenClock: SeenClock = { now: () => now, setTimeout: () => null, clearTimeout: () => {} };
  const seenWindow: SeenWindow = {
    document: {
      visibilityState: "visible",
      hasFocus: () => true,
      addEventListener: () => {},
      removeEventListener: () => {},
    },
    addEventListener: () => {},
    removeEventListener: () => {},
  };
  const teardown = teardownOnce(signal, async () => {
    await act(() => {
      render(null, container);
    });
    for (const stream of streams) {
      if (stream.controller !== null) {
        stream.controller.close();
        stream.controller = null;
      }
    }
    container.remove();
    await removeTestDom(window);
  });
  try {
    await act(() => {
      render(
        <App
          rows={setup.rows}
          epics={setup.epics}
          address={setup.address}
          now={now}
          clients={clients}
          seenClock={seenClock}
          seenWindow={seenWindow}
        />,
        container,
      );
    });
    await check(container, streams);
  } finally {
    await teardown();
  }
}

// untilDrawn waits until check holds, one turn of the event loop at a time, so the wait arms no timer or clock.
function untilDrawn(signal: AbortSignal, check: () => boolean, what: string): Promise<void> {
  return until(signal, check, what, { step: () => act(turn) });
}

// feedOpen sends the running state to the stream the App holds open last, once one is open.
async function feedOpen(signal: AbortSignal, streams: Stream[]): Promise<void> {
  await untilDrawn(signal, () => streams.some((stream) => stream.controller !== null), "the session's stream");
  const open = streams.filter((stream) => stream.controller !== null).at(-1);
  assert.ok(open !== undefined, "a stream is open");
  emit(open, runningState());
}

test("WorkLink: at the desk no action bar stands beside the chat, the work link is in the title, and the activity lines sit above the composer", (t) =>
  withStreamedApp(t.signal, { width: deskWidth, rows: [sessionRow()], epics: viewOf([makeEpic("rail")]) }, async (container, streams) => {
    await feedOpen(t.signal, streams);
    await untilDrawn(t.signal, () => container.querySelector('[aria-label="running now"]') !== null, "the activity lines");

    assertNone(container.querySelector(".rail.end"), "no rail stands beside the chat");
    const beside = all(container, '[aria-label="what this conversation steers"]').filter((group) => group.closest(".list") === null);
    assert.deepEqual(beside, [], "nothing labelled as what the conversation steers stands beside the chat");
    assert.ok(container.querySelector(".title-row .wlink") !== null, "the work link is in the title row");
    const group = one(container, '[aria-label="running now"]');
    const composer = one(container, '[aria-label="reader"] .send > .reply:not([hidden])');
    assertSame(group.nextElementSibling, composer, "the activity lines sit immediately above the composer");
  }));

test("WorkLink: under 760px no tile strip sits under the band, while the work link and the activity lines are drawn", (t) =>
  withStreamedApp(t.signal, { width: phoneWidth, rows: [sessionRow()], epics: viewOf([makeEpic("rail")]), address: sessionAddress }, async (container, streams) => {
    await feedOpen(t.signal, streams);
    await untilDrawn(t.signal, () => container.querySelector('[aria-label="running now"]') !== null, "the activity lines");

    assertNone(container.querySelector(".tilestrip"), "no tile strip is drawn under the band");
    assert.ok(container.querySelector(".title-row .wlink") !== null, "the work link is in the title row");
    assert.equal(all(container, '[aria-label="running now"] .activity-line').length, 2, "both running tasks are lines");
  }));
