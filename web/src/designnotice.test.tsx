import assert from "node:assert/strict";
import { test, type TestContext } from "node:test";

import { create, toJson } from "@bufbuild/protobuf";
import { render } from "preact";
import { act } from "preact/test-utils";

import { App } from "./app";
import { createClients, createTransport } from "./client";
import {
  type Design,
  DesignContractSchema,
  DesignQuestionSchema,
  DesignSchema,
  DesignStepSchema,
  type DesignsGetResponse,
  DesignsGetResponseSchema,
} from "./gen/orrery/v1/designs_pb";
import { type InAppNotice, InAppNoticeSchema, NoticeKeySchema } from "./gen/orrery/v1/notice_pb";
import { iconPath } from "./glyphs";
import type { Row } from "./rows";
import type { SeenClock } from "./seen";
import { mockTimers } from "./testclock";
import { installTestDom, removeTestDom, teardownOnce } from "./testdom";
import { turn, until } from "./testwait";

// Each test's name begins DesignNoticeWeb. App is mounted at the desk's width over a fake server, with the design notices
// the notices prop gives it, and the notice log as Notices.List answers it. The timers are mocked, so no clock runs: the
// seen clock never fires, and each wait steps by one turn of the event loop.

const now = 1000;
const desk = 1600;
const session = "sess-tide";
const designsGetPath = "/orrery.v1.Designs/Get";
const noticesListPath = "/orrery.v1.Notices/List";
const noticesSeenPath = "/orrery.v1.Notices/Seen";

// tideRow is the working session sess-tide of /work/tide, which the design works.
const tideRow: Row = {
  tool: "",
  id: session,
  kind: "pane",
  key: session,
  label: "tide work",
  archiveId: session,
  project: "/work/tide",
  host: "",
  state: "working",
  summary: "",
  question: "",
  questionHash: "",
  changed: 300,
  seen: 300,
  unseen: false,
  archived: false,
  putOff: false,
  archiveKind: "session",
};

// stillClock is a seen clock whose timers never fire, so an unseen row under the cursor is never marked seen.
const stillClock: SeenClock = {
  now: () => now * 1000,
  setTimeout: () => 0,
  clearTimeout: () => {},
};

// tide is the invented design the session works. It has one contract, C1. Its record has one research step, s1, and one
// open question, Q1.
const tide: Design = create(DesignSchema, {
  id: "tide",
  title: "Tide alerts",
  conversation: session,
  created: 10n,
  state: "Asking",
  contracts: [create(DesignContractSchema, { id: "C1", title: "Drafts", state: "proposed" })],
});

// tideRecord is the design's record: its research step s1, done, and its question Q1, open.
function tideRecord(): DesignsGetResponse {
  return create(DesignsGetResponseSchema, {
    design: tide,
    stage: {
      steps: [
        create(DesignStepSchema, { step: "s1", kind: "research", subject: "the drafts", status: "done", created: 1n }),
      ],
      questions: [
        create(DesignQuestionSchema, {
          id: 1n,
          text: "Bump the embedded tz database?",
          options: ["Keep the pin", "Allow the bump"],
          recommendation: "Keep the pin",
          asked: 3n,
        }),
      ],
    },
  });
}

// DesignKey is the key of a design notice: the design, and exactly one of its parts.
interface DesignKey {
  design: string;
  designEpic?: string;
  designContract?: string;
  designQuestion?: string;
  designStep?: string;
}

// noticeOf is a design notice under key, in the state and with the title given.
function noticeOf(key: DesignKey, state: string, title: string): InAppNotice {
  return create(InAppNoticeSchema, { key: create(NoticeKeySchema, key), state, title, body: `${title} body` });
}

// listedOf is a row of the notice log under key, in the state and with the title given, timed at time in unix seconds.
function listedOf(key: DesignKey, state: string, title: string, time: number): object {
  return { key, state, title, body: `${title} body`, time: String(time), read: false };
}

// FakeServer answers the calls the page makes: the design's record for every Designs.Get, the log for each Notices.List,
// and it records each Notices.Seen's key as the JSON body named it. Every other call answers an empty object, and the
// conversation stream stays open.
interface FakeServer {
  fetch: (input: RequestInfo | URL, init?: RequestInit) => Promise<Response>;
  seen: Record<string, string>[];
  lists: number;
}

function fakeServer(listed: object[]): FakeServer {
  const server: FakeServer = {
    fetch: async (input, init) => {
      const request = new Request(input, init);
      const path = new URL(request.url).pathname;
      if (path.endsWith("/WatchConversation")) {
        return new Response(new ReadableStream<Uint8Array>({ start() {} }), {
          status: 200,
          headers: { "content-type": "application/connect+json" },
        });
      }
      if (path === designsGetPath) {
        return json(toJson(DesignsGetResponseSchema, tideRecord()));
      }
      if (path === noticesListPath) {
        server.lists++;
        return json({ notices: listed });
      }
      if (path === noticesSeenPath) {
        const body = (await request.json()) as { key?: Record<string, string> };
        server.seen.push(body.key ?? {});
        return json({});
      }
      return json({});
    },
    seen: [],
    lists: 0,
  };
  return server;
}

function json(body: unknown): Response {
  return new Response(JSON.stringify(body), { status: 200, headers: { "content-type": "application/json" } });
}

// anchorOf names an element the page scrolled into view: its contract's or step's row by its data, else its id.
function anchorOf(element: { id: string; dataset: Record<string, string | undefined> }): string {
  return element.dataset.contract ?? element.dataset.step ?? element.id;
}

interface Setup {
  notices?: InAppNotice[];
  listed?: object[];
}

interface Rig {
  container: HTMLElement;
  server: FakeServer;
  // scrolled holds the anchor of each element a scrollIntoView ran on, in the order the calls ran.
  scrolled: string[];
  settle: (check: () => boolean, what: string) => Promise<void>;
}

// withDesk mounts App at the desk's width over the design tide, with the setup's notices shown and its log listed, runs
// check, and unmounts App however check ends.
async function withDesk(t: TestContext, setup: Setup, check: (rig: Rig) => Promise<void>): Promise<void> {
  mockTimers(t, ["setTimeout"]);
  const window = installTestDom();
  window.innerWidth = desk;
  const scrolled: string[] = [];
  window.HTMLElement.prototype.scrollIntoView = function scrollIntoView(
    this: { id: string; dataset: Record<string, string | undefined> },
  ) {
    scrolled.push(anchorOf(this));
  };
  const container = document.createElement("div");
  document.body.append(container);
  const server = fakeServer(setup.listed ?? []);
  const clients = createClients(createTransport({ baseUrl: "https://orrery.test", fetch: server.fetch }));
  const teardown = teardownOnce(t.signal, async () => {
    await act(() => {
      render(null, container);
    });
    container.remove();
    await removeTestDom(window);
  });
  try {
    await act(() => {
      render(
        <App
          rows={[tideRow]}
          now={now}
          clients={clients}
          designs={[tide]}
          notices={setup.notices ?? []}
          seenClock={stillClock}
        />,
        container,
      );
    });
    await check({
      container,
      server,
      scrolled,
      settle: (done, what) => until(t.signal, done, what, { step: () => act(turn) }),
    });
  } finally {
    await teardown();
  }
}

// stackRowOf is the stack's row whose body is body, which the fixtures give each notice as "<title> body".
function stackRowOf(container: HTMLElement, body: string): HTMLElement | undefined {
  return [...container.querySelectorAll<HTMLElement>(".notices > .notice")].find(
    (element) => element.querySelector(".b")?.textContent === body,
  );
}

// centreRows are the rows the notice centre draws, in order.
function centreRows(container: HTMLElement): HTMLElement[] {
  return [...container.querySelectorAll<HTMLElement>("section.ncentre button.notice")];
}

// press clicks an element, and lets Preact draw what the click changed.
async function press(element: HTMLElement | undefined): Promise<void> {
  assert.ok(element !== undefined, "the element to press is drawn");
  await act(() => {
    element.dispatchEvent(new Event("click", { bubbles: true }));
  });
}

// openControl is the row's primary control, the one that is not quiet, when the row draws one.
function openControl(row: HTMLElement | undefined): HTMLElement | undefined {
  return row?.querySelector<HTMLElement>(".acts > button:not(.quiet)") ?? undefined;
}

// recordDrawn reports whether the design's page draws its record, which it does once Designs.Get answers: the stage strip
// is drawn only then. The page scrolls to an anchor in the commit that draws the record, so after it the scroll has run.
function recordDrawn(container: HTMLElement): boolean {
  return container.querySelector('nav[aria-label="where this design is"]') !== null;
}

// designPageDrawn reports whether the design's page is drawn.
function designPageDrawn(container: HTMLElement): boolean {
  return container.querySelector(".design-page") !== null;
}

test("DesignNoticeWeb: each design notice draws its own title, its icon and rail toned by its state, and a released one quiet", (t) =>
  withDesk(
    t,
    {
      notices: [
        noticeOf({ design: "tide", designQuestion: "Q1" }, "waiting", "Tide alerts asks you a question"),
        noticeOf({ design: "tide", designStep: "s1" }, "done", "Tide alerts finished its research"),
        noticeOf({ design: "tide", designEpic: "orrery/tide-epic" }, "released", "Tide alerts is released"),
      ],
    },
    async ({ container, settle }) => {
      const drawn = [
        { title: "Tide alerts asks you a question", tone: "attention" },
        { title: "Tide alerts finished its research", tone: "ok" },
        { title: "Tide alerts is released", tone: null },
      ];
      await settle(() => stackRowOf(container, `${drawn[2].title} body`) !== undefined, "the released notice is in the stack");
      for (const { title, tone } of drawn) {
        const row = stackRowOf(container, `${title} body`);
        assert.ok(row !== undefined, `no stack row draws ${title}`);
        assert.equal(row.querySelector(".t")?.textContent, title, "a design notice does not draw its own title");
        assert.equal(row.getAttribute("data-tone"), tone, `${title} is not toned by its state`);
        assert.equal(
          row.querySelector(":scope > .icon path")?.getAttribute("d"),
          iconPath("design"),
          `${title} does not lead with the design icon`,
        );
      }
    },
  ));

test("DesignNoticeWeb: the notice centre lists the design notices of Notices.List under their titles, and opening one opens the design", (t) =>
  withDesk(
    t,
    {
      listed: [
        listedOf({ design: "tide", designQuestion: "Q1" }, "waiting", "Tide alerts asks you a question", 990),
        listedOf({ design: "tide", designContract: "C1" }, "done", "Tide alerts has a contract for you", 980),
      ],
    },
    async ({ container, server, settle }) => {
      await press(container.querySelector<HTMLElement>('.inbox-head .end button[aria-label="Notices"]') ?? undefined);
      await settle(() => centreRows(container).length > 0, "the centre lists the notice log");
      assert.deepEqual(
        centreRows(container).map((row) => row.querySelector(".t")?.textContent),
        ["Tide alerts asks you a question", "Tide alerts has a contract for you"],
        "the centre does not draw the design notices' own titles",
      );
      await press(centreRows(container)[0]);
      await settle(() => designPageDrawn(container), "the design's page is drawn");
      await settle(() => server.seen.length === 1, "the Seen report");
      assert.deepEqual(server.seen[0], { design: "tide", designQuestion: "Q1" }, "a centre row does not report the design key");
    },
  ));

test("DesignNoticeWeb: Answer on a question's notice reports Seen with the design key and opens the design at that question", (t) =>
  withDesk(
    t,
    { notices: [noticeOf({ design: "tide", designQuestion: "Q1" }, "waiting", "Tide alerts asks you a question")] },
    async ({ container, server, scrolled, settle }) => {
      const row = stackRowOf(container, "Tide alerts asks you a question body");
      assert.equal(openControl(row)?.textContent, "Answer", "a question's notice does not offer Answer");
      await press(openControl(row));
      await settle(() => server.seen.length === 1, "the Seen report");
      assert.deepEqual(server.seen[0], { design: "tide", designQuestion: "Q1" }, "Seen does not carry the full design key");
      await settle(() => designPageDrawn(container), "the design's page is drawn");
      await settle(() => recordDrawn(container), "the design's record is drawn");
      assert.ok(scrolled.includes("Q1"), "the page does not scroll to the question's thread");
    },
  ));

test("DesignNoticeWeb: Read on a contract's notice reports Seen and opens the design at that contract's row", (t) =>
  withDesk(
    t,
    { notices: [noticeOf({ design: "tide", designContract: "C1" }, "waiting", "Tide alerts has a contract for you")] },
    async ({ container, server, scrolled, settle }) => {
      const row = stackRowOf(container, "Tide alerts has a contract for you body");
      assert.equal(openControl(row)?.textContent, "Read", "a contract's notice does not offer Read");
      await press(openControl(row));
      await settle(() => server.seen.length === 1, "the Seen report");
      assert.deepEqual(server.seen[0], { design: "tide", designContract: "C1" }, "Seen does not carry the full design key");
      await settle(() => designPageDrawn(container), "the design's page is drawn");
      await settle(() => recordDrawn(container), "the design's record is drawn");
      assert.ok(scrolled.includes("C1"), "the page does not scroll to the contract's row");
    },
  ));

test("DesignNoticeWeb: Open on a step's notice reports Seen and opens the design at that step's row", (t) =>
  withDesk(
    t,
    { notices: [noticeOf({ design: "tide", designStep: "s1" }, "done", "Tide alerts finished its research")] },
    async ({ container, server, scrolled, settle }) => {
      const row = stackRowOf(container, "Tide alerts finished its research body");
      assert.equal(openControl(row)?.textContent, "Open", "a step's notice does not offer Open");
      await press(openControl(row));
      await settle(() => server.seen.length === 1, "the Seen report");
      assert.deepEqual(server.seen[0], { design: "tide", designStep: "s1" }, "Seen does not carry the full design key");
      await settle(() => designPageDrawn(container), "the design's page is drawn");
      await settle(() => recordDrawn(container), "the design's record is drawn");
      assert.ok(scrolled.includes("s1"), "the page does not scroll to the step's row");
    },
  ));

test("DesignNoticeWeb: two notices about different parts of one design are two notices, and Dismiss takes off only its own", (t) =>
  withDesk(
    t,
    {
      notices: [
        noticeOf({ design: "tide", designQuestion: "Q1" }, "waiting", "Tide alerts asks you a question"),
        noticeOf({ design: "tide", designStep: "s1" }, "done", "Tide alerts finished its research"),
      ],
    },
    async ({ container, server, settle }) => {
      await settle(
        () => stackRowOf(container, "Tide alerts finished its research body") !== undefined,
        "both notices are in the stack",
      );
      const question = stackRowOf(container, "Tide alerts asks you a question body");
      assert.ok(question !== undefined, "the question's notice is not in the stack");
      await act(() => {
        question.querySelector<HTMLElement>(".acts > button.quiet")?.dispatchEvent(new Event("click", { bubbles: true }));
      });
      assert.equal(
        stackRowOf(container, "Tide alerts asks you a question body"),
        undefined,
        "Dismiss left its own notice drawn",
      );
      assert.ok(
        stackRowOf(container, "Tide alerts finished its research body") !== undefined,
        "Dismiss of one design notice took off the other, which is under a different part of the design",
      );
      await settle(() => server.seen.length === 1, "the Seen report");
      assert.deepEqual(server.seen[0], { design: "tide", designQuestion: "Q1" }, "Dismiss does not report the dismissed key");
    },
  ));

test("DesignNoticeWeb: Open on an epic's notice reports Seen with the design key and opens the design's page", (t) =>
  withDesk(
    t,
    { notices: [noticeOf({ design: "tide", designEpic: "orrery/tide-epic" }, "waiting", "Tide alerts has an epic waiting")] },
    async ({ container, server, settle }) => {
      const row = stackRowOf(container, "Tide alerts has an epic waiting body");
      assert.equal(openControl(row)?.textContent, "Open", "an epic's notice does not offer Open");
      await press(openControl(row));
      await settle(() => server.seen.length === 1, "the Seen report");
      assert.deepEqual(
        server.seen[0],
        { design: "tide", designEpic: "orrery/tide-epic" },
        "Seen does not carry the full design key",
      );
      await settle(() => designPageDrawn(container), "the design's page is drawn");
    },
  ));
