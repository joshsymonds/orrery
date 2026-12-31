import assert from "node:assert/strict";
import { test } from "node:test";

import { create, toJson } from "@bufbuild/protobuf";
import { Code, ConnectError, createRouterTransport } from "@connectrpc/connect";

import { createClients } from "./client";
import { observedPrompt, send } from "./actions";
import { deviceStorageKey, type DeviceStorage } from "./device";
import { rowsFrom } from "./rows";
import { applyDelta } from "./conversation";
import { HeadlessSessionSchema, SayRequestSchema, SendTextRequestSchema, SessionsWatchConversationResponseSchema } from "./gen/vada/v1/vada_pb";
import { type FakeHandlers, FakeInbox } from "./fakeinbox";
import {
  InboxTakeResponseSchema,
  MessageReceiptSchema,
  type MessageReceipt,
  ReceiptState,
} from "./gen/vada/v1/inbox_pb";
import { type Outbox, type OutboxBody, type SendResult, seqStorageKey } from "./outbox";
import { turn } from "./testwait";

// The clock every outbox composes on: the unix seconds it reads, as a fixed clock gives them.
const composedSeconds = 1_700_000_000n;
const clock = { now: () => Number(composedSeconds) * 1000 };

// answering is the handlers of a page whose old calls answer at once, the pane's send queuing nothing.
const answering: FakeHandlers = {
  control: { say: () => ({}) },
  panes: { sendText: () => ({}) },
};

// memoryStorage is the page's local storage as a test holds it, keeping the items it is given.
function memoryStorage(): DeviceStorage {
  const items = new Map<string, string>();
  return {
    getItem: (key) => items.get(key) ?? null,
    setItem: (key, value) => {
      items.set(key, value);
    },
  };
}

// say is a say body that prompts the session named by id.
function say(text: string): OutboxBody {
  return { case: "say", value: create(SayRequestSchema, { id: "session-1", text }) };
}

// sendText is a send-text body that sends text to the pane.
function sendText(text: string): OutboxBody {
  return { case: "sendText", value: create(SendTextRequestSchema, { pane: "%1", text }) };
}

// transportOf is a router transport over fake, on which the outboxes of a test send.
function transportOf(fake: FakeInbox) {
  return createRouterTransport((router) => fake.register(router));
}

// outboxOf makes an outbox over fake that keeps its device_seq in storage.
function outboxOf(fake: FakeInbox, storage: DeviceStorage): Outbox {
  return createClients(transportOf(fake), { storage, clock }).outbox;
}

// served makes an outbox over a fake inbox that the test's handlers answer for, and attaches the outbox so the fake
// hands it the receipts. manual holds each Send's answer until the test releases it.
function served(handlers: FakeHandlers = answering, manual = false) {
  const fake = new FakeInbox(handlers, { manual });
  const outbox = outboxOf(fake, memoryStorage());
  fake.attach(outbox);
  return { fake, outbox };
}

// receiptItem is the inbox item that takes receipt.
function receiptItem(receipt: MessageReceipt) {
  return create(InboxTakeResponseSchema, { seq: 1n, item: { case: "receipt", value: receipt } });
}

test("send: an id and a device_seq rising across outboxes sharing storage", async () => {
  const fake = new FakeInbox(answering);
  const storage = memoryStorage();
  const first = outboxOf(fake, storage);
  const second = outboxOf(fake, storage);
  fake.attach(first);
  const a = await first.send(say("one"));
  const b = await second.send(say("two"));
  const c = await first.send(say("three"));

  assert.deepEqual(
    fake.messages.map((message) => message.deviceSeq),
    [1n, 2n, 3n],
  );
  assert.deepEqual(
    fake.messages.map((message) => message.id),
    [a.id, b.id, c.id],
  );
  assert.equal(new Set([a.id, b.id, c.id]).size, 3);
  assert.equal(fake.messages[0].composed, composedSeconds);
  assert.equal(storage.getItem(seqStorageKey), "3");
});

test("send continues the saved Vada device sequence", async () => {
  const fake = new FakeInbox(answering);
  const storage = memoryStorage();
  storage.setItem("vada.device.seq", "41");
  const outbox = outboxOf(fake, storage);
  fake.attach(outbox);
  await outbox.send(say("next"));
  assert.equal(fake.messages[0].deviceSeq, 42n);
  assert.equal(storage.getItem("vada.device.seq"), "42");
});

test("InboxSendWeb: a repeat of an equal body after a Send with no answer carries the same id and device_seq", async () => {
  const fake = new FakeInbox(answering);
  fake.refuseNext(new ConnectError("the host is not answering", Code.Unavailable));
  const outbox = outboxOf(fake, memoryStorage());
  fake.attach(outbox);
  await assert.rejects(
    outbox.send(say("hello")),
    (error: unknown) => ConnectError.from(error).code === Code.Unavailable,
  );

  const repeat = await outbox.send(say("hello"));

  assert.equal(fake.messages.length, 2);
  const [first, second] = fake.messages;
  assert.equal(second.id, first.id);
  assert.equal(second.deviceSeq, first.deviceSeq);
  assert.equal(repeat.id, first.id);
});

test("send: already_exists on a seq another writer took sends again under the same id at the next seq", async () => {
  const fake = new FakeInbox(answering);
  const storage = memoryStorage();
  const first = outboxOf(fake, storage);
  const other = outboxOf(fake, storage);
  fake.attach(first);
  // The other tab takes the next seq while this send's Send is in flight, and the store refuses this send's seq.
  const others: Promise<SendResult>[] = [];
  fake.refuseNext(new ConnectError("another message holds it", Code.AlreadyExists), () => {
    others.push(other.send(say("from the other tab")));
  });

  const sent = await first.send(say("from this tab"));
  const [theirs] = await Promise.all(others);

  assert.deepEqual(
    fake.messages.filter((message) => message.id === sent.id).map((message) => message.deviceSeq),
    [1n, 3n],
  );
  assert.deepEqual(
    fake.messages.filter((message) => message.id === theirs.id).map((message) => message.deviceSeq),
    [2n],
  );
  assert.equal(storage.getItem(seqStorageKey), "3");
});

test("send: already_exists with the counter unmoved rejects with the call's error", async () => {
  const fake = new FakeInbox(answering);
  fake.refuseNext(new ConnectError("a message of another id holds this seq", Code.AlreadyExists));
  const outbox = outboxOf(fake, memoryStorage());

  await assert.rejects(
    outbox.send(say("alone")),
    (error: unknown) => ConnectError.from(error).code === Code.AlreadyExists,
  );
  assert.equal(fake.messages.length, 1);
});

test("settled and deliver on delivered: each resolves on the delivered receipt", async () => {
  const { outbox } = served();
  const sending = outbox.send(say("one"), "message-1");
  const settling = outbox.settled("message-1");

  assert.equal((await settling).state, ReceiptState.DELIVERED);
  await sending;
  assert.equal((await outbox.deliver(say("two"))).state, ReceiptState.DELIVERED);
});

test("settled and deliver on failed: deliver rejects with the reason, and settled resolves with the failed receipt", async () => {
  const { outbox } = served({
    control: {
      say: () => {
        throw new ConnectError("the pane is gone", Code.FailedPrecondition);
      },
    },
  });
  await outbox.send(say("one"), "message-2");

  const receipt = await outbox.settled("message-2");
  assert.equal(receipt.state, ReceiptState.FAILED);
  assert.equal(receipt.code, "failed_precondition");
  assert.equal(receipt.reason, "the pane is gone");

  await assert.rejects(outbox.deliver(say("two")), (error: unknown) => {
    const failure = ConnectError.from(error);
    assert.equal(failure.rawMessage, "the pane is gone");
    assert.equal(failure.code, Code.FailedPrecondition);
    return true;
  });
});

test("settled on a receipt taken before Send answered: resolves with the receipt taken, and the Send answers sent", async () => {
  const { fake, outbox } = served(answering, true);
  const sending = outbox.send(say("early"), "message-3");
  await turn();

  fake.deliver("message-3");

  assert.equal((await sending).receipt.state, ReceiptState.SENT);
  assert.equal((await outbox.settled("message-3")).state, ReceiptState.DELIVERED);
});

test("deliver on a receipt taken before Send answered: resolves with the delivered receipt", async () => {
  const { fake, outbox } = served(answering, true);
  const delivering = outbox.deliver(say("early"));
  await turn();

  fake.deliver(fake.messages[0].id);

  assert.equal((await delivering).state, ReceiptState.DELIVERED);
});

test("deliver on a queued answer resolves at once with the queued receipt, then calls later with a failed receipt that comes later", async () => {
  const { fake, outbox } = served(answering, true);
  const failures: ConnectError[] = [];
  const delivering = outbox.deliver(sendText("go"), {
    later: (failure) => {
      failures.push(failure);
    },
  });
  await turn();
  const id = fake.messages[0].id;

  fake.queue(id);

  const queued = await delivering;
  assert.equal(queued.state, ReceiptState.SENT);
  assert.equal(queued.queued, true);
  assert.equal(failures.length, 0);

  fake.fail(id, Code.Unavailable, "the host went away");
  await turn();

  assert.equal(failures.length, 1);
  assert.equal(failures[0].code, Code.Unavailable);
  assert.equal(failures[0].rawMessage, "the host went away");
});

test("listen: calls each listener with each receipt taken, and a stopped listener hears no more", async () => {
  const outbox = createClients(createRouterTransport(() => undefined), { storage: memoryStorage(), clock }).outbox;
  const heard: string[] = [];
  const heardAgain: string[] = [];
  const stop = outbox.listen((receipt) => {
    heard.push(receipt.id);
  });
  outbox.listen((receipt) => {
    heardAgain.push(receipt.id);
  });

  outbox.take(receiptItem(create(MessageReceiptSchema, { id: "message-4", state: ReceiptState.SENT })));
  stop();
  outbox.take(receiptItem(create(MessageReceiptSchema, { id: "message-5", state: ReceiptState.DELIVERED })));

  assert.deepEqual(heard, ["message-4"]);
  assert.deepEqual(heardAgain, ["message-4", "message-5"]);
});

test("Shipper keeps the observed prompt through a lost send, new answers and a fresh outbox", () => retryShipper(true));
test("Shipper keeps an absent reference on retry after seeing another answer", () => retryShipper(false));

async function retryShipper(observed: boolean) {
  const storage = memoryStorage();
  storage.setItem(deviceStorageKey, "web");
  const fake = new FakeInbox(answering);
  const connect = () => createClients(transportOf(fake), {storage, clock});
  const clients = connect();
  const [ship] = rowsFrom([], [], [create(HeadlessSessionSchema, {id:"ship", serviceRole:"shipper"})]);
  const first = applyDelta(null, create(SessionsWatchConversationResponseSchema, {
    state:{session:{id:ship.id}}, items:[
      {kind:"prompt", promptId:"observed"}, {kind:"reply", text:"Held for demo"},
      {kind:"prompt", promptId:"later"},
    ],
  }));
  const next = applyDelta(first, create(SessionsWatchConversationResponseSchema, {
    items:[{kind:"reply",text:"Another hold"}],
  }));
  const text = "lift that one";
  const draft = {pane:"mine", text};
  for (const history of [observed ? first : null, next]) {
    fake.refuseNext(new ConnectError("unavailable", Code.Unavailable));
    await assert.rejects(send(clients, ship, text, "lift", draft, observedPrompt(ship, history)), /unavailable/);
  }
  const reopened = connect();
  fake.attach(reopened.outbox);
  await assert.rejects(send(reopened, {...ship, id:"other"}, text, "lift", draft, observedPrompt(ship, next)), /changed/);
  await send(reopened, ship, text, "lift", draft, observedPrompt(ship, next));
  assert.deepEqual(fake.messages.map(({body}) => body.case === "say" && toJson(SayRequestSchema, body.value)),
    Array(3).fill({id:"ship", promptId:"lift", text, ...(observed && {observedPromptId:"observed"})}));
}

test("detaching a recovered receipt wait leaves other copies and the final receipt intact", async () => {
  const { outbox } = served();
  const owner = new AbortController();
  let detached = 0;
  void outbox.settled("old", owner.signal).then(() => detached++);
  const live = outbox.settled("old");
  owner.abort();
  const receipt = create(MessageReceiptSchema, { id: "old", state: ReceiptState.FAILED });
  outbox.take(receiptItem(receipt));
  assert.equal(await live, receipt);
  assert.equal(await outbox.settled("old"), receipt);
  assert.equal(detached, 0);
});
