// The fixture slices of the ask-* pages: each Ask scenario as the fixture transport answers it. Each is the sample
// slices with the one pane the scenario is about set to the facts the scenario gives, or with the procedure it is about
// held or failed, and nothing else changed. The sample slices are never written to.

import { create } from "@bufbuild/protobuf";

import {
  ConversationItemSchema,
  ConversationStateSchema,
  HeadlessSessionSchema,
  OpenRequestSchema,
  SessionsWatchConversationResponseSchema,
  type ListHeadlessResponse,
  type Pane,
  type SessionsWatchConversationResponse,
  WatchConversationResponseSchema,
  type WatchConversationResponse,
} from "../gen/orrery/v1/orrery_pb";
import { at } from "./clock";
import { mergeSession } from "./dock";
import { call, reply } from "./panes";
import { type Slices, sampleSlices } from "./slices";

const sample = sampleSlices;

// must returns value, or throws naming what the sample slices do not hold.
function must<T>(value: T | undefined, what: string): T {
  if (value === undefined) {
    throw new Error(`fixtures: no ${what}`);
  }
  return value;
}

// withPane is the sample slices with pane id's list entry and the pane its stream holds set to change of it.
function withPane(id: string, change: (pane: Pane) => Pane): Slices {
  const listed = must(
    sample.panes.panes.find((pane) => pane.id === id),
    `pane ${id}`,
  );
  const pane = change(listed);
  const stream = must(sample.paneStreams.get(id), `pane ${id} stream`);
  const state = must(stream.state, `pane ${id} state`);
  return {
    ...sample,
    panes: { ...sample.panes, panes: sample.panes.panes.map((entry) => (entry.id === id ? pane : entry)) },
    paneStreams: new Map<string, WatchConversationResponse>([
      ...sample.paneStreams,
      [id, { ...stream, state: { ...state, pane } }],
    ]),
  };
}

// askUser is a pane's stored question as an AskUserQuestion value: each question with its options.
function askUser(...questions: { question: string; options: { label: string; description: string }[] }[]): string {
  return JSON.stringify({ questions });
}

// The options of tidepool's question on pane %12.
const beaconOptions = [
  { label: "One query per week", description: "Join keepers in the week query. Smallest change; touches `query.go` only." },
  { label: "Cache keepers for the request", description: "Keeps the row code as it is. Adds a per-request map." },
  { label: "Paginate the page", description: "Twenty shifts a page. Changes what the harbour office sees." },
];

// The two further options of ask-many.
const manyOptions = [
  ...beaconOptions,
  { label: "Precompute the week nightly", description: "Fast reads; the page can be a day stale." },
  { label: "Leave it", description: "Forty shifts is rare. Close this out." },
];

// The question commonframe's session asks in ask-stale and ask-later.
const fleetQuestion =
  "The AWS fleet won’t launch: the budget pace check puts November spend ahead of today’s line. How should the tests run?";

// The stale question's options, asked by commonframe.
const staleOptions = [
  { label: "Raise the budget line by $100", description: "Covers the remaining three runs." },
  { label: "Raise it by $50", description: "Covers this run and some of the next." },
  { label: "Wait for the 14th", description: "No spend. Nothing runs until the line catches up." },
];

// ask-many's second question. Only its presence matters, since the Ask draws the first question.
const secondQuestion = { question: "Put the fix behind a flag?", options: [{ label: "Yes", description: "" }, { label: "No", description: "" }] };

// The Bash permission ask-permission asks: git push with a lease.
const pushPermission = JSON.stringify({
  tool: "Bash",
  input: { command: "git push origin rota-export --force-with-lease" },
});

// inboxSend is the procedure an answer to a pane's or a session's question is sent as: the page's outbox sends it through
// Inbox.Send.
const inboxSend = "orrery.v1.Inbox/Send";

// answeredFrame is tidepool's next frame once its answer is sent: the question is gone, and the session works on an Edit.
const beaconPane = must(sample.panes.panes.find((pane) => pane.id === "%12"), "pane %12");
const answeredFrame = create(WatchConversationResponseSchema, {
  transcript: "%12.jsonl",
  seq: 2n,
  items: call(6, at("@14:38"), "Edit", "internal/roster/query.go", null),
  state: {
    pane: {
      ...beaconPane,
      state: "working",
      changed: at("@14:38"),
      question: "",
      questionHash: "",
      tool: JSON.stringify({ id: "toolu_6", name: "Edit", input: "internal/roster/query.go", start: Number(at("@14:38")) }),
    },
    context: { tokens: 640000n, window: 1000000n },
  },
});

// askLater is ask-later's session: Merging main into the story-out client branch, whose question was asked five days ago and
// is put off.
function askLater(): Slices {
  const session = create(HeadlessSessionSchema, {
    id: mergeSession,
    dir: "/home/owner/code/commonframe",
    label: "Merging main into the story-out client branch",
    headline: "Merging main into the story-out client branch",
    state: "waiting",
    changed: at("@-5d 14:41"),
    seen: at("@-5d 14:42"),
    summary: "",
    question: "",
    newestReply: at("@-5d 14:41"),
    putOff: true,
  });
  const headless: ListHeadlessResponse = {
    ...sample.headless,
    sessions: [...sample.headless.sessions, session],
  };
  const stream = create(SessionsWatchConversationResponseSchema, {
    transcript: `${mergeSession}.jsonl`,
    seq: 1n,
    reset: true,
    items: [
      create(
        ConversationItemSchema,
        reply(at("@-5d 14:41"), "No fleet boxes are running at all, so the likely blocker is the budget pace check."),
      ),
    ],
    state: create(ConversationStateSchema, {
      session,
      request: create(OpenRequestSchema, {
        id: "req-merge",
        kind: "question",
        question: fleetQuestion,
        options: ["Raise the budget line by $100", "Run the tests locally"],
        putOff: true,
      }),
    }),
  });
  return {
    ...sample,
    headless,
    sessionStreams: new Map<string, SessionsWatchConversationResponse>([...sample.sessionStreams, [mergeSession, stream]]),
  };
}

// askSlices holds each Ask page's slices, by its scenario id. ask-session is the sample beacon, and ask-decline draws the
// same question, so neither has slices of its own.
export const askSlices = {
  "ask-answered": { ...sample, keysThen: new Map([["%12", answeredFrame]]) },
  "ask-permission": withPane("%12", (pane) => ({ ...pane, question: pushPermission })),
  "ask-many": withPane("%12", (pane) => ({
    ...pane,
    question: askUser({ question: "Which fix should I make?", options: manyOptions }, secondQuestion),
  })),
  "ask-sending": { ...sample, hold: new Set([inboxSend]) },
  "ask-error": { ...sample, fail: new Set([inboxSend]) },
  "ask-later": askLater(),
  "ask-stale": withPane("%21", (pane) => ({
    ...pane,
    orreryId: "sess-stale-21",
    question: askUser({
      question: fleetQuestion,
      options: staleOptions,
    }),
  })),
  "ask-unanswerable": withPane("%12", (pane) => ({
    ...pane,
    question: askUser({ question: "Paste the harbour office’s API token so I can test the alert end to end.", options: [] }),
  })),
};
