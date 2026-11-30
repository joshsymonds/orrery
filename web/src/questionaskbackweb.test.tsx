import assert from "node:assert/strict";
import { test, type TestContext } from "node:test";

import { create, fromJson, toJson } from "@bufbuild/protobuf";
import { render } from "preact";
import { act } from "preact/test-utils";

import { App } from "./app";
import { createClients, createTransport } from "./client";
import { at } from "./fixtures/clock";
import {
  type Contract,
  ContractLengthSchema,
  ContractSchema,
  ContractVersionSchema,
  type ContractsGetResponse,
  ContractsGetResponseSchema,
} from "./gen/orrery/v1/contracts_pb";
import {
  type Design,
  type DesignLogLine,
  DesignLogLineSchema,
  type DesignQuestion,
  DesignQuestionSchema,
  DesignSchema,
  type DesignsAnswerRequest,
  DesignsAnswerRequestSchema,
  DesignsGetRequestSchema,
  DesignsGetResponseSchema,
  type DesignsGetResponse,
  type DesignsSayRequest,
  DesignsSayRequestSchema,
  RecordMakerSchema,
} from "./gen/orrery/v1/designs_pb";
import { EpicContractSchema } from "./gen/orrery/v1/epics_pb";
import type { Row } from "./rows";
import type { SeenClock } from "./seen";
import { assertNone, installTestDom, removeTestDom, teardownOnce } from "./testdom";
import { turn, until } from "./testwait";

// Each test's name begins QuestionAskBackWeb. App is mounted at the desk's width over the invented session sess-tide and the
// invented design tide, with a fake server behind its clients that answers the Designs and Contracts calls from a record it
// keeps, and holds each conversation stream open. The checks read the DOM only. The clock is a seen clock whose timers never
// fire, and each wait steps by one turn of the event loop; the times are invented notations.

const now = 1000;
const desk = 1600;
const session = "sess-tide";
const contractId = "tide/alpha";
const getPath = "/orrery.v1.Designs/Get";
const answerPath = "/orrery.v1.Designs/Answer";
const sayPath = "/orrery.v1.Designs/Say";
const contractGetPath = "/orrery.v1.Contracts/Get";

// tideRow is the working session sess-tide, which the design works.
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

// makerOf is who made a record of the kind given.
function makerOf(kind: string) {
  return create(RecordMakerSchema, { kind });
}

// tideOf is the invented design the session works, with a proposed contract for each id given.
function tideOf(...contractIds: string[]): Design {
  return create(DesignSchema, {
    id: "tide",
    title: "Tide alerts",
    conversation: session,
    created: 10n,
    state: "Asking",
    contracts: contractIds.map((id, index) => ({ id, title: id, repository: "tide", state: "proposed", position: BigInt(index + 1) })),
  });
}

// questionOf is the design's question Q3, open, or settled by the owner's accept, and concerning the contract given, if any.
function questionOf(settled: boolean, contract: string): DesignQuestion {
  return create(DesignQuestionSchema, {
    id: 3n,
    contract,
    text: "Keep the harbour lamp on the pinned table?",
    options: ["Keep the pin", "Allow the bump"],
    recommendation: "Keep the pin",
    reason: "Nothing schedules past March.",
    asked: at("@13:50"),
    ...(settled ? { answer: "Keep the pin", answered: at("@14:05"), accepted: true, maker: makerOf("owner") } : {}),
  });
}

// askedLine is the conversation's line that asked Q3, which the thread does not draw as a message.
const askedLine = create(DesignLogLineSchema, {
  seq: 1n,
  time: at("@13:50"),
  maker: makerOf("conversation"),
  session,
  what: "asked",
  ids: ["Q3"],
  words: "",
});

// saidLine is the owner's words in Q3's thread, said in Orrery.
const saidLine = create(DesignLogLineSchema, {
  seq: 2n,
  time: at("@13:52"),
  maker: makerOf("owner"),
  what: "said",
  ids: ["Q3"],
  words: "Which of the two keeps the Lisbon case?",
});

// repliedLine is the Director's reply in Q3's thread, from the session.
const repliedLine = create(DesignLogLineSchema, {
  seq: 3n,
  time: at("@13:54"),
  maker: makerOf("conversation"),
  session,
  what: "said",
  ids: ["Q3"],
  words: "The pinned table keeps it: the bump skips Lisbon's rows.",
});

// ownerSaidLine is the line Designs.Say stores for words the owner says in Q3's thread, from Orrery, at the fake clock's time.
function ownerSaidLine(seq: bigint, words: string): DesignLogLine {
  return create(DesignLogLineSchema, { seq, time: at("@13:58"), maker: makerOf("owner"), what: "said", ids: ["Q3"], words });
}

// contractRecord is the contract tide/alpha as its Contracts.Get serves it: proposed, with no decision of its own.
function contractRecord(): ContractsGetResponse {
  return create(ContractsGetResponseSchema, {
    contract: create(ContractSchema, {
      id: contractId,
      repository: "tide",
      title: "Hold the harbour lamp",
      care: "limited",
      state: "proposed",
      version: 1n,
      conversation: session,
      created: at("@13:20"),
      changed: at("@13:20"),
    }),
    versions: [
      create(ContractVersionSchema, {
        version: 1n,
        contract: create(EpicContractSchema, { intent: "x" }),
        requirements: [],
        decisions: [],
        time: at("@13:20"),
        writer: session,
      }),
    ],
    length: create(ContractLengthSchema, { lines: 1n, warn: 41n, strong: 61n }),
  });
}

// listedContract is the contract tide/alpha as the list holds it: proposed by the session.
function listedContract(): Contract {
  return create(ContractSchema, { id: contractId, state: "proposed", version: 1n, care: "limited", conversation: session });
}

// Refusal is a call the fake server fails: its HTTP status, its Connect code and the message it gives.
interface Refusal {
  status: number;
  code: string;
  message: string;
}

// Setup is the design the fake server holds, its record's log, and the contract its question concerns, if any, and the
// contract record its Contracts.Get answers with.
interface Setup {
  design: Design;
  log: DesignLogLine[];
  questionContract?: string;
  contract?: ContractsGetResponse;
}

// json is a response of the value given, as JSON.
function json(value: unknown, status = 200): Response {
  return new Response(JSON.stringify(value), { status, headers: { "content-type": "application/json" } });
}

// refused is the response a failed call carries: its status, and its code and message as JSON.
function refused(refusal: Refusal): Response {
  return json({ code: refusal.code, message: refusal.message }, refusal.status);
}

// Fake is the server the App calls through. It answers Designs.Get with the design's record as it stands, Designs.Answer by
// settling Q3, and Designs.Say by writing the owner's words into the log, unless refusal is set, which fails each Say. It
// records the requests of each call in the order they came.
class Fake {
  readonly gets: string[] = [];
  readonly says: DesignsSayRequest[] = [];
  readonly answers: DesignsAnswerRequest[] = [];
  refusal: Refusal | null = null;
  private readonly design: Design;
  private readonly questionContract: string;
  private readonly contract: ContractsGetResponse | undefined;
  private readonly log: DesignLogLine[];
  private settled = false;

  constructor(setup: Setup) {
    this.design = setup.design;
    this.questionContract = setup.questionContract ?? "";
    this.contract = setup.contract;
    this.log = [...setup.log];
  }

  // record is the design's record as the server holds it now.
  private record(): DesignsGetResponse {
    return create(DesignsGetResponseSchema, {
      design: this.design,
      stage: { questions: [questionOf(this.settled, this.questionContract)] },
      log: this.log,
    });
  }

  readonly fetch = async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
    const request = new Request(input, init);
    const path = new URL(request.url).pathname;
    if (path.endsWith("/WatchConversation")) {
      return new Response(new ReadableStream<Uint8Array>({ start() {} }), {
        status: 200,
        headers: { "content-type": "application/connect+json" },
      });
    }
    if (path === getPath) {
      const { id } = fromJson(DesignsGetRequestSchema, JSON.parse(await request.text()));
      this.gets.push(id);
      return json(toJson(DesignsGetResponseSchema, this.record()));
    }
    if (path === answerPath) {
      const answer = fromJson(DesignsAnswerRequestSchema, JSON.parse(await request.text()));
      this.answers.push(answer);
      this.settled = true;
      return json({});
    }
    if (path === sayPath) {
      const said = fromJson(DesignsSayRequestSchema, JSON.parse(await request.text()));
      this.says.push(said);
      if (this.refusal !== null) {
        return refused(this.refusal);
      }
      this.log.push(ownerSaidLine(BigInt(this.log.length + 1), said.words));
      return json({});
    }
    if (path === contractGetPath && this.contract !== undefined) {
      return json(toJson(ContractsGetResponseSchema, this.contract));
    }
    return json({});
  };

  // clients are the clients the App calls through, over the fake server.
  clients(): ReturnType<typeof createClients> {
    return createClients(createTransport({ baseUrl: "https://orrery.test", fetch: this.fetch }));
  }
}

// Rig is what a check reaches: App's container, and settle, which waits until check holds while each turn lets App's calls
// and renders run.
interface Rig {
  container: HTMLElement;
  settle: (check: () => boolean, what: string) => Promise<void>;
}

// Over is what App is drawn over in place of the usual: the designs and the listed contracts.
interface Over {
  designs?: Design[];
  contracts?: Contract[];
}

// withApp mounts App at the desk's width over the session's row and the design, with fake behind its clients, runs check on
// it, and unmounts App however check ends.
async function withApp(t: TestContext, fake: Fake, check: (rig: Rig) => Promise<void>, over: Over = {}): Promise<void> {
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
      render(
        <App
          rows={[tideRow]}
          now={now}
          clients={fake.clients()}
          contracts={over.contracts ?? []}
          designs={over.designs ?? [tideOf()]}
          seenClock={stillClock}
        />,
        container,
      );
    });
    await check({
      container,
      settle: (done, what) => until(t.signal, done, what, { step: () => act(turn) }),
    });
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
  assert.ok(found !== null, `no element matches ${selector}`);
  return found;
}

// buttonNamed is the button under root whose text is label, which must be drawn.
function buttonNamed(root: ParentNode, label: string): HTMLElement {
  const found = [...root.querySelectorAll<HTMLElement>("button")].find((button) => button.textContent === label);
  assert.ok(found !== undefined, `no button reads ${label}`);
  return found;
}

// holdTide presses the design's tab, which holds the design's page at the desk and draws its conversation beside it.
function holdTide(container: HTMLElement): Promise<void> {
  return press(required(container, '.list .design-tab[data-key="design:tide"]'));
}

// threadOf is Q3's thread wherever it is drawn, or null when it is not.
function threadOf(container: HTMLElement): HTMLElement | null {
  return container.querySelector<HTMLElement>('section[aria-label="question Q3"]');
}

// boxOf is Q3's one-line box, or null when no thread draws it.
function boxOf(container: HTMLElement): HTMLInputElement | null {
  return threadOf(container)?.querySelector<HTMLInputElement>('input[aria-label="answer"]') ?? null;
}

// boxRequired is Q3's one-line box, which must be drawn.
function boxRequired(container: HTMLElement): HTMLInputElement {
  const box = boxOf(container);
  assert.ok(box !== null, "Q3's one-line box is drawn");
  return box;
}

// stateChipOf is the state chip in Q3's head, or null when it draws none.
function stateChipOf(container: HTMLElement): HTMLElement | null {
  return threadOf(container)?.querySelector<HTMLElement>(".head .chip") ?? null;
}

// messagesOf are the messages Q3's thread draws, in order.
function messagesOf(container: HTMLElement): HTMLElement[] {
  return [...(threadOf(container)?.querySelectorAll<HTMLElement>(".qt-thread > .qt-msg") ?? [])];
}

// textOf is an element's text with its runs of space made one.
function textOf(element: Element | null | undefined): string | null {
  return element === null || element === undefined ? null : (element.textContent ?? "").replace(/\s+/g, " ").trim();
}

// sayOf is the words a Designs.Say call carries, as the checks compare them.
function sayOf(said: DesignsSayRequest) {
  return { design: said.design, question: said.question, words: said.words, place: said.place };
}

// answerOf is the answer a Designs.Answer call carries, as the checks compare it.
function answerOf(answer: DesignsAnswerRequest) {
  return { design: answer.design, question: answer.question, accept: answer.accept, place: answer.place };
}

test("QuestionAskBackWeb: an open question's box reads Answer Q3, or ask about it, in its placeholder and its description", (t) =>
  withApp(t, new Fake({ design: tideOf(), log: [askedLine, saidLine, repliedLine] }), async ({ container, settle }) => {
    await holdTide(container);
    await settle(() => boxOf(container) !== null, "the open question's box is drawn");
    const box = boxOf(container);
    assert.equal(box?.getAttribute("placeholder"), "Answer Q3, or ask about it", "the box's placeholder does not offer asking back");
    assert.equal(box?.getAttribute("aria-description"), "Answer Q3, or ask about it", "the box's description does not offer asking back");
    assert.equal(box?.tagName, "INPUT", "the box is not one line");
  }));

test("QuestionAskBackWeb: Send says the box's words to Q3 with the design's place, and Q3 stays open", (t) => {
  const fake = new Fake({ design: tideOf(), log: [askedLine, saidLine, repliedLine] });
  return withApp(t, fake, async ({ container, settle }) => {
    await holdTide(container);
    await settle(() => boxOf(container) !== null, "the open question's box is drawn");
    await typeInto(boxRequired(container), "  Allow the bump, and say so.  ");
    await press(required(container, 'section[aria-label="question Q3"] button[aria-label="Send"]'));
    await settle(() => boxOf(container)?.value === "", "the words are said and the box empties");
    assert.deepEqual(
      fake.says.map(sayOf),
      [{ design: "tide", question: 3n, words: "Allow the bump, and say so.", place: "design" }],
      "Send does not say the box's words, trimmed, to Q3 with the design's place",
    );
    assert.deepEqual(fake.answers, [], "Send answered Q3");
    assert.ok(threadOf(container)?.classList.contains("qthread"), "Q3 is not open after its words were said");
    assert.equal(
      textOf(messagesOf(container).at(-1)?.querySelector(".tx")),
      "Allow the bump, and say so.",
      "the owner's words are not drawn in the thread as the last message",
    );
    assert.equal(textOf(stateChipOf(container)), "the Director is reading your answer", "the chip does not say the Director is reading");
  });
});

test("QuestionAskBackWeb: Accept answers Q3 once with accept and the design's place, and the page draws Q3 settled", (t) => {
  const fake = new Fake({ design: tideOf(), log: [askedLine] });
  return withApp(t, fake, async ({ container, settle }) => {
    await holdTide(container);
    await settle(() => threadOf(container)?.classList.contains("qthread") === true, "the open question is drawn");
    await press(buttonNamed(required(container, 'section[aria-label="question Q3"]'), "Accept: Keep the pin"));
    await settle(() => threadOf(container)?.classList.contains("settled") === true, "Q3 is drawn settled");
    assert.deepEqual(
      fake.answers.map(answerOf),
      [{ design: "tide", question: 3n, accept: true, place: "design" }],
      "Accept does not answer Q3 once, with accept and the design's place",
    );
    assert.deepEqual(fake.says, [], "Accept said words to Q3");
  });
});

test("QuestionAskBackWeb: a refused Say shows its refusal in Q3's thread, and the box keeps its words", (t) => {
  const fake = new Fake({ design: tideOf(), log: [askedLine] });
  fake.refusal = { status: 400, code: "failed_precondition", message: "the question is no longer open" };
  return withApp(t, fake, async ({ container, settle }) => {
    await holdTide(container);
    await settle(() => boxOf(container) !== null, "the open question's box is drawn");
    await typeInto(boxRequired(container), "Allow the bump.");
    await press(required(container, 'section[aria-label="question Q3"] button[aria-label="Send"]'));
    await settle(() => threadOf(container)?.querySelector('[role="alert"]') !== null, "the refusal is drawn");
    assert.equal(
      textOf(threadOf(container)?.querySelector('[role="alert"]')),
      "[failed_precondition] the question is no longer open",
      "the thread does not show the refusal",
    );
    assert.equal(boxOf(container)?.value, "Allow the bump.", "the refused words left the box");
    assert.ok(threadOf(container)?.classList.contains("qthread"), "a refused Say settled Q3");
  });
});

test("QuestionAskBackWeb: the Director's reply is drawn in Q3's thread after the owner's words, oldest first", (t) =>
  withApp(t, new Fake({ design: tideOf(), log: [askedLine, saidLine, repliedLine] }), async ({ container, settle }) => {
    await holdTide(container);
    await settle(() => messagesOf(container).length === 2, "Q3's thread draws its two messages");
    const messages = messagesOf(container);
    assert.deepEqual(
      messages.map((message) => textOf(message.querySelector(".whotag"))),
      ["you", "the Director"],
      "the messages are not the owner's words and the Director's reply, oldest first",
    );
    assert.deepEqual(
      messages.map((message) => textOf(message.querySelector(".tx"))),
      [saidLine.words, repliedLine.words],
      "a message's words are not drawn",
    );
    assert.ok(messages[1]?.classList.contains("director"), "the Director's reply is not on the Director's rail");
  }));

test("QuestionAskBackWeb: the state chip says the Director answered you when the Director's reply is the last line", (t) =>
  withApp(t, new Fake({ design: tideOf(), log: [askedLine, saidLine, repliedLine] }), async ({ container, settle }) => {
    await holdTide(container);
    await settle(() => stateChipOf(container) !== null, "the state chip is drawn");
    assert.equal(textOf(stateChipOf(container)), "the Director answered you", "the chip does not say the Director answered");
    assert.ok(stateChipOf(container)?.classList.contains("attention"), "the answered chip is not in attention");
  }));

test("QuestionAskBackWeb: the state chip says the Director is reading your answer when the owner's words are the last line", (t) =>
  withApp(
    t,
    new Fake({ design: tideOf(), log: [askedLine, saidLine, repliedLine, ownerSaidLine(4n, "Then the pin.")] }),
    async ({ container, settle }) => {
      await holdTide(container);
      await settle(() => stateChipOf(container) !== null, "the state chip is drawn");
      assert.equal(textOf(stateChipOf(container)), "the Director is reading your answer", "the chip does not say the Director is reading");
      assert.ok(stateChipOf(container)?.classList.contains("live"), "the reading chip is not live");
    },
  ));

test("QuestionAskBackWeb: a question with no reply yet draws no state chip, and its thread draws no message", (t) =>
  withApp(t, new Fake({ design: tideOf(), log: [askedLine] }), async ({ container, settle }) => {
    await holdTide(container);
    await settle(() => threadOf(container) !== null, "Q3's thread is drawn");
    assertNone(stateChipOf(container), "a thread with no message says how it stands");
    assert.equal(messagesOf(container).length, 0, "the asking line is drawn as a message");
  }));

test("QuestionAskBackWeb: Accept on a question the contract's page holds answers Q3 with the contract's place", (t) => {
  const fake = new Fake({ design: tideOf(contractId), log: [askedLine], questionContract: contractId, contract: contractRecord() });
  return withApp(
    t,
    fake,
    async ({ container, settle }) => {
      await holdTide(container);
      await settle(() => container.querySelector("button.tr.design-contract") !== null, "the contract's row is drawn");
      await press(required(container, "button.tr.design-contract"));
      await settle(
        () => container.querySelector('.contract-page section[aria-label="question Q3"].qthread') !== null,
        "the contract's page draws Q3 open",
      );
      await press(buttonNamed(required(container, '.contract-page section[aria-label="question Q3"]'), "Accept: Keep the pin"));
      await settle(() => fake.answers.length === 1, "Accept is sent");
      assert.deepEqual(
        fake.answers.map(answerOf),
        [{ design: "tide", question: 3n, accept: true, place: "contract" }],
        "Accept on the contract's page does not answer Q3 with the contract's place",
      );
    },
    { designs: [tideOf(contractId)], contracts: [listedContract()] },
  );
});
