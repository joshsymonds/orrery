import assert from "node:assert/strict";
import { test, type TestContext } from "node:test";

import { create, fromJson, toJson } from "@bufbuild/protobuf";
import { render } from "preact";
import { act } from "preact/test-utils";

import { ProjectTreeApp } from "./testprojecttree";
import { createClients, createTransport } from "./client";
import {
  type Design,
  DesignSchema,
  DesignsGetRequestSchema,
  DesignsGetResponseSchema,
  type DesignsGetResponse,
} from "./gen/orrery/v1/designs_pb";
import type { Row } from "./rows";
import type { SeenClock } from "./seen";
import { installTestDom, removeTestDom, teardownOnce } from "./testdom";
import { turn, until } from "./testwait";

// Each test's name carries the words InboxTree DesignReads: the tree reads the record of each design that is not finished,
// once, and again when its conversation's row changes, and draws its running steps and open questions from it (round 8,
// section 4). App is mounted at the desk's width over a fake transport that answers Designs.Get and holds each conversation
// stream open. No clock runs: each wait steps by one turn of the event loop.

const now = 100_000;
const desk = 1600;
const session = "sess-tide";
const getPath = "/orrery.v1.Designs/Get";

// tideRow is the session that works the designs, at rest, with the change given.
function tideRow(changed: number): Row {
  return {
    tool: "",
    id: session,
    kind: "pane",
    key: session,
    label: "tide work",
    archiveId: session,
    project: "/work/tide",
    host: "",
    state: "done",
    summary: "",
    question: "",
    questionHash: "",
    changed,
    seen: changed,
    unseen: false,
    archived: false,
    putOff: false,
    archiveKind: "session",
  };
}

// stillClock is a seen clock whose timers never fire.
const stillClock: SeenClock = { now: () => now * 1000, setTimeout: () => 0, clearTimeout: () => {} };

// designOf is a design of the session in the state given, which owns nothing.
function designOf(id: string, state: string): Design {
  return create(DesignSchema, { id, title: `the ${id} design`, conversation: session, created: BigInt(now - 30), state });
}

// researching is a record whose scout runs and which asks two questions.
const researching: DesignsGetResponse = create(DesignsGetResponseSchema, {
  stage: {
    steps: [{ step: "s1", kind: "research", subject: "Who is on shift?", status: "running", created: BigInt(now - 20) }],
    questions: [{ id: 1n, text: "Who hears?" }, { id: 2n, text: "How soon?" }],
  },
});

// withApp mounts App over the rows and designs given, with a fake transport that answers each Designs.Get with record and
// records its id, runs check, and unmounts App however check ends.
async function withApp(
  t: TestContext,
  designs: Design[],
  check: (rig: { container: HTMLElement; gets: string[]; redraw: (row: Row) => Promise<void> }) => Promise<void>,
): Promise<void> {
  const window = installTestDom();
  window.innerWidth = desk;
  const container = document.createElement("div");
  document.body.append(container);
  const gets: string[] = [];
  const fetch = async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
    const request = new Request(input, init);
    const path = new URL(request.url).pathname;
    if (path.endsWith("/WatchConversation")) {
      return new Response(new ReadableStream<Uint8Array>({ start() {} }), {
        status: 200,
        headers: { "content-type": "application/connect+json" },
      });
    }
    if (path === getPath) {
      gets.push(fromJson(DesignsGetRequestSchema, JSON.parse(await request.text())).id);
      return new Response(JSON.stringify(toJson(DesignsGetResponseSchema, researching)), {
        status: 200,
        headers: { "content-type": "application/json" },
      });
    }
    return new Response("{}", { status: 200, headers: { "content-type": "application/json" } });
  };
  const clients = createClients(createTransport({ baseUrl: "https://orrery.test", fetch }));
  const draw = (row: Row) =>
    act(() => {
      render(<ProjectTreeApp rows={[row]} now={now} clients={clients} contracts={[]} designs={designs} seenClock={stillClock} />, container);
    });
  const teardown = teardownOnce(t.signal, async () => {
    await act(() => {
      render(null, container);
    });
    container.remove();
    await removeTestDom(window);
  });
  try {
    await draw(tideRow(300));
    await check({ container, gets, redraw: draw });
  } finally {
    await teardown();
  }
}

test("InboxTree DesignReads the tree reads a design that is not finished once, and draws its step and its questions", (t) =>
  withApp(t, [designOf("tide", "no contracts yet"), designOf("done", "released")], async ({ container, gets }) => {
    const settle = (check: () => boolean, what: string) => until(t.signal, check, what, { step: () => act(turn) });
    await settle(() => container.querySelector('.design-well [data-key="running:s1"]') !== null, "the scout's row is drawn");
    assert.deepEqual(gets, ["tide"], "only the design that is not finished is read, once");
    const block = container.querySelector('.design-tab[data-key="design:tide"]')?.parentElement;
    assert.equal(block?.querySelector(".design-state")?.textContent, "researching · 2 questions for you");
    assert.equal(
      container.querySelector(`[data-key="${session}"]`)?.querySelector(".glyph")?.getAttribute("data-state"),
      "waiting",
      "the conversation's row turns to waiting while the design's questions are open",
    );
  }));

test("InboxTree DesignReads a change of the design's conversation reads it again, once", (t) =>
  withApp(t, [designOf("tide", "no contracts yet")], async ({ container, gets, redraw }) => {
    const settle = (check: () => boolean, what: string) => until(t.signal, check, what, { step: () => act(turn) });
    await settle(() => gets.length === 1, "the design is read");
    await redraw(tideRow(300));
    await settle(() => container.querySelector('[data-key="running:s1"]') !== null, "the step is drawn");
    assert.equal(gets.length, 1, "nothing new reads nothing");
    await redraw(tideRow(301));
    await settle(() => gets.length === 2, "the conversation's change reads the design again");
  }));
