import assert from "node:assert/strict";
import { test, type TestContext } from "node:test";

import { create } from "@bufbuild/protobuf";
import { Code, ConnectError, type Client, createRouterTransport } from "@connectrpc/connect";
import { render } from "preact";
import { act } from "preact/test-utils";

import { ContractRecord, type ContractRecordProps } from "./contractrecord";
import { at } from "./fixtures/clock";
import { FakeInbox } from "./fakeinbox";
import {
  ContractDecisionSchema,
  ContractSchema,
  ContractsAnswerResponseSchema,
  ContractsGetResponseSchema,
  type ContractsGetResponse,
  ContractVersionSchema,
  Contracts,
} from "./gen/orrery/v1/contracts_pb";
import { EpicContractSchema } from "./gen/orrery/v1/epics_pb";
import type { Outbox } from "./outbox";
import { assertNone, installTestDom, removeTestDom } from "./testdom";
import { turn, until } from "./testwait";

// The contract is invented: a notice to a pier office about sailings, whose one decision asks which sailings it hears of.
const id = "harbour/ferry-notices";
const question = "Which sailings does the pier office get a notice for?";
const reason = "The pier office staffs one desk, and a notice for every sailing would bury it.";
const every = "Every sailing";
const first = "Only the first sailing of the day";

// proposedGet is the Get of the invented contract, proposed at version one, with its one decision open unless answer is
// given, and recommending recommendation, which is first unless the init says otherwise.
function proposedGet(init: { answer?: string; recommendation?: string } = {}): ContractsGetResponse {
  const { answer = "", recommendation = first } = init;
  const decision = create(ContractDecisionSchema, {
    id: "D1",
    question,
    reason,
    row: "F1",
    options: [every, first],
    recommendation,
    answer,
  });
  return create(ContractsGetResponseSchema, {
    contract: create(ContractSchema, {
      id,
      repository: "harbour",
      title: "Send the ferry notices",
      care: "limited",
      state: "proposed",
      version: 1n,
      openDecisions: answer === "" ? 1n : 0n,
      conversation: "s1",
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
        writer: "s1",
      }),
    ],
  });
}

// Script is what the fake server answers the calls with. get is given the number of the get, counted from 1, and answer is
// called for each Answer, where a refusal is a thrown ConnectError.
interface Script {
  get?: (call: number) => ContractsGetResponse;
  answer?: () => void;
}

// Calls counts the Gets the record makes, and the Answers it sends, in the order they came.
interface Calls {
  get: number;
  answers: Array<{ id: string; decision: string; answer: string; accept: boolean }>;
}

// serve is a fake server that answers the Contracts calls as the script says, and counts each call it takes. The
// decisions' answers arrive as Inbox.Send messages the fake inbox carries to the script.
function serve(script: Script): { contracts: Client<typeof Contracts>; outbox: Outbox; calls: Calls } {
  const calls: Calls = { get: 0, answers: [] };
  const inbox = new FakeInbox({
    contracts: {
      answer: (request) => {
        calls.answers.push({ id: request.id, decision: request.decision, answer: request.answer, accept: request.accept });
        script.answer?.();
        return create(ContractsAnswerResponseSchema, {});
      },
    },
  });
  const transport = createRouterTransport(({ service }) => {
    service(Contracts, {
      get: async () => {
        calls.get += 1;
        return (script.get ?? (() => proposedGet()))(calls.get);
      },
    });
  });
  const clients = inbox.clients(transport);
  return { contracts: clients.contracts, outbox: clients.outbox, calls };
}

// Rig is what a check reaches: the record's DOM, the calls the fake server took, and settle, which waits until check holds
// while each turn lets the record's calls and renders run.
interface Rig {
  container: HTMLElement;
  calls: Calls;
  settle: (check: () => boolean, what: string) => Promise<void>;
}

// rendered draws the record of the invented contract with the props given on top, waits until its document has drawn,
// runs check on it, and removes the DOM however check ends.
async function rendered(
  t: TestContext,
  script: Script,
  extra: Partial<ContractRecordProps>,
  check: (rig: Rig) => void | Promise<void>,
): Promise<void> {
  const window = installTestDom();
  const container = document.createElement("div");
  const { contracts, outbox, calls } = serve(script);
  const props: ContractRecordProps = {
    id,
    clients: { contracts, outbox },
    writer: (session) => `writer ${session}`,
    hasEpic: false,
    live: true,
    ...extra,
  };
  try {
    await act(() => {
      render(<ContractRecord {...props} />, container);
    });
    await until(t.signal, () => container.querySelector(".contract") !== null, "the contract to draw", {
      step: () => act(turn),
    });
    await check({
      container,
      calls,
      settle: (done, what) => until(t.signal, done, what, { step: () => act(turn) }),
    });
  } finally {
    await act(() => {
      render(null, container);
    });
    container.remove();
    await removeTestDom(window);
  }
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

// thread is the open decision D1's thread, which must be drawn.
function thread(root: ParentNode): HTMLElement {
  return one(root, 'section[aria-label="decision D1"]');
}

// optionOf is the press of the option named name in the thread, which must be drawn.
function optionOf(root: ParentNode, name: string): HTMLElement {
  const found = all(root, "button.opt").find((option) => option.querySelector(".nm")?.textContent === name);
  assert.ok(found !== undefined, `no option reads ${name}`);
  return found;
}

// alertIn is the text of the refusal under root, or "" when none is drawn.
function alertIn(root: ParentNode): string {
  return root.querySelector('[role="alert"]')?.textContent.trim() ?? "";
}

// press clicks the element inside act, so the renders the click makes are applied.
async function press(element: HTMLElement): Promise<void> {
  await act(() => {
    element.click();
  });
}

// typeInto sets the value of a field as a keystroke does, and lets Preact draw the change.
async function typeInto(field: HTMLInputElement, value: string): Promise<void> {
  await act(() => {
    field.value = value;
    field.dispatchEvent(new Event("input", { bubbles: true }));
  });
}

test("AnswerDecisionWeb: a press on an option sends Contracts.Answer with that option as the answer, and no accept", (t) =>
  rendered(t, {}, {}, async (rig) => {
    await press(optionOf(thread(rig.container), every));
    await rig.settle(() => rig.calls.answers.length === 1, "the press's Answer to be sent");
    assert.deepEqual(rig.calls.answers, [{ id, decision: "D1", answer: every, accept: false }]);
  }));

test("AnswerDecisionWeb: the accept press sends Contracts.Answer with accept set and no words", (t) =>
  rendered(t, {}, {}, async (rig) => {
    await press(one(thread(rig.container), "button.accept"));
    await rig.settle(() => rig.calls.answers.length === 1, "the accept's Answer to be sent");
    assert.deepEqual(rig.calls.answers, [{ id, decision: "D1", answer: "", accept: true }]);
  }));

test("AnswerDecisionWeb: the words box sends the owner's own answer, trimmed, on Send, and Send is off while it is empty", (t) =>
  rendered(t, {}, {}, async (rig) => {
    assert.equal(one(thread(rig.container), 'button[aria-label="Send"]').hasAttribute("disabled"), true, "Send is off while empty");
    await typeInto(one(thread(rig.container), 'input[aria-label="answer D1"]') as HTMLInputElement, "  Every sailing after noon  ");
    await press(one(thread(rig.container), 'button[aria-label="Send"]'));
    await rig.settle(() => rig.calls.answers.length === 1, "the words to be sent");
    assert.deepEqual(rig.calls.answers, [{ id, decision: "D1", answer: "Every sailing after noon", accept: false }]);
  }));

test("AnswerDecisionWeb: an answer reads the record again, and the decision draws settled with the answer", (t) =>
  rendered(t, { get: (call) => proposedGet({ answer: call === 1 ? "" : first }) }, {}, async (rig) => {
    await press(optionOf(thread(rig.container), first));
    await rig.settle(
      () => rig.calls.get === 2 && rig.container.querySelector('section[aria-label="decision D1"].settled') !== null,
      "the record to be read again and the decision drawn settled",
    );
    assert.equal(rig.calls.answers.length, 1, "one Answer was sent");
    const settled = one(rig.container, 'section[aria-label="decision D1"]');
    assert.equal(one(settled, ".qq").textContent, question);
    assert.equal(one(settled, "b").textContent, first);
    assertNone(rig.container.querySelector('input[aria-label="answer D1"]'), "a settled decision draws no box to answer with");
  }));

test("AnswerDecisionWeb: a refused answer is drawn in its decision's thread, the words stay in the box, and the record is not read again", (t) =>
  rendered(
    t,
    {
      answer: () => {
        throw new ConnectError("the decision is not open", Code.FailedPrecondition);
      },
    },
    {},
    async (rig) => {
      await typeInto(one(thread(rig.container), 'input[aria-label="answer D1"]') as HTMLInputElement, every);
      await press(one(thread(rig.container), 'button[aria-label="Send"]'));
      await rig.settle(() => alertIn(thread(rig.container)) !== "", "the refusal to be drawn in the thread");
      assert.equal(alertIn(thread(rig.container)), "Not answered: the decision is not open. Nothing changed.");
      assert.equal(rig.calls.get, 1, "a refused answer is not followed by a read");
      assert.equal((one(thread(rig.container), 'input[aria-label="answer D1"]') as HTMLInputElement).value, every);
    },
  ));

test("AnswerDecisionWeb: a decision with no recommendation offers its options and no accept press", (t) =>
  rendered(t, { get: () => proposedGet({ recommendation: "" }) }, {}, (rig) => {
    assert.equal(all(thread(rig.container), "button.opt").length, 2, "both options are presses");
    assertNone(thread(rig.container).querySelector("button.accept"), "no recommendation, so no accept");
  }));

test("AnswerDecisionWeb: a record that is not live draws its options to read, and no press or box to answer with", (t) =>
  rendered(t, {}, { live: false }, (rig) => {
    const open = thread(rig.container);
    assert.equal(all(open, ".opt").length, 2, "the options are drawn");
    assert.equal(all(open, "button").length, 0, "no option, accept or send is a press");
    assertNone(open.querySelector('input[aria-label="answer D1"]'), "no box to answer with");
  }));
