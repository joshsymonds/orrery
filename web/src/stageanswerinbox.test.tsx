import assert from "node:assert/strict";
import { test, type TestContext } from "node:test";

import { create, toJson } from "@bufbuild/protobuf";
import { Code } from "@connectrpc/connect";
import { type JSX, render } from "preact";
import { act } from "preact/test-utils";

import { ProjectTreeApp } from "./testprojecttree";
import { epicCallsOf } from "./card";
import { createTransport } from "./client";
import { ContractRecord } from "./contractrecord";
import { noEpics } from "./epics";
import { type EpicEvent, EventRing, epicEventOf } from "./eventring";
import { at, liveEpoch } from "./fixtures/clock";
import {
  ContractDecisionSchema,
  ContractSchema,
  ContractsGetResponseSchema,
  type ContractsGetResponse,
  ContractVersionSchema,
} from "./gen/orrery/v1/contracts_pb";
import {
  type Design,
  type DesignQuestion,
  DesignQuestionSchema,
  DesignSchema,
  DesignsGetResponseSchema,
  type DesignsGetResponse,
  RecordMakerSchema,
} from "./gen/orrery/v1/designs_pb";
import {
  EpicContractSchema,
  EpicQuestionSchema,
  EpicSchema,
  type EpicsGetResponse,
  EpicsGetResponseSchema,
} from "./gen/orrery/v1/epics_pb";
import { FakeInbox } from "./fakeinbox";
import type { Row } from "./rows";
import type { SeenClock } from "./seen";
import { installTestDom, removeTestDom, teardownOnce } from "./testdom";
import { turn, until } from "./testwait";

// Each test's name begins InboxSendWeb: or ReceiptResolvesAnswerWeb:. The page is drawn over a fake server that answers
// the Designs, Contracts and Epics reads from the record it keeps, and a fake inbox that takes the page's answers as
// Inbox.Send messages. Each read answers the record as the answers the inbox carried have left it. A test that draws the
// fake inbox in manual mode decides each answer's receipt itself. The checks read the DOM and the inbox's messages only:
// no clock runs, and each wait steps by one turn of the event loop.

const now = 1000;
const desk = 1600;
const session = "sess-tide";
const ringEpic = "orrery-1a2b3c4/planner-runner";
const contractId = "harbour/ferry-notices";
const flushTurns = 10;
// The old calls the page's four kinds of answer and words were made by before they went through Inbox.Send.
const epicAnswerPath = "/orrery.v1.Epics/Answer";
const designAnswerPath = "/orrery.v1.Designs/Answer";
const designSayPath = "/orrery.v1.Designs/Say";
const contractAnswerPath = "/orrery.v1.Contracts/Answer";
const oldPaths = [epicAnswerPath, designAnswerPath, designSayPath, contractAnswerPath];

// tideRow is the working session sess-tide, which the design tide works.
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

// ringNow is the ring's clock, in unix seconds, at the epoch the fixtures name.
const ringNow = Date.parse(liveEpoch) / 1000;

// makerOf is who made a record of the kind given.
function makerOf(kind: string) {
  return create(RecordMakerSchema, { kind });
}

// tideOf is the invented design tide, which has no contract of its own.
function tideOf(): Design {
  return create(DesignSchema, { id: "tide", title: "Tide alerts", conversation: session, created: 10n, state: "Asking" });
}

// questionOf is the design's question Q1, open, or settled with the recommendation accepted by the owner.
function questionOf(settled: boolean): DesignQuestion {
  return create(DesignQuestionSchema, {
    id: 1n,
    text: "Bump the embedded tz database?",
    options: ["Keep the pin", "Allow the bump"],
    recommendation: "Keep the pin",
    asked: 3n,
    ...(settled ? { answer: "Keep the pin", answered: 4n, accepted: true, maker: makerOf("owner") } : {}),
  });
}

// designRecord is the design's record with its question Q1, open or settled.
function designRecord(settled: boolean): DesignsGetResponse {
  return create(DesignsGetResponseSchema, { design: tideOf(), stage: { questions: [questionOf(settled)] } });
}

// every and first are the two options of the invented contract's decision D1; first is its recommendation.
const every = "Every sailing";
const first = "Only the first sailing of the day";

// contractRecord is the invented contract, proposed, with its decision D1 open, or answered with every sailing.
function contractRecord(settled: boolean): ContractsGetResponse {
  const decision = create(ContractDecisionSchema, {
    id: "D1",
    question: "Which sailings does the pier office get a notice for?",
    reason: "The pier office staffs one desk, and a notice for every sailing would bury it.",
    row: "F1",
    options: [every, first],
    recommendation: first,
    answer: settled ? every : "",
  });
  return create(ContractsGetResponseSchema, {
    contract: create(ContractSchema, {
      id: contractId,
      repository: "harbour",
      title: "Send the ferry notices",
      care: "limited",
      state: "proposed",
      version: 1n,
      openDecisions: settled ? 0n : 1n,
      conversation: session,
      created: at("@14:15"),
      changed: at("@14:15"),
    }),
    versions: [
      create(ContractVersionSchema, {
        version: 1n,
        contract: create(EpicContractSchema, { title: "Send the ferry notices", intent: "Tell the pier office when a sailing changes." }),
        requirements: [],
        decisions: [decision],
        time: at("@14:15"),
        writer: session,
      }),
    ],
  });
}

// threeChoices are the choices of the epic's open question: the recommended one is composite, the first.
const threeChoices = [
  { id: "composite", does: "Add a composite index on keeper and shift." },
  { id: "partial", does: "Add a partial index on open shifts only." },
  { id: "none", does: "Leave the table as it is." },
];

// epicReading reads the epic as a live orreryd epic, which holds its question Q1 open, or no question once it is answered.
function epicReading(open: boolean): EpicsGetResponse {
  return create(EpicsGetResponseSchema, {
    epic: create(EpicSchema, {
      id: ringEpic,
      slug: "planner-runner",
      repository: "orrery-1a2b3c4",
      outcome: "accepted",
      live: true,
      source: "orreryd",
    }),
    questions: open
      ? [
          create(EpicQuestionSchema, {
            id: "Q1",
            text: "Which index should it add?",
            choices: threeChoices,
            recommendation: { choice: "composite", why: "open shifts are the only rows the backfill scans", confidence: "high" },
            offersOther: true,
          }),
        ]
      : [],
  });
}

// eventOf reads the epic's event a block is, which the tests give only blocks epicEventOf reads.
function eventOf(text: string): EpicEvent {
  const event = epicEventOf(text);
  if (event === null) {
    throw new Error(`${text} is read as an epic's event`);
  }
  return event;
}

// questionEvent is the epic's event that asks Q1, as the ring draws it.
const questionEvent = eventOf(
  `<orrery-event kind="question" id="epic:${ringEpic}:Q1">\nEpic ${ringEpic} asks a question.\nQ1 which-store: which store?\n</orrery-event>`,
);

// json is a response of the value given, as JSON.
function json(value: unknown): Response {
  return new Response(JSON.stringify(value), { status: 200, headers: { "content-type": "application/json" } });
}

// Stage is the page's calls over one fake server, and the fake inbox the page's answers go to. It counts the reads of each
// record. An answer the inbox carries settles its question, decision or epic question, so the next read draws it so.
class Stage {
  readonly inbox: FakeInbox;
  readonly clients: ReturnType<FakeInbox["clients"]>;
  readonly reads = { design: 0, contract: 0, epic: 0 };
  // paths is the path of every call the page's fetch receives, in order.
  readonly paths: string[] = [];
  private designSettled = false;
  private contractSettled = false;
  private epicSettled = false;

  constructor(manual: boolean) {
    this.inbox = new FakeInbox(
      {
        designs: {
          answer: () => {
            this.designSettled = true;
            return {};
          },
          say: () => ({}),
        },
        contracts: {
          answer: () => {
            this.contractSettled = true;
            return {};
          },
        },
        epics: {
          answer: () => {
            this.epicSettled = true;
            return {};
          },
        },
      },
      { manual },
    );
    this.clients = this.inbox.clients(createTransport({ baseUrl: "https://orrery.test", fetch: this.fetch }));
  }

  // fetch answers the reads the page makes, and holds each conversation stream open with no message.
  private readonly fetch = async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
    const path = new URL(new Request(input, init).url).pathname;
    this.paths.push(path);
    if (path.endsWith("/WatchConversation")) {
      return new Response(new ReadableStream<Uint8Array>({ start() {} }), {
        status: 200,
        headers: { "content-type": "application/connect+json" },
      });
    }
    if (path === "/orrery.v1.Designs/Get") {
      this.reads.design += 1;
      return json(toJson(DesignsGetResponseSchema, designRecord(this.designSettled)));
    }
    if (path === "/orrery.v1.Contracts/Get") {
      this.reads.contract += 1;
      return json(toJson(ContractsGetResponseSchema, contractRecord(this.contractSettled)));
    }
    if (path === "/orrery.v1.Epics/Get") {
      this.reads.epic += 1;
      return json(toJson(EpicsGetResponseSchema, epicReading(!this.epicSettled)));
    }
    return json({});
  };
}

// settle waits until check holds, each round running inside act, so the renders the page's calls cause are applied.
function settle(t: TestContext, check: () => boolean, what: string): Promise<void> {
  return until(t.signal, check, what, { step: () => act(turn) });
}

// flush lets the page's calls and renders run for a few turns, for a check that nothing happens.
async function flush(): Promise<void> {
  for (let round = 0; round < flushTurns; round += 1) {
    await act(turn);
  }
}

// press clicks an element inside act, so the renders the click makes are applied.
async function press(element: HTMLElement): Promise<void> {
  await act(() => {
    element.click();
  });
}

// typeInto sets a box's words as the owner types them, and lets Preact draw what the input changed.
async function typeInto(box: HTMLInputElement, words: string): Promise<void> {
  await act(() => {
    box.value = words;
    box.dispatchEvent(new Event("input"));
  });
}

// required is the element that matches selector under root, which must be drawn.
function required(root: ParentNode, selector: string): HTMLElement {
  const found = root.querySelector<HTMLElement>(selector);
  if (found === null) {
    throw new Error(`no element matches ${selector}`);
  }
  return found;
}

// buttonNamed is the button under root whose text is label, which must be drawn.
function buttonNamed(root: ParentNode, label: string): HTMLElement {
  const found = [...root.querySelectorAll<HTMLElement>("button")].find((button) => button.textContent === label);
  if (found === undefined) {
    throw new Error(`no button reads ${label}`);
  }
  return found;
}

// acceptQ1 is the Accept press of the open question Q1, which must be drawn.
function acceptQ1(container: HTMLElement): HTMLElement {
  return buttonNamed(required(container, 'section[aria-label="question Q1"]'), "Accept: Keep the pin");
}

// answerBox is Q1's one-line box, which must be drawn.
function answerBox(container: HTMLElement): HTMLInputElement {
  return required(container, 'section[aria-label="question Q1"] input[aria-label="answer"]') as HTMLInputElement;
}

// sendQ1 is the Send press of Q1's box, which must be drawn.
function sendQ1(container: HTMLElement): HTMLElement {
  return required(container, 'section[aria-label="question Q1"] button[aria-label="Send"]');
}

// withPage draws element into a fresh container, runs check on the container, and removes the page however check ends.
async function withPage(
  t: TestContext,
  element: JSX.Element,
  check: (container: HTMLElement) => Promise<void>,
): Promise<void> {
  const window = installTestDom();
  window.innerWidth = desk;
  const container = document.createElement("div");
  document.body.append(container);
  const teardown = teardownOnce(t.signal, async () => {
    await act(() => {
      render(null, container);
    });
    container.remove();
    await removeTestDom(window);
  });
  try {
    await act(() => {
      render(element, container);
    });
    await check(container);
  } finally {
    await teardown();
  }
}

// withDesk draws the App over the design tide, holds its page, and runs check once the open question Q1 is drawn.
function withDesk(t: TestContext, stage: Stage, check: (container: HTMLElement) => Promise<void>): Promise<void> {
  const app = (
    <ProjectTreeApp rows={[tideRow]} now={now} clients={stage.clients} contracts={[]} designs={[tideOf()]} seenClock={stillClock} />
  );
  return withPage(t, app, async (container) => {
    await press(required(container, '.list .design-tab[data-key="design:tide"]'));
    await settle(t, () => thread(container) !== null, "the open question Q1 is drawn");
    await check(container);
  });
}

// thread is the question Q1's thread, drawn open or settled, or null when it is not drawn.
function thread(container: HTMLElement): HTMLElement | null {
  return container.querySelector<HTMLElement>('section[aria-label="question Q1"]');
}

// withContract draws the contract's record, and runs check once its decision D1 is drawn.
function withContract(t: TestContext, stage: Stage, check: (container: HTMLElement) => Promise<void>): Promise<void> {
  const record = (
    <ContractRecord
      id={contractId}
      clients={stage.clients}
      writer={(session) => `writer ${session}`}
      hasEpic={false}
      live
    />
  );
  return withPage(t, record, async (container) => {
    await settle(t, () => decision(container) !== null, "the decision D1 is drawn");
    await check(container);
  });
}

// acceptDecision is the accept press of the decision D1's thread, which must be drawn.
function acceptDecision(container: HTMLElement): HTMLElement {
  return required(required(container, 'section[aria-label="decision D1"]'), "button.accept");
}

// decision is the decision D1's thread, drawn open or settled, or null when it is not drawn.
function decision(container: HTMLElement): HTMLElement | null {
  return container.querySelector<HTMLElement>('section[aria-label="decision D1"]');
}

// withRing draws the epic's question as the ring draws it, its Ask answering through the page's epic calls, and runs check
// once the Ask is drawn.
function withRing(t: TestContext, stage: Stage, check: (container: HTMLElement) => Promise<void>): Promise<void> {
  const calls = epicCallsOf(stage.clients, () => {}, () => {}, ringNow, noEpics);
  return withPage(t, <EventRing event={questionEvent} calls={calls} />, async (container) => {
    await settle(t, () => container.querySelector(".ask") !== null, "the epic's open question Ask is drawn");
    await check(container);
  });
}

// alertIn is the text of the refusal under root, or "" when none is drawn.
function alertIn(root: ParentNode): string {
  return root.querySelector('[role="alert"]')?.textContent.trim() ?? "";
}

// idOf is the id of the newest message the inbox took.
function idOf(stage: Stage): string {
  const message = stage.inbox.messages.at(-1);
  if (message === undefined) {
    throw new Error("the inbox took no message");
  }
  return message.id;
}

test("InboxSendWeb: an epic's answer, a design's answer, a design's words and a contract's answer each go through Inbox.Send under an id, with a rising device_seq", async (t) => {
  const stage = new Stage(false);
  await withRing(t, stage, async (container) => {
    await press(required(container, ".ask .btn.primary"));
    await settle(t, () => stage.reads.epic === 2, "the epic is read again once the answer lands");
  });
  await withDesk(t, stage, async (container) => {
    await typeInto(answerBox(container), "Allow the bump.");
    await press(sendQ1(container));
    await settle(t, () => stage.inbox.messages.length === 2 && stage.reads.design === 2, "the words are said and the design is read again");
    await press(acceptQ1(container));
    await settle(t, () => stage.inbox.messages.length === 3 && stage.reads.design === 3, "the accept is sent and the design read again");
  });
  await withContract(t, stage, async (container) => {
    await press(acceptDecision(container));
    await settle(t, () => stage.inbox.messages.length === 4 && stage.reads.contract === 2, "the contract's answer is sent and read again");
  });
  const sent = stage.inbox.messages;
  assert.deepEqual(
    sent.map((message) => message.body.case),
    ["epicAnswer", "designSay", "designAnswer", "contractAnswer"],
    "the four kinds did not each go through Inbox.Send, in order",
  );
  assert.ok(sent.every((message) => message.id !== ""), "a message was sent without an id");
  assert.ok(
    sent.every((message, index) => index === 0 || message.deviceSeq > sent[index - 1].deviceSeq),
    "the device_seq does not rise from one message to the next",
  );
  assert.deepEqual(
    stage.paths.filter((path) => oldPaths.includes(path)),
    [],
    "no old call is made",
  );
});

test("ReceiptResolvesAnswerWeb: an epic's answer resolves nothing on the sent answer, and the Ask stays open until the receipt", (t) => {
  const stage = new Stage(true);
  return withRing(t, stage, async (container) => {
    await press(required(container, ".ask .btn.primary"));
    await settle(t, () => stage.inbox.messages.length === 1, "the answer is sent");
    await flush();
    assert.equal(stage.reads.epic, 1, "the sent answer read the epic again");
    assert.ok(container.querySelector(".ask") !== null, "the sent answer settled the question");
    assert.equal(alertIn(container), "", "the sent answer drew a refusal");
    assert.deepEqual(stage.paths.filter((path) => path === epicAnswerPath), [], "no old call is made");
  });
});

test("ReceiptResolvesAnswerWeb: an epic's answer on the delivered receipt reads the epic once more, and the question draws settled", (t) => {
  const stage = new Stage(true);
  return withRing(t, stage, async (container) => {
    await press(required(container, ".ask .btn.primary"));
    await settle(t, () => stage.inbox.messages.length === 1, "the answer is sent");
    stage.inbox.deliver(idOf(stage));
    await settle(t, () => container.querySelector(".settled") !== null, "the reread settles the question");
    assert.equal(stage.reads.epic, 2, "the delivered answer did not read the epic once more");
    assert.deepEqual(stage.paths.filter((path) => path === epicAnswerPath), [], "no old call is made");
  });
});

test("ReceiptResolvesAnswerWeb: an epic's answer on the failed receipt draws the refusal the Ask draws today, and the epic is not read again", (t) => {
  const stage = new Stage(true);
  return withRing(t, stage, async (container) => {
    await press(required(container, ".ask .btn.primary"));
    await settle(t, () => stage.inbox.messages.length === 1, "the answer is sent");
    stage.inbox.fail(idOf(stage), Code.FailedPrecondition, "the question is closed");
    await settle(t, () => alertIn(container) !== "", "the refusal is drawn");
    assert.equal(alertIn(container), "no answer was sent", "the Ask does not draw the refusal the page draws today");
    assert.equal(stage.reads.epic, 1, "a failed answer read the epic");
    assert.deepEqual(stage.paths.filter((path) => path === epicAnswerPath), [], "no old call is made");
  });
});

test("ReceiptResolvesAnswerWeb: a design's answer resolves nothing on the sent answer, and Q1 stays open until the receipt", (t) => {
  const stage = new Stage(true);
  return withDesk(t, stage, async (container) => {
    await press(acceptQ1(container));
    await settle(t, () => stage.inbox.messages.length === 1, "the accept is sent");
    await flush();
    assert.equal(stage.reads.design, 1, "the sent answer read the design again");
    assert.ok(thread(container)?.classList.contains("qthread"), "the sent answer settled Q1");
    assert.deepEqual(stage.paths.filter((path) => path === designAnswerPath), [], "no old call is made");
  });
});

test("ReceiptResolvesAnswerWeb: a design's answer on the delivered receipt reads the design again, and Q1 draws settled", (t) => {
  const stage = new Stage(true);
  return withDesk(t, stage, async (container) => {
    await press(acceptQ1(container));
    await settle(t, () => stage.inbox.messages.length === 1, "the accept is sent");
    stage.inbox.deliver(idOf(stage));
    await settle(t, () => thread(container)?.classList.contains("settled") === true, "Q1 is drawn settled");
    assert.equal(stage.reads.design, 2, "the delivered answer did not read the design again");
    assert.deepEqual(stage.paths.filter((path) => path === designAnswerPath), [], "no old call is made");
  });
});

test("ReceiptResolvesAnswerWeb: a design's answer on the failed receipt draws the refusal in Q1's thread, and the design is not read again", (t) => {
  const stage = new Stage(true);
  return withDesk(t, stage, async (container) => {
    await press(acceptQ1(container));
    await settle(t, () => stage.inbox.messages.length === 1, "the accept is sent");
    stage.inbox.fail(idOf(stage), Code.FailedPrecondition, "the question is no longer open");
    await settle(t, () => alertIn(required(container, 'section[aria-label="question Q1"]')) !== "", "the refusal is drawn in Q1's thread");
    assert.equal(alertIn(required(container, 'section[aria-label="question Q1"]')), "[failed_precondition] the question is no longer open");
    assert.equal(stage.reads.design, 1, "a failed answer read the design");
    assert.deepEqual(stage.paths.filter((path) => path === designAnswerPath), [], "no old call is made");
  });
});

test("ReceiptResolvesAnswerWeb: a design question's words resolve nothing on the sent words, and the box keeps them until the receipt", (t) => {
  const stage = new Stage(true);
  return withDesk(t, stage, async (container) => {
    await typeInto(answerBox(container), "Allow the bump.");
    await press(sendQ1(container));
    await settle(t, () => stage.inbox.messages.length === 1, "the words are sent");
    await flush();
    assert.equal(stage.reads.design, 1, "the sent words read the design again");
    assert.equal(answerBox(container).value, "Allow the bump.", "the sent words left the box");
    assert.deepEqual(stage.paths.filter((path) => path === designSayPath), [], "no old call is made");
  });
});

test("ReceiptResolvesAnswerWeb: a design question's words on the delivered receipt read the design again, and the box empties", (t) => {
  const stage = new Stage(true);
  return withDesk(t, stage, async (container) => {
    await typeInto(answerBox(container), "Allow the bump.");
    await press(sendQ1(container));
    await settle(t, () => stage.inbox.messages.length === 1, "the words are sent");
    stage.inbox.deliver(idOf(stage));
    await settle(t, () => answerBox(container).value === "", "the delivered words leave the box");
    assert.equal(stage.reads.design, 2, "the delivered words did not read the design again");
    assert.deepEqual(stage.paths.filter((path) => path === designSayPath), [], "no old call is made");
  });
});

test("ReceiptResolvesAnswerWeb: a design question's words on the failed receipt draw the refusal in Q1's thread, and the box keeps the words", (t) => {
  const stage = new Stage(true);
  return withDesk(t, stage, async (container) => {
    await typeInto(answerBox(container), "Allow the bump.");
    await press(sendQ1(container));
    await settle(t, () => stage.inbox.messages.length === 1, "the words are sent");
    stage.inbox.fail(idOf(stage), Code.FailedPrecondition, "the question is no longer open");
    await settle(t, () => alertIn(required(container, 'section[aria-label="question Q1"]')) !== "", "the refusal is drawn");
    assert.equal(alertIn(required(container, 'section[aria-label="question Q1"]')), "[failed_precondition] the question is no longer open");
    assert.equal(answerBox(container).value, "Allow the bump.", "the refused words left the box");
    assert.equal(stage.reads.design, 1, "a failed say read the design");
    assert.deepEqual(stage.paths.filter((path) => path === designSayPath), [], "no old call is made");
  });
});

test("ReceiptResolvesAnswerWeb: a contract's answer resolves nothing on the sent answer, and the decision stays open until the receipt", (t) => {
  const stage = new Stage(true);
  return withContract(t, stage, async (container) => {
    await press(acceptDecision(container));
    await settle(t, () => stage.inbox.messages.length === 1, "the answer is sent");
    await flush();
    assert.equal(stage.reads.contract, 1, "the sent answer read the contract again");
    assert.equal(decision(container)?.classList.contains("settled"), false, "the sent answer settled the decision");
    assert.deepEqual(stage.paths.filter((path) => path === contractAnswerPath), [], "no old call is made");
  });
});

test("ReceiptResolvesAnswerWeb: a contract's answer on the delivered receipt reads the contract again, and the decision draws settled", (t) => {
  const stage = new Stage(true);
  return withContract(t, stage, async (container) => {
    await press(acceptDecision(container));
    await settle(t, () => stage.inbox.messages.length === 1, "the answer is sent");
    stage.inbox.deliver(idOf(stage));
    await settle(t, () => decision(container)?.classList.contains("settled") === true, "the decision is drawn settled");
    assert.equal(stage.reads.contract, 2, "the delivered answer did not read the contract again");
    assert.deepEqual(stage.paths.filter((path) => path === contractAnswerPath), [], "no old call is made");
  });
});

test("ReceiptResolvesAnswerWeb: a contract's answer on the failed receipt draws the refusal in the decision's thread, and the contract is not read again", (t) => {
  const stage = new Stage(true);
  return withContract(t, stage, async (container) => {
    await press(acceptDecision(container));
    await settle(t, () => stage.inbox.messages.length === 1, "the answer is sent");
    stage.inbox.fail(idOf(stage), Code.FailedPrecondition, "the decision is not open");
    await settle(t, () => alertIn(required(container, 'section[aria-label="decision D1"]')) !== "", "the refusal is drawn in the decision's thread");
    assert.equal(alertIn(required(container, 'section[aria-label="decision D1"]')), "Not answered: the decision is not open. Nothing changed.");
    assert.equal(stage.reads.contract, 1, "a failed answer read the contract");
    assert.deepEqual(stage.paths.filter((path) => path === contractAnswerPath), [], "no old call is made");
  });
});
