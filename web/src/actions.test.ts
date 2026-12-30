import assert from "node:assert/strict";
import { test } from "node:test";

import { create, toJson } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";

import {
  answer,
  bringBack,
  decline,
  interrupt,
  markSeen,
  newPromptId,
  notNow,
  observedPrompt,
  propose,
  pullQueued,
  send,
  start,
  withdraw,
} from "./actions";
import { createTransport } from "./client";
import type { Conversation } from "./conversation";
import { accepting, carried, clientsOver, FakeInbox, outboxThrough } from "./fakeinbox";
import {
  ConversationItemSchema,
  ConversationStateSchema,
  OpenRequestSchema,
  SayRequestSchema,
  SendTextRequestSchema,
} from "./gen/vada/v1/vada_pb";
import type { Row } from "./rows";

// Synthetic fixtures only: a pane and a headless session with made-up ids and text.
const paneRow: Row = {
  putOff: false,
  tool: "",
  key: "pane:%3",
  id: "%3",
  archiveId: "",
  kind: "pane",
  label: "api",
  project: "api",
  host: "box",
  state: "waiting",
  summary: "",
  question: "Proceed?",
  questionHash: "qh-1",
  changed: 40,
  seen: 10,
  unseen: true,
  archived: false,
  archiveKind: "none",
};

const sessionRow: Row = {
  putOff: false,
  tool: "",
  key: "session:s1",
  id: "s1",
  archiveId: "s1",
  kind: "session",
  label: "notes",
  project: "",
  host: "box",
  state: "waiting",
  summary: "",
  question: "Proceed?",
  questionHash: "",
  changed: 30,
  seen: 30,
  unseen: true,
  archived: false,
  archiveKind: "session",
};

const openConversation: Conversation = {
  transcript: "",
  seq: 0n,
  items: [],
  oldest: 0n,
  more: false,
  unfinished: [],
  queued: [],
  unsent: [],
  state: create(ConversationStateSchema, {
    request: create(OpenRequestSchema, {
      id: "req-7",
      kind: "question",
      question: "Proceed?",
      options: ["Yes", "No", "Maybe"],
    }),
  }),
};

test("joined Shipper reply A still refers to A while prompt B is pending", () => {
  const row = { ...sessionRow, serviceRole: "shipper" } as const;
  const shown = {
    ...openConversation,
    state: create(ConversationStateSchema, { session: { id: row.id } }),
    items: [
      create(ConversationItemSchema, { kind: "prompt", promptId: "A" }),
      create(ConversationItemSchema, { kind: "prompt", promptId: "B" }),
      create(ConversationItemSchema, { kind: "reply", promptId: "A" }),
    ],
  };
  assert.equal(observedPrompt(row, shown), "A");
  shown.items[2].promptId = "";
  assert.equal(observedPrompt(row, shown), "");
});

interface Call {
  path: string;
  header: string | null;
  body: unknown;
}

const pullPath = "/vada.v1.Panes/PullQueued";

function okJSON(body: unknown): Response {
  return new Response(JSON.stringify(body), { headers: { "content-type": "application/json" } });
}

// fakeClients records every call that reaches it and answers with reply, so a test sees each request's path and body. The
// page's Inbox.Send calls go to inbox instead, which takes each one and answers it with accepting.
function fakeClients(reply: (path: string) => Response = (path) => okJSON(path === pullPath ? { text: "queued" } : {})) {
  const calls: Call[] = [];
  const fakeFetch = async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
    const request = new Request(input, init);
    const path = new URL(request.url).pathname;
    const text = await request.text();
    calls.push({
      path,
      header: request.headers.get("X-Vada-Client"),
      body: text === "" ? undefined : JSON.parse(text),
    });
    return reply(path);
  };
  const transport = createTransport({ baseUrl: "https://vada.test", fetch: fakeFetch });
  const inbox = new FakeInbox(accepting);
  return { clients: clientsOver(transport, inbox), calls, inbox };
}

test("markSeen on a pane calls Panes.MarkSeen with the pane id, its host and no read-up-to", async () => {
  const { clients, calls } = fakeClients();
  await markSeen(clients, paneRow);
  assert.equal(calls.length, 1);
  assert.equal(calls[0].path, "/vada.v1.Panes/MarkSeen");
  assert.deepEqual(calls[0].body, { pane: "%3", host: "box" });
  assert.ok(calls[0].header?.trim(), "the client header is set");
});

test("markSeen on a session calls Control.Seen with the session id", async () => {
  const { clients, calls } = fakeClients();
  await markSeen(clients, sessionRow);
  assert.equal(calls.length, 1);
  assert.equal(calls[0].path, "/vada.v1.Control/Seen");
  assert.deepEqual(calls[0].body, { id: "s1" });
});

test("answer on a waiting pane sends the digit as its one key through Inbox.Send, expecting the row's question hash", async () => {
  const { clients, calls, inbox } = fakeClients();
  const sent = await answer(clients, paneRow, null, 2);
  assert.equal(sent, true);
  assert.equal(calls.length, 0, "no call reaches the fetch: the key is sent by Inbox.Send");
  assert.deepEqual(carried(inbox.messages, "sendKeys"), [{ pane: "%3", host: "box", keys: ["2"], expectQuestion: "qh-1" }]);
});

test("answer on a session names the open request and the option at the digit's position through Inbox.Send", async () => {
  const { clients, calls, inbox } = fakeClients();
  const sent = await answer(clients, sessionRow, openConversation, 3);
  assert.equal(sent, true);
  assert.equal(calls.length, 0, "no call reaches the fetch: the answer is sent by Inbox.Send");
  assert.deepEqual(carried(inbox.messages, "answer"), [{ id: "s1", requestId: "req-7", answer: "Maybe" }]);
});

test("answer on a pane that is not waiting sends nothing and resolves false", async () => {
  const { clients, inbox } = fakeClients();
  const sent = await answer(clients, { ...paneRow, state: "working" }, null, 1);
  assert.equal(sent, false);
  assert.equal(inbox.messages.length, 0);
});

test("answer on a waiting pane with an empty question hash sends nothing and resolves false", async () => {
  const { clients, inbox } = fakeClients();
  const sent = await answer(clients, { ...paneRow, questionHash: "" }, null, 1);
  assert.equal(sent, false);
  assert.equal(inbox.messages.length, 0);
});

test("answer on a session with no conversation sends nothing and resolves false", async () => {
  const { clients, inbox } = fakeClients();
  const sent = await answer(clients, sessionRow, null, 1);
  assert.equal(sent, false);
  assert.equal(inbox.messages.length, 0);
});

test("answer on a session with no open request sends nothing and resolves false", async () => {
  const { clients, inbox } = fakeClients();
  const noRequest: Conversation = { ...openConversation, state: create(ConversationStateSchema, {}) };
  const sent = await answer(clients, sessionRow, noRequest, 1);
  assert.equal(sent, false);
  assert.equal(inbox.messages.length, 0);
});

test("answer on a session whose request has no option at the digit's position sends nothing and resolves false", async () => {
  const { clients, inbox } = fakeClients();
  const twoOptions: Conversation = {
    ...openConversation,
    state: create(ConversationStateSchema, {
      request: create(OpenRequestSchema, { id: "req-7", kind: "question", options: ["Yes", "No"] }),
    }),
  };
  const sent = await answer(clients, sessionRow, twoOptions, 3);
  assert.equal(sent, false);
  assert.equal(inbox.messages.length, 0);
});

test("send to a pane sends a send_text message through Inbox.Send, under the prompt id, with the pane id and the text", async () => {
  const fake = new FakeInbox({ panes: { sendText: () => ({}) } });
  const clients = { ...fakeClients().clients, outbox: outboxThrough(fake) };
  const outcome = await send(clients, paneRow, "keep going", "prompt-2");
  assert.deepEqual(outcome, { queued: false, id: "prompt-2" });
  assert.equal(fake.messages.length, 1);
  assert.equal(fake.messages[0].id, "prompt-2");
  const body = fake.messages[0].body;
  assert.ok(body.case === "sendText", "the message is a send_text");
  assert.deepEqual(toJson(SendTextRequestSchema, body.value), { pane: "%3", host: "box", text: "keep going" });
});

test("send to a session sends a say through Inbox.Send, under the given prompt id, with the session id, the text and the prompt id", async () => {
  const fake = new FakeInbox({ control: { say: () => ({}) } });
  const clients = { ...fakeClients().clients, outbox: outboxThrough(fake) };
  const outcome = await send(clients, sessionRow, "keep going", "prompt-1");
  assert.deepEqual(outcome, { queued: false, id: "prompt-1" });
  assert.equal(fake.messages.length, 1);
  assert.equal(fake.messages[0].id, "prompt-1");
  const body = fake.messages[0].body;
  assert.ok(body.case === "say", "the message is a say");
  assert.deepEqual(toJson(SayRequestSchema, body.value), { id: "s1", text: "keep going", promptId: "prompt-1" });
});

test("pullQueued on a pane returns the text Panes.PullQueued took back", async () => {
  const { clients, calls } = fakeClients();
  const text = await pullQueued(clients, paneRow);
  assert.equal(text, "queued");
  assert.equal(calls.length, 1);
  assert.equal(calls[0].path, pullPath);
  assert.deepEqual(calls[0].body, { pane: "%3", host: "box" });
});

test("pullQueued on a session resolves empty and sends nothing", async () => {
  const { clients, calls } = fakeClients();
  const text = await pullQueued(clients, sessionRow);
  assert.equal(text, "");
  assert.equal(calls.length, 0);
});

test("withdraw on a session calls Control.Withdraw with every held message and resolves their texts in order", async () => {
  const { clients, calls } = fakeClients(() => okJSON({ texts: ["first", "second"] }));
  const texts = await withdraw(clients, sessionRow);
  assert.deepEqual(texts, [], "a session resolves none");
  assert.equal(calls.length, 0, "a session makes no withdraw call: interrupt takes its queued messages back");
});

test("withdraw on a session with nothing held resolves no texts", async () => {
  const { clients } = fakeClients(() => okJSON({}));
  assert.deepEqual(await withdraw(clients, sessionRow), []);
});

test("withdraw on a pane resolves its pulled text as one message, and none when the pull is empty", async () => {
  const { clients, calls } = fakeClients();
  assert.deepEqual(await withdraw(clients, paneRow), ["queued"]);
  assert.equal(calls[0].path, pullPath);
  assert.deepEqual(calls[0].body, { pane: "%3", host: "box" });
  const empty = fakeClients(() => okJSON({ text: "" }));
  assert.deepEqual(await withdraw(empty.clients, paneRow), []);
});

test("interrupt on a session calls Control.Interrupt with the session id", async () => {
  const { clients, calls } = fakeClients(() => okJSON({ texts: ["first", "second"] }));
  assert.deepEqual(await interrupt(clients, sessionRow), ["first", "second"], "the texts it cancelled, in order");
  assert.equal(calls.length, 1);
  assert.equal(calls[0].path, "/vada.v1.Control/Interrupt");
  assert.deepEqual(calls[0].body, { id: "s1" });
});

test("interrupt on a pane sends the Escape key to it through Inbox.Send, and no question is expected", async () => {
  const { clients, calls, inbox } = fakeClients();
  assert.deepEqual(await interrupt(clients, paneRow), [], "the Escape key cancels no texts");
  assert.equal(calls.length, 0, "no call reaches the fetch: the key is sent by Inbox.Send");
  assert.deepEqual(carried(inbox.messages, "sendKeys"), [{ pane: "%3", host: "box", keys: ["Escape"] }]);
});

test("a failed call rejects and is not repeated", async () => {
  const { clients, inbox } = fakeClients();
  inbox.refuseNext(new ConnectError("boom", Code.Internal));
  await assert.rejects(send(clients, paneRow, "keep going", "unused-for-panes"));
  assert.equal(inbox.messages.length, 1, "the failed Inbox.Send was made once");
});

test("newPromptId returns a fresh UUID each time", () => {
  const uuid = /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/;
  const first = newPromptId();
  const second = newPromptId();
  assert.match(first, uuid);
  assert.match(second, uuid);
  assert.notEqual(first, second);
});

// nineOptions is a headless session's open request with nine options, each named for its position.
const nineOptions: Conversation = {
  ...openConversation,
  state: create(ConversationStateSchema, {
    request: create(OpenRequestSchema, {
      id: "req-7",
      kind: "question",
      question: "Proceed?",
      options: ["one", "two", "three", "four", "five", "six", "seven", "eight", "nine"],
    }),
  }),
};

const paneTarget = { kind: "pane" as const, id: "%3", host: "box", questionHash: "qh-1", changed: 40 };
const headlessTarget = { kind: "headless" as const, id: "s1", requestId: "req-7", options: ["Yes", "No", "Maybe"] };

// refusal is the reply of a call the server refuses with failed_precondition and message.
function refusal(message: string): Response {
  return new Response(JSON.stringify({ code: "failed_precondition", message }), {
    status: 400,
    headers: { "content-type": "application/json" },
  });
}

// ninePane is a waiting pane whose AskUserQuestion offers nine options.
const ninePane: Row = {
  ...paneRow,
  question: JSON.stringify({
    questions: [{ question: "Which?", options: ["one", "two", "three", "four", "five", "six", "seven", "eight", "nine"].map((label) => ({ label })) }],
  }),
};

test("AskAnswer: each digit 1-9 on a waiting pane sends its own key with the row's question hash", async () => {
  const { clients, inbox } = fakeClients();
  const digits = [1, 2, 3, 4, 5, 6, 7, 8, 9];
  for (const digit of digits) {
    assert.equal(await answer(clients, ninePane, null, digit), true, `digit ${digit} is sent`);
  }
  assert.deepEqual(
    carried(inbox.messages, "sendKeys"),
    digits.map((digit) => ({ pane: "%3", host: "box", keys: [String(digit)], expectQuestion: "qh-1" })),
  );
});

test("AskAnswer: each digit 1-9 on a headless session sends the option at its position with the request id", async () => {
  const { clients, inbox } = fakeClients();
  const digits = [1, 2, 3, 4, 5, 6, 7, 8, 9];
  for (const digit of digits) {
    assert.equal(await answer(clients, sessionRow, nineOptions, digit), true, `digit ${digit} is sent`);
  }
  assert.deepEqual(
    carried(inbox.messages, "answer"),
    ["one", "two", "three", "four", "five", "six", "seven", "eight", "nine"].map((option) => ({
      id: "s1",
      requestId: "req-7",
      answer: option,
    })),
  );
});

test("AskAnswer: a digit past nine sends nothing to a waiting pane and resolves false", async () => {
  const { clients, inbox } = fakeClients();
  assert.equal(await answer(clients, paneRow, null, 10), false);
  assert.equal(inbox.messages.length, 0);
});

test("AskAnswer: a digit past a pane's last option sends nothing and resolves false", async () => {
  const { clients, inbox } = fakeClients();
  assert.equal(await answer(clients, paneRow, null, 4), false, "Proceed? offers three answers");
  assert.equal(inbox.messages.length, 0);
});

test("AskAnswer: a digit past a session's last option sends nothing and resolves false", async () => {
  const { clients, inbox } = fakeClients();
  assert.equal(await answer(clients, sessionRow, openConversation, 9), false);
  assert.equal(inbox.messages.length, 0);
});

test("AskAnswer: a digit past nine sends nothing to a headless session and resolves false", async () => {
  const { clients, inbox } = fakeClients();
  assert.equal(await answer(clients, sessionRow, nineOptions, 10), false);
  assert.equal(inbox.messages.length, 0);
});

test("NotNow: notNow on a pane sends Control.NotNow with its kind, id, host, question hash and changed, and resolves empty", async () => {
  const { clients, calls } = fakeClients();
  assert.equal(await notNow(clients, paneTarget), "");
  assert.equal(calls.length, 1);
  assert.equal(calls[0].path, "/vada.v1.Control/NotNow");
  assert.deepEqual(calls[0].body, { kind: "pane", id: "%3", host: "box", questionHash: "qh-1", changed: "40" });
});

test("NotNow: notNow on a headless session sends Control.NotNow with its kind, id and request id, and no hash or changed", async () => {
  const { clients, calls } = fakeClients();
  assert.equal(await notNow(clients, headlessTarget), "");
  assert.equal(calls.length, 1);
  assert.equal(calls[0].path, "/vada.v1.Control/NotNow");
  assert.deepEqual(calls[0].body, { kind: "headless", id: "s1", requestId: "req-7" });
});

test("NotNow: bringBack on a pane sends Control.BringBack with its kind, id, host, question hash and changed, and resolves empty", async () => {
  const { clients, calls } = fakeClients();
  assert.equal(await bringBack(clients, paneTarget), "");
  assert.equal(calls.length, 1);
  assert.equal(calls[0].path, "/vada.v1.Control/BringBack");
  assert.deepEqual(calls[0].body, { kind: "pane", id: "%3", host: "box", questionHash: "qh-1", changed: "40" });
});

test("NotNow: bringBack on a headless session sends Control.BringBack with its kind, id and request id, and resolves empty", async () => {
  const { clients, calls } = fakeClients();
  assert.equal(await bringBack(clients, headlessTarget), "");
  assert.equal(calls.length, 1);
  assert.equal(calls[0].path, "/vada.v1.Control/BringBack");
  assert.deepEqual(calls[0].body, { kind: "headless", id: "s1", requestId: "req-7" });
});

test("NotNow: a refused notNow resolves the server's reason", async () => {
  const { clients } = fakeClients(() => refusal("question is closed"));
  assert.equal(await notNow(clients, paneTarget), "question is closed");
});

test("NotNow: a refused bringBack resolves the server's reason", async () => {
  const { clients } = fakeClients(() => refusal("question is not put off"));
  assert.equal(await bringBack(clients, headlessTarget), "question is not put off");
});

test("Decline: decline on a pane sends Control.Decline with its kind, id, host and question hash, and no request id", async () => {
  const { clients, calls } = fakeClients();
  assert.equal(await decline(clients, paneTarget), "");
  assert.equal(calls.length, 1);
  assert.equal(calls[0].path, "/vada.v1.Control/Decline");
  assert.deepEqual(calls[0].body, { id: "%3", kind: "pane", host: "box", questionHash: "qh-1" });
});

test("Decline: decline on a headless session sends Control.Decline with its kind, id and request id", async () => {
  const { clients, calls } = fakeClients();
  assert.equal(await decline(clients, headlessTarget), "");
  assert.equal(calls.length, 1);
  assert.equal(calls[0].path, "/vada.v1.Control/Decline");
  assert.deepEqual(calls[0].body, { id: "s1", requestId: "req-7", kind: "headless" });
});

test("Decline: a refused decline resolves the server's reason", async () => {
  const { clients } = fakeClients(() => refusal("request is not open"));
  assert.equal(await decline(clients, headlessTarget), "request is not open");
});

test("Propose: propose sends Picker.Propose with the prompt text and resolves the proposals in the server's order", async () => {
  const { clients, calls } = fakeClients(() =>
    okJSON({
      proposals: [
        { host: "halyard", dir: "/work/api" },
        { host: "dock", dir: "/work/web" },
      ],
    }),
  );
  const proposals = await propose(clients, "fix the flaky api test");
  assert.equal(calls.length, 1);
  assert.equal(calls[0].path, "/vada.v1.Picker/Propose");
  assert.deepEqual(calls[0].body, { text: "fix the flaky api test" });
  assert.deepEqual(
    proposals.map((proposal) => [proposal.host, proposal.dir]),
    [
      ["halyard", "/work/api"],
      ["dock", "/work/web"],
    ],
  );
});

test("Start: start sends the host it is given as Control.Start's host, with the folder, the message and the id", async () => {
  const { clients, calls } = fakeClients(() => okJSON({ id: "sess-1" }));
  const session = await start(clients, "/work/api", "fix it", "0123456789abcdef0123456789abcdef", "dock");
  assert.equal(session, "sess-1");
  assert.equal(calls.length, 1);
  assert.equal(calls[0].path, "/vada.v1.Control/Start");
  assert.deepEqual(calls[0].body, {
    dir: "/work/api",
    prompt: "fix it",
    id: "0123456789abcdef0123456789abcdef",
    host: "dock",
  });
});

test("Start: start given the empty host sends no host, which Control.Start reads as the controller's", async () => {
  const { clients, calls } = fakeClients(() => okJSON({ id: "sess-2" }));
  await start(clients, "/work/api", "fix it", "0123456789abcdef0123456789abcdef", "");
  assert.equal(calls.length, 1);
  assert.deepEqual(calls[0].body, {
    dir: "/work/api",
    prompt: "fix it",
    id: "0123456789abcdef0123456789abcdef",
  });
});

test("Field pane actions carry the durable recipient and refuse changed or missing bindings", async () => {
  const {clients,calls} = fakeClients();
  const inbox = new FakeInbox({panes:{sendText:() => ({}),sendKeys:() => ({})}});
  clients.outbox = outboxThrough(inbox);
  const row = {...paneRow,archiveId:"original",expectedSession:"original"};
  await send(clients,row,"draft","prompt");
  await answer(clients,row,null,2);
  await interrupt(clients,row);
  await pullQueued(clients,row);
  await markSeen(clients,row);
  const target = {pane:"%3",host:"box",expectedSession:"original"};
  assert.deepEqual(carried(inbox.messages,"sendText"),[{...target,text:"draft"}]);
  assert.deepEqual(carried(inbox.messages,"sendKeys"),[
    {...target,keys:["2"],expectQuestion:"qh-1"},{...target,keys:["Escape"]},
  ]);
  assert.deepEqual(calls.map(call => call.body),[target,target]);
  const reused = {...row,archiveId:"other"};
  await assert.rejects(interrupt(clients,reused));
  await assert.rejects(markSeen(clients,{...row,archiveId:""}));
  await assert.rejects(send(clients,{...reused,expectedSession:"other"},"draft","prompt"));
  assert.equal(inbox.messages.length,3);
  assert.equal(calls.length,2);
});
