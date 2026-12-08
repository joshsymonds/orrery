import { create, type JsonObject, type JsonValue, toJson } from "@bufbuild/protobuf";
import {
  Code,
  ConnectError,
  type ConnectRouter,
  createClient,
  createRouterTransport,
  type Transport,
} from "@connectrpc/connect";

import { createClients } from "./client";
import type { ContractsAnswerRequest } from "./gen/orrery/v1/contracts_pb";
import type { DesignsAnswerRequest, DesignsSayRequest } from "./gen/orrery/v1/designs_pb";
import type { EpicsAnswerRequest } from "./gen/orrery/v1/epics_pb";
import {
  type ClientMessage,
  ClientMessageSchema,
  Inbox,
  InboxSendResponseSchema,
  type InboxSendResponse,
  InboxTakeResponseSchema,
  type InboxTakeResponse,
  MessageReceiptSchema,
  type MessageReceipt,
  ReceiptState,
} from "./gen/orrery/v1/inbox_pb";
import type { AnswerRequest, SayRequest, SendKeysRequest, SendTextRequest } from "./gen/orrery/v1/orrery_pb";
import { codeName, createOutbox, type Outbox, type OutboxBody } from "./outbox";

// inboxSendPath is the procedure every message the page sends is sent by. A test's fake server records each message under it,
// as its JSON, so a test asserts what the page sent through Inbox.Send.
export const inboxSendPath = "/orrery.v1.Inbox/Send";

// Handler is the handler of one old call the fake carries a body to. It returns the call's response, which says it is
// queued by queued: true, or throws the error the call fails with.
type Handler<Request> = (request: Request) => unknown;

// FakeHandlers are the handlers of the old calls a message's body is carried to, by the service and method each call
// is.
export interface FakeHandlers {
  control?: { say?: Handler<SayRequest>; answer?: Handler<AnswerRequest> };
  panes?: { sendText?: Handler<SendTextRequest>; sendKeys?: Handler<SendKeysRequest> };
  epics?: { answer?: Handler<EpicsAnswerRequest> };
  designs?: { answer?: Handler<DesignsAnswerRequest>; say?: Handler<DesignsSayRequest> };
  contracts?: { answer?: Handler<ContractsAnswerRequest> };
}

// Outcome is what a handler's call came to: whether it said queued, or the error it failed with.
interface Outcome {
  queued: boolean;
  failure?: ConnectError;
}

// queuedOf reports whether a handler's response says the message is queued.
function queuedOf(response: unknown): boolean {
  return typeof response === "object" && response !== null && "queued" in response && response.queued === true;
}

// call is the handler of an old call applied to request, or an error naming the call when the test gave no handler for
// it.
function call<Request>(handler: Handler<Request> | undefined, name: string, request: Request): () => unknown {
  if (handler === undefined) {
    throw new Error(`the fake inbox has no handler for ${name}`);
  }
  return () => handler(request);
}

// sentAnswer is the answer to a Send of id whose receipt is in state sent, queued when queued is true.
function sentAnswer(id: string, queued: boolean): InboxSendResponse {
  return create(InboxSendResponseSchema, {
    receipt: create(MessageReceiptSchema, { id, state: ReceiptState.SENT, queued }),
  });
}

// finalReceipt is the delivered receipt of id, or the failed one when failure is given.
function finalReceipt(id: string, failure?: ConnectError): MessageReceipt {
  if (failure === undefined) {
    return create(MessageReceiptSchema, { id, state: ReceiptState.DELIVERED });
  }
  return create(MessageReceiptSchema, {
    id,
    state: ReceiptState.FAILED,
    code: codeName(failure.code),
    reason: failure.rawMessage,
  });
}

// accepting is the handlers of the old calls the page's sends are carried to, which take each one and answer it with an
// empty message.
export const accepting: FakeHandlers = {
  control: { answer: () => ({}) },
  panes: { sendKeys: () => ({}) },
};

// FakeInboxOptions are the fake's options. manual holds each Send's answer until the test decides its receipts. onSend is
// called with each message as it arrives, before its body is carried to a handler.
export interface FakeInboxOptions {
  manual?: boolean;
  onSend?: (message: ClientMessage) => void;
}

// turnOrTick resolves after one setImmediate turn, as testwait's turn does. The fixtures run in a browser, which has no
// setImmediate, so there it resolves after one timer tick.
function turnOrTick(): Promise<void> {
  if (typeof setImmediate === "function") {
    return new Promise((resolve) => setImmediate(resolve));
  }
  return new Promise((resolve) => setTimeout(resolve, 0));
}

// FakeInbox is the inbox's Send for a test: it records each message the outbox sends, carries the body to the test's
// handler, and answers with a receipt in state sent, queued when the handler's response says so. It then hands the
// attached outbox the delivered receipt of the message, or the failed one with the handler's error. In manual mode it
// holds each Send's answer, and the test decides its receipts: deliver, fail or queue, by the message's id.
export class FakeInbox {
  // messages is each message the fake received, in order, including one it refused.
  readonly messages: ClientMessage[] = [];
  private readonly handlers: FakeHandlers;
  private readonly manual: boolean;
  private readonly onSend: ((message: ClientMessage) => void) | undefined;
  private target?: { take(item: InboxTakeResponse): void };
  private refusal?: { error: ConnectError; meanwhile?: () => void | Promise<void> };
  private readonly held = new Map<string, (queued: boolean) => void>();
  private readonly gates: Promise<void>[] = [];
  private takeSeq = 0n;

  constructor(handlers: FakeHandlers = {}, options: FakeInboxOptions = {}) {
    this.handlers = handlers;
    this.manual = options.manual ?? false;
    this.onSend = options.onSend;
  }

  // register registers the fake's Send on router. The old calls are not registered: the handlers answer them.
  register(router: ConnectRouter): void {
    router.service(Inbox, {
      send: (request) => {
        if (request.message === undefined) {
          throw new ConnectError("the send names no message", Code.InvalidArgument);
        }
        return this.receive(request.message);
      },
    });
  }

  // attach makes outbox the receiver of the receipts the fake hands out.
  attach(outbox: { take(item: InboxTakeResponse): void }): void {
    this.target = outbox;
  }

  // clients makes the page's clients over base: the Inbox calls go to this fake and every other call goes to base. The
  // outbox of the clients keeps its device_seq in memory and composes on a fixed clock, and this fake hands it the
  // receipts.
  clients(base: Transport): ReturnType<typeof createClients> {
    const inbox = createRouterTransport((router) => this.register(router));
    const transport: Transport = {
      unary(method, signal, timeoutMs, header, input, contextValues) {
        const to = method.parent.typeName === Inbox.typeName ? inbox : base;
        return to.unary(method, signal, timeoutMs, header, input, contextValues);
      },
      stream(method, signal, timeoutMs, header, input, contextValues) {
        const to = method.parent.typeName === Inbox.typeName ? inbox : base;
        return to.stream(method, signal, timeoutMs, header, input, contextValues);
      },
    };
    const clients = createClients(transport, { storage: null, clock: { now: () => 0 } });
    this.attach(clients.outbox);
    return clients;
  }

  // refuseNext refuses the next Send with error, after meanwhile has run and settled, so a test can hold the Send pending
  // until it is refused. The refused message is still recorded.
  refuseNext(error: ConnectError, meanwhile?: () => void | Promise<void>): void {
    this.refusal = { error, meanwhile };
  }

  // holdNext holds the next Send in flight: its body is carried only once the returned release runs. The Send is recorded
  // when it arrives, as a call in flight is.
  holdNext(): () => void {
    let release: () => void = () => {};
    this.gates.push(
      new Promise<void>((resolve) => {
        release = resolve;
      }),
    );
    return release;
  }

  // sent answers the held Send of id as sent, with no receipt handed yet: its receipt comes later, through deliver or fail.
  sent(id: string): void {
    this.answerHeld(id, false);
  }

  // queue answers the held Send of id as queued, so the host has not taken the message yet. The Send must be held.
  queue(id: string): void {
    if (!this.held.has(id)) {
      throw new Error(`no Send of ${id} is held to queue`);
    }
    this.answerHeld(id, true);
  }

  // deliver hands the outbox the delivered receipt of id, then answers the held Send of id, if it is held.
  deliver(id: string): void {
    this.hand(finalReceipt(id));
    this.answerHeld(id, false);
  }

  // fail hands the outbox the failed receipt of id, with code and reason, then answers the held Send of id, if it is
  // held.
  fail(id: string, code: Code, reason: string): void {
    this.hand(finalReceipt(id, new ConnectError(reason, code)));
    this.answerHeld(id, false);
  }

  // receive takes one Send's message: it records it, carries its body to the handler, and answers it.
  private async receive(message: ClientMessage): Promise<InboxSendResponse> {
    if (message.body.case === undefined) {
      throw new ConnectError("the message names no body", Code.InvalidArgument);
    }
    const body: OutboxBody = message.body;
    this.messages.push(message);
    this.onSend?.(message);
    if (this.refusal !== undefined) {
      const { error, meanwhile } = this.refusal;
      this.refusal = undefined;
      await meanwhile?.();
      throw error;
    }
    const gate = this.gates.shift();
    if (gate !== undefined) {
      await gate;
    }
    const outcome = await this.carry(this.callOf(body));
    if (this.manual) {
      return new Promise((resolve) => {
        this.held.set(message.id, (queued) => resolve(sentAnswer(message.id, queued)));
      });
    }
    void turnOrTick().then(() => this.hand(finalReceipt(message.id, outcome.failure)));
    return sentAnswer(message.id, outcome.queued);
  }

  // carry runs call and gives what it came to.
  private async carry(run: () => unknown): Promise<Outcome> {
    try {
      return { queued: queuedOf(await run()) };
    } catch (error) {
      return { queued: false, failure: ConnectError.from(error) };
    }
  }

  // callOf is the handler call body is carried to. A body whose handler the test gave none is an error at once.
  private callOf(body: OutboxBody): () => unknown {
    const handlers = this.handlers;
    switch (body.case) {
      case "say":
        return call(handlers.control?.say, "Control.Say", body.value);
      case "answer":
        return call(handlers.control?.answer, "Control.Answer", body.value);
      case "sendText":
        return call(handlers.panes?.sendText, "Panes.SendText", body.value);
      case "sendKeys":
        return call(handlers.panes?.sendKeys, "Panes.SendKeys", body.value);
      case "epicAnswer":
        return call(handlers.epics?.answer, "Epics.Answer", body.value);
      case "designAnswer":
        return call(handlers.designs?.answer, "Designs.Answer", body.value);
      case "designSay":
        return call(handlers.designs?.say, "Designs.Say", body.value);
      case "contractAnswer":
        return call(handlers.contracts?.answer, "Contracts.Answer", body.value);
    }
  }

  // hand takes receipt into the attached outbox, as the page's inbox watch does.
  private hand(receipt: MessageReceipt): void {
    if (this.target === undefined) {
      throw new Error("the fake inbox hands out no receipts: attach its outbox first");
    }
    this.takeSeq += 1n;
    this.target.take(create(InboxTakeResponseSchema, { seq: this.takeSeq, item: { case: "receipt", value: receipt } }));
  }

  // answerHeld answers the held Send of id with queued, and releases it. A Send that is not held is left as it is.
  private answerHeld(id: string, queued: boolean): void {
    const answer = this.held.get(id);
    this.held.delete(id);
    answer?.(queued);
  }
}

// outboxThrough makes the outbox that sends through fake, and attaches it so fake hands it the receipts. The messages reach
// fake's Send in process, on a router of their own, so the page's other calls keep the transport they have. Each message
// is composed at time 0, and its device_seq rises from 1.
export function outboxThrough(fake: FakeInbox): Outbox {
  const transport = createRouterTransport((router) => fake.register(router));
  const outbox = createOutbox(createClient(Inbox, transport), null, { now: () => 0 });
  fake.attach(outbox);
  return outbox;
}

// routedTransport sends each Inbox call to inbox and every other call to other.
function routedTransport(inbox: Transport, other: Transport): Transport {
  const route = (service: string): Transport => (service === Inbox.typeName ? inbox : other);
  return {
    unary(method, signal, timeoutMs, header, input, contextValues) {
      return route(method.parent.typeName).unary(method, signal, timeoutMs, header, input, contextValues);
    },
    stream(method, signal, timeoutMs, header, input, contextValues) {
      return route(method.parent.typeName).stream(method, signal, timeoutMs, header, input, contextValues);
    },
  };
}

// clientsOver makes the page's clients over other, with each Inbox call served by inbox. inbox hands its receipts to the
// clients' outbox, as the page's inbox watch hands them.
export function clientsOver(other: Transport, inbox: FakeInbox): ReturnType<typeof createClients> {
  const served = createRouterTransport((router) => inbox.register(router));
  const clients = createClients(routedTransport(served, other));
  inbox.attach(clients.outbox);
  return clients;
}

// sentJson is a message as the JSON a fake server records it in: its id, device_seq and composed time, and its body under
// the body's case, which is the JSON of the request the old call took. A message encodes as an object, so the cast holds.
export function sentJson(message: ClientMessage): JsonObject {
  return toJson(ClientMessageSchema, message) as JsonObject;
}

// carried is the request each message of kind carried, as JSON, in the order the messages were sent: the JSON of the
// request the old call of that kind took.
export function carried(messages: readonly ClientMessage[], kind: OutboxBody["case"]): JsonValue[] {
  return messages.filter((message) => message.body.case === kind).map((message) => sentJson(message)[kind]);
}
