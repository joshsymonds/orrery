import assert from "node:assert/strict";
import { test, type TestContext } from "node:test";

import { create, toJson } from "@bufbuild/protobuf";
import { render } from "preact";
import { act } from "preact/test-utils";

import { emptyBook, listAlerts } from "./alertbook";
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
import { type Alert, AlertSchema } from "./gen/orrery/v1/inbox_pb";
import { iconPath } from "./glyphs";
import type { Row } from "./rows";
import type { SeenClock } from "./seen";
import { mockTimers } from "./testclock";
import { installTestDom, removeTestDom, teardownOnce } from "./testdom";
import { turn, until } from "./testwait";

// Each test's name begins DesignNoticeWeb. App is mounted at the desk's width over a fake server, with the design alerts
// the alert book holds, which its stack and notice centre draw. The timers are mocked, so no clock runs: the seen clock
// never fires, and each wait steps by one turn of the event loop.

const now = 1000;
const desk = 1600;
const session = "sess-tide";
const designsGetPath = "/orrery.v1.Designs/Get";

// Seen is one report the page made that alerts were seen: their ids, and whether they left the stack with it.
interface Seen {
  ids: string[];
  leave: boolean;
}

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

// designAlert is the alert of a design notice under id, keyed by key as the inbox writes it, in the state and with the
// title given, raised at time in unix seconds.
function designAlert(id: string, key: string, state: string, title: string, time = now): Alert {
  return create(AlertSchema, { id, key, state, title, body: `${title} body`, time: BigInt(time) });
}

// FakeServer answers the calls the page makes: the design's record for every Designs.Get. It records each report of seen
// alerts the page makes through onAlertsSeen. Every other call answers an empty object, and the conversation stream stays
// open.
interface FakeServer {
  fetch: (input: RequestInfo | URL, init?: RequestInit) => Promise<Response>;
  seen: Seen[];
}

function fakeServer(): FakeServer {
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
      return json({});
    },
    seen: [],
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
  // alerts is the alert inbox the page holds: the design alerts its stack and notice centre draw.
  alerts?: Alert[];
}

interface Rig {
  container: HTMLElement;
  server: FakeServer;
  // scrolled holds the anchor of each element a scrollIntoView ran on, in the order the calls ran.
  scrolled: string[];
  settle: (check: () => boolean, what: string) => Promise<void>;
}

// withDesk mounts App at the desk's width over the design tide, with the setup's alerts held, runs check, and unmounts App
// however check ends.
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
  const server = fakeServer();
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
          alerts={listAlerts(emptyBook, setup.alerts ?? [])}
          onAlertsSeen={(ids, leave) => {
            server.seen.push({ ids, leave });
          }}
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
      alerts: [
        designAlert("question", "design:tide:question:Q1", "waiting", "Tide alerts asks you a question"),
        designAlert("step", "design:tide:step:s1", "done", "Tide alerts finished its research"),
        designAlert("epic", "design:tide:epic:orrery/tide-epic", "released", "Tide alerts is released"),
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

test("DesignNoticeWeb: the notice centre lists the design alerts under their titles, and opening one opens the design", (t) =>
  withDesk(
    t,
    {
      alerts: [
        designAlert("question", "design:tide:question:Q1", "waiting", "Tide alerts asks you a question", 990),
        designAlert("contract", "design:tide:contract:C1", "done", "Tide alerts has a contract for you", 980),
      ],
    },
    async ({ container, server, settle }) => {
      await press(container.querySelector<HTMLElement>('.inbox-head .end button[aria-label="Notices"]') ?? undefined);
      await settle(() => centreRows(container).length > 0, "the centre lists the alert book");
      assert.deepEqual(
        centreRows(container).map((row) => row.querySelector(".t")?.textContent),
        ["Tide alerts asks you a question", "Tide alerts has a contract for you"],
        "the centre does not draw the design notices' own titles",
      );
      await press(centreRows(container)[0]);
      await settle(() => designPageDrawn(container), "the design's page is drawn");
      await settle(() => server.seen.length === 1, "the seen report");
      assert.deepEqual(server.seen[0], { ids: ["question"], leave: true }, "a centre row reports its own alert seen");
    },
  ));

test("DesignNoticeWeb: Answer on a question's notice reports its alert seen and opens the design at that question", (t) =>
  withDesk(
    t,
    { alerts: [designAlert("question", "design:tide:question:Q1", "waiting", "Tide alerts asks you a question")] },
    async ({ container, server, scrolled, settle }) => {
      const row = stackRowOf(container, "Tide alerts asks you a question body");
      assert.equal(openControl(row)?.textContent, "Answer", "a question's notice does not offer Answer");
      await press(openControl(row));
      await settle(() => server.seen.length === 1, "the seen report");
      assert.deepEqual(server.seen[0], { ids: ["question"], leave: true }, "the report names the question's alert");
      await settle(() => designPageDrawn(container), "the design's page is drawn");
      await settle(() => recordDrawn(container), "the design's record is drawn");
      assert.ok(scrolled.includes("Q1"), "the page does not scroll to the question's thread");
    },
  ));

test("DesignNoticeWeb: Read on a contract's notice reports its alert seen and opens the design at that contract's row", (t) =>
  withDesk(
    t,
    { alerts: [designAlert("contract", "design:tide:contract:C1", "waiting", "Tide alerts has a contract for you")] },
    async ({ container, server, scrolled, settle }) => {
      const row = stackRowOf(container, "Tide alerts has a contract for you body");
      assert.equal(openControl(row)?.textContent, "Read", "a contract's notice does not offer Read");
      await press(openControl(row));
      await settle(() => server.seen.length === 1, "the seen report");
      assert.deepEqual(server.seen[0], { ids: ["contract"], leave: true }, "the report names the contract's alert");
      await settle(() => designPageDrawn(container), "the design's page is drawn");
      await settle(() => recordDrawn(container), "the design's record is drawn");
      assert.ok(scrolled.includes("C1"), "the page does not scroll to the contract's row");
    },
  ));

test("DesignNoticeWeb: Open on a step's notice reports its alert seen and opens the design at that step's row", (t) =>
  withDesk(
    t,
    { alerts: [designAlert("step", "design:tide:step:s1", "done", "Tide alerts finished its research")] },
    async ({ container, server, scrolled, settle }) => {
      const row = stackRowOf(container, "Tide alerts finished its research body");
      assert.equal(openControl(row)?.textContent, "Open", "a step's notice does not offer Open");
      await press(openControl(row));
      await settle(() => server.seen.length === 1, "the seen report");
      assert.deepEqual(server.seen[0], { ids: ["step"], leave: true }, "the report names the step's alert");
      await settle(() => designPageDrawn(container), "the design's page is drawn");
      await settle(() => recordDrawn(container), "the design's record is drawn");
      assert.ok(scrolled.includes("s1"), "the page does not scroll to the step's row");
    },
  ));

test("DesignNoticeWeb: two notices about different parts of one design are two notices, and Dismiss takes off only its own", (t) =>
  withDesk(
    t,
    {
      alerts: [
        designAlert("question", "design:tide:question:Q1", "waiting", "Tide alerts asks you a question"),
        designAlert("step", "design:tide:step:s1", "done", "Tide alerts finished its research"),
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
      await settle(() => server.seen.length === 1, "the seen report");
      assert.deepEqual(server.seen[0], { ids: ["question"], leave: true }, "Dismiss reports only the dismissed alert");
    },
  ));

test("DesignNoticeWeb: Open on an epic's notice reports its alert seen and opens the design's page", (t) =>
  withDesk(
    t,
    { alerts: [designAlert("epic", "design:tide:epic:orrery/tide-epic", "waiting", "Tide alerts has an epic waiting")] },
    async ({ container, server, settle }) => {
      const row = stackRowOf(container, "Tide alerts has an epic waiting body");
      assert.equal(openControl(row)?.textContent, "Open", "an epic's notice does not offer Open");
      await press(openControl(row));
      await settle(() => server.seen.length === 1, "the seen report");
      assert.deepEqual(server.seen[0], { ids: ["epic"], leave: true }, "the report names the epic's alert");
      await settle(() => designPageDrawn(container), "the design's page is drawn");
    },
  ));
