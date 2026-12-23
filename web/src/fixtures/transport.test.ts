import assert from "node:assert/strict";
import { test, type TestContext } from "node:test";

import { create, equals, toJson } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { type ComponentChild, h, render } from "preact";
import { act } from "preact/test-utils";

import { App, Page } from "../app.stories";
import { PageStory } from "../catalog/pagestory";
import { storyName } from "../catalog/story";
import type { Address } from "../router";
import { InboxAckResponseSchema, ReceiptState } from "../gen/orrery/v1/inbox_pb";
import {
  AskResponseSchema,
  HostStatusResponseSchema,
  PanesListResponseSchema,
  SayRequestSchema,
  SessionsWatchConversationResponseSchema,
  WatchConversationResponseSchema,
} from "../gen/orrery/v1/orrery_pb";
import type { OutboxBody } from "../outbox";
import { mockTimers } from "../testclock";
import { assertNone, installTestDom, removeTestDom, teardownOnce } from "../testdom";
import { turn, until } from "../testwait";
import { at } from "./clock";
import { warmupSession } from "./dock";
import { sampleSlices } from "./slices";
import { createFixtureTransport } from "./transport";

// wideWidth is the window width the stories draw at unless one names its own. It is past the 760px the wide layout starts
// at, so the inbox is expanded or collapsed as its state has it, not stacked under the page.
const wideWidth = 1280;

// phoneWidth is a phone's width: under 760px the page is stacked.
const phoneWidth = 412;

const inbox: Address = { view: "inbox", entry: null };

// refusal resolves to the Connect error a call rejects with, and fails the test when the call is answered.
async function refusal(call: Promise<unknown>): Promise<ConnectError> {
  try {
    await call;
  } catch (error) {
    return ConnectError.from(error);
  }
  assert.fail("the call was answered, not refused");
}

// listView is the view the rows list draws, from its data-list attribute, or null before the list is drawn.
function listView(root: HTMLElement): string | null {
  return root.querySelector(".inbox-rows")?.getAttribute("data-list") ?? null;
}

// inboxState is the state the inbox is drawn in, from the panes' data-inbox attribute.
function inboxState(root: HTMLElement): string | null {
  return root.querySelector(".panes")?.getAttribute("data-inbox") ?? null;
}

// The opening prompt of pane %12 and a fragment of pane %11's unfinished reply. %11's fragment is drawn only when %11's
// conversation is.
const beaconPrompt = "Why is the roster page slow for weeks with more than forty shifts?";
const lampFragment = "Full jitter is in";

// replyFocused is whether a reply box holds the focus, as an opening by a click leaves it.
function replyFocused(root: HTMLElement): boolean {
  return root.ownerDocument.activeElement?.closest(".reply") != null;
}

// inboxHome is Page/inbox-home: the inbox rows, with the inbox expanded beside the cursor's reader, which is not pane
// %11's, and no reply box focused, since no row was opened by a click.
function inboxHome(root: HTMLElement): boolean {
  return (
    listView(root) === "inbox" &&
    inboxState(root) === "expanded" &&
    !(root.textContent ?? "").includes(lampFragment) &&
    !(root.textContent ?? "").includes(beaconPrompt) && replyFocused(root)
  );
}

// convoWorking is Page/convo-working: the inbox expanded beside the reader of pane %11, as its address opens it.
function convoWorking(root: HTMLElement): boolean {
  return inboxState(root) === "expanded" && (root.textContent ?? "").includes(lampFragment);
}

// askSession is Page/ask-session: the inbox expanded beside the reader of pane %12, which a click on its row opened into
// its reply box.
function askSession(root: HTMLElement): boolean {
  return inboxState(root) === "expanded" && (root.textContent ?? "").includes(beaconPrompt) && replyFocused(root);
}

// askOf is the Ask the page draws, or null when none is drawn. The answered and settled lines are not Asks.
function askOf(root: HTMLElement): HTMLElement | null {
  return root.querySelector<HTMLElement>("section.ask");
}

// askText is the text of the element of the Ask that selector names, or null when the Ask or that element is not drawn.
function askText(root: HTMLElement, selector: string): string | null {
  return askOf(root)?.querySelector(selector)?.textContent ?? null;
}

// optionNames is the name of each option the Ask draws, in order.
function optionNames(root: HTMLElement): string[] {
  return [...(askOf(root)?.querySelectorAll(".opts .opt .nm") ?? [])].map((name) => name.textContent ?? "");
}

// heldRunningTitle is the title of the running thing held open as a card set into the buoy session, or ""
// when none is held.
function heldRunningTitle(root: HTMLElement): string {
  return root.querySelector("article.held-card .held-title")?.textContent ?? "";
}

// dockRunning is Page/dock-running: the buoy session's first sub-agent is held open as a card, its line lit.
function dockRunning(root: HTMLElement): boolean {
  return (
    heldRunningTitle(root) === "Explore · Map the buoy feed formats" &&
    root.querySelector('.activity-line.on[data-type="agent"]') !== null
  );
}

// dockBackground is Page/dock-background: the buoy session's shell left running is held open as a card, its line lit.
function dockBackground(root: HTMLElement): boolean {
  return (
    heldRunningTitle(root) === "shell · just serve --port 8710" &&
    root.querySelector('.activity-line.on[data-type="shell"]') !== null
  );
}

// The words of the New session stories, which the finder asks for, and the ask failure the 90-second story draws.
const rosterWords = "roster page tidepool";
const askFailure = "The search did not finish: the server did not answer in 90 seconds.";

// newPanel is New session's panel, or null when it is not open.
function newPanel(root: HTMLElement): HTMLElement | null {
  return root.querySelector<HTMLElement>('[role="dialog"][aria-label="New session"]');
}

// fieldText is the text in New session's field, or null when the panel is not open.
function fieldText(root: HTMLElement): string | null {
  return newPanel(root)?.querySelector<HTMLInputElement>('input[aria-label="New session"]')?.value ?? null;
}

// starterFolder is the folder in the Starter's Folder field, or null when the Starter is not open.
function starterFolder(root: HTMLElement): string | null {
  return (
    root.querySelector<HTMLInputElement>('[role="dialog"][aria-label="Start a session"] input[aria-label="Folder"]')
      ?.value ?? null
  );
}

// assertNoFailure fails unless the story drew no failure element, so no call it made was refused.
function assertNoFailure(root: HTMLElement): void {
  assertNone(root.querySelector("[data-story-failure]"), "the story drew a failure element");
}

// settle waits until check holds, one turn at a time inside act, so the renders and effects it lets through are applied.
function settle(signal: AbortSignal, check: () => boolean, what: string): Promise<void> {
  return until(signal, check, what, { step: () => act(turn) });
}

// withPage mounts story into a fresh DOM at width, the wide width when none is given, waits until drawn holds on its root,
// then runs check. prepare runs once the fresh DOM is the global one, before the story mounts. The story is unmounted and
// its DOM removed when the test ends, or as soon as the test's signal aborts. The test must call mockTimers first.
async function withPage(
  t: TestContext,
  story: () => ComponentChild,
  drawn: (root: HTMLElement) => boolean,
  check: (root: HTMLElement) => void,
  width = wideWidth,
  prepare: () => void = () => {},
): Promise<void> {
  const window = installTestDom();
  window.innerWidth = width;
  prepare();
  const root = document.createElement("div");
  document.body.append(root);
  const teardown = teardownOnce(t.signal, async () => {
    await act(() => {
      render(null, root);
    });
    root.remove();
    await removeTestDom(window);
  });
  try {
    await act(() => {
      render(story(), root);
    });
    await settle(t.signal, () => drawn(root), "the story's page");
    check(root);
  } finally {
    await teardown();
  }
}

// withStory is withPage for a story whose first load has answered: drawn holds only once PageStory marks its root
// loaded, so the check sees the rows the fixtures answer with, not the empty list drawn before the load.
function withStory(
  t: TestContext,
  story: () => ComponentChild,
  drawn: (root: HTMLElement) => boolean,
  check: (root: HTMLElement) => void,
  width = wideWidth,
  prepare: () => void = () => {},
): Promise<void> {
  return withPage(t, story, (root) => root.querySelector("[data-loaded]") !== null && drawn(root), check, width, prepare);
}

test("FixtureTransport answers Panes.List and Host.Status from the slices", async () => {
  const fixture = createFixtureTransport();
  const panes = await fixture.clients.panes.list({});
  assert.ok(equals(PanesListResponseSchema, panes, sampleSlices.panes), "Panes.List answers the pane list");
  const host = await fixture.clients.host.status({});
  assert.ok(equals(HostStatusResponseSchema, host, sampleSlices.host), "Host.Status answers the host");
  assert.deepEqual([...fixture.unserved], [], "no call of these was refused");
});

// sayBody is the say body the page sends a session's message in, under the prompt id given.
function sayBody(text: string, promptId: string): OutboxBody {
  return { case: "say", value: create(SayRequestSchema, { id: "fixture-new-session", text, promptId }) };
}

test("FixtureTransport absorbs a say the page sends through Inbox.Send when the slices set no say: its receipt is sent, and records no call", async () => {
  const fixture = createFixtureTransport();
  const { receipt } = await fixture.clients.outbox.send(sayBody("hello", "prompt-1"), "prompt-1");
  assert.equal(receipt.state, ReceiptState.SENT, "the receipt is sent");
  assert.equal(receipt.queued, false, "nothing is queued");
  assert.deepEqual([...fixture.unserved], [], "the write is not recorded");
});

test("FixtureTransport refuses a say the page sends through Inbox.Send with FailedPrecondition when the slices say refused, and records no call", async () => {
  const fixture = createFixtureTransport({ ...sampleSlices, say: "refused" });
  const error = await refusal(fixture.clients.outbox.send(sayBody("hello", "prompt-1"), "prompt-1"));
  assert.equal(error.code, Code.FailedPrecondition);
  assert.equal(error.rawMessage, "the session is not taking messages");
  assert.deepEqual([...fixture.unserved], [], "a refused write is no unserved call");
});

test("FixtureTransport fails a say the page sends through Inbox.Send with Unavailable when the slices say unanswered, and records no call", async () => {
  const fixture = createFixtureTransport({ ...sampleSlices, say: "unanswered" });
  const error = await refusal(fixture.clients.outbox.send(sayBody("hello", "prompt-1"), "prompt-1"));
  assert.equal(error.code, Code.Unavailable);
  assert.equal(error.rawMessage, "no answer");
  assert.deepEqual([...fixture.unserved], [], "an unanswered write is no unserved call");
});

test("FixtureTransport records an unserved Picker call, tells each listener until it unregisters, and fails Unimplemented", async () => {
  const fixture = createFixtureTransport();
  const heard: string[] = [];
  const stop = fixture.onUnserved((procedure) => heard.push(procedure));
  const error = await refusal(fixture.clients.picker.ask({}));
  assert.equal(error.code, Code.Unimplemented);
  assert.deepEqual([...fixture.unserved], ["orrery.v1.Picker/Ask"], "the call is recorded by its procedure");
  assert.deepEqual(heard, ["orrery.v1.Picker/Ask"], "the listener is told of it");
  stop();
  await refusal(fixture.clients.picker.run({}));
  assert.deepEqual(heard, ["orrery.v1.Picker/Ask"], "a listener that unregistered hears no more");
});

test("FixtureTransport answers Picker.Ask from its slice for the words, and refuses words with no slice", async () => {
  const jump = { token: "tok-jump", kind: "jump", dir: "/work/api", pane: "%3", label: "auth refactor", note: "waiting on you", prompt: false };
  const fixture = createFixtureTransport({ ...sampleSlices, asks: new Map([["auth", { rows: [jump] }]]) });
  const reply = await fixture.clients.picker.ask({ text: "auth" });
  assert.ok(equals(AskResponseSchema, reply, create(AskResponseSchema, { rows: [jump] })), "Picker.Ask answers the slice's rows");
  assert.deepEqual([...fixture.unserved], [], "the answered call is no refused call");
  const error = await refusal(fixture.clients.picker.ask({ text: "harbour pilot" }));
  assert.equal(error.code, Code.Unimplemented);
  assert.deepEqual([...fixture.unserved], ["orrery.v1.Picker/Ask"], "words with no slice are refused and recorded");
});

test("FixtureTransport holds a Picker.Ask its slice holds open until the call aborts, and the abort ends it", async () => {
  const fixture = createFixtureTransport({ ...sampleSlices, asks: new Map([["roster page tidepool", { held: true }]]) });
  const controller = new AbortController();
  const call = fixture.clients.picker.ask({ text: "roster page tidepool" }, { signal: controller.signal });
  assert.equal(await Promise.race([call.then(() => "answered", () => "failed"), turn().then(() => "held")]), "held", "the call is not answered");
  controller.abort();
  const error = await refusal(call);
  assert.equal(error.code, Code.Canceled, "the abort ends the call");
  assert.deepEqual([...fixture.unserved], [], "a held call is no refused call");
});

test("FixtureTransport fails a Picker.Ask its slice holds a failure for with that code, and records no refusal", async () => {
  const fixture = createFixtureTransport({
    ...sampleSlices,
    asks: new Map([["roster page tidepool", { failure: Code.DeadlineExceeded }]]),
  });
  const error = await refusal(fixture.clients.picker.ask({ text: "roster page tidepool" }));
  assert.equal(error.code, Code.DeadlineExceeded);
  assert.deepEqual([...fixture.unserved], [], "a failure from the slice is no refused call");
});

test("FixtureTransport fails a procedure its slices name with Unavailable, records no refusal, and serves the others", async () => {
  const fixture = createFixtureTransport({ ...sampleSlices, fail: new Set(["orrery.v1.Panes/List"]) });
  const error = await refusal(fixture.clients.panes.list({}));
  assert.equal(error.code, Code.Unavailable);
  assert.deepEqual([...fixture.unserved], [], "a failure is no refused call");
  const host = await fixture.clients.host.status({});
  assert.ok(equals(HostStatusResponseSchema, host, sampleSlices.host), "the other procedures are answered as before");
});

test("FixtureTransport holds a procedure its slices name until its call aborts, and the abort ends the call", async () => {
  const fixture = createFixtureTransport({ ...sampleSlices, hold: new Set(["orrery.v1.Host/Status"]) });
  const controller = new AbortController();
  const call = fixture.clients.host.status({}, { signal: controller.signal });
  assert.equal(await Promise.race([call.then(() => "answered", () => "failed"), turn().then(() => "held")]), "held", "the call is not answered");
  controller.abort();
  const error = await refusal(call);
  assert.equal(error.code, Code.Canceled, "the abort ends the call");
  assert.deepEqual([...fixture.unserved], [], "a held call is no refused call");
});

test("FixtureTransport: a pane stream sends its frame and holds open, a reconnect gets no frame, and an abort ends the wait", async () => {
  const fixture = createFixtureTransport();
  const first = new AbortController();
  const frames = fixture.clients.panes.watchConversation({ pane: "%11", host: "halyard" }, { signal: first.signal })[Symbol.asyncIterator]();
  const frame = await frames.next();
  assert.ok(!frame.done, "the stream sends its frame");
  const wanted = sampleSlices.paneStreams.get("%11");
  assert.ok(wanted !== undefined && equals(WatchConversationResponseSchema, frame.value, wanted), "the frame is pane %11's");
  const after = frames.next();
  assert.equal(await Promise.race([after.then(() => "sent"), turn().then(() => "held")]), "held", "the stream sends no more");

  // A reconnect names a transcript, so it gets no frame, and it holds open until its own call aborts.
  const reconnect = new AbortController();
  const again = fixture.clients.panes
    .watchConversation({ pane: "%11", host: "halyard", transcript: "%11.jsonl" }, { signal: reconnect.signal })
    [Symbol.asyncIterator]();
  const reconnected = again.next();
  assert.equal(await Promise.race([reconnected.then(() => "sent"), turn().then(() => "held")]), "held", "a reconnect sends no frame");

  first.abort();
  assert.equal(await after.then(() => "ended", () => "aborted"), "aborted", "the abort ends the wait");
  reconnect.abort();
  assert.equal(await reconnected.then(() => "ended", () => "aborted"), "aborted", "the reconnect's abort ends its wait");
});

test("FixtureTransport answers Control.Interrupt with the texts the slices give, in order, and records no call", async () => {
  const fixture = createFixtureTransport({ ...sampleSlices, interrupt: { texts: ["first", "second"] } });
  const answer = await fixture.clients.control.interrupt({ id: warmupSession });
  assert.deepEqual(answer.texts, ["first", "second"], "the texts come back in order");
  assert.deepEqual([...fixture.unserved], [], "the interrupt is not recorded as unserved");
});

test("FixtureTransport absorbs Control.Interrupt when the slices set no interrupt: it answers no texts, and an open session stream sends no more", async () => {
  const fixture = createFixtureTransport();
  const stream = new AbortController();
  const frames = fixture.clients.sessions
    .watchConversation({ id: warmupSession }, { signal: stream.signal })
    [Symbol.asyncIterator]();
  const frame = await frames.next();
  assert.ok(!frame.done, "the stream sends its frame");
  const after = frames.next();
  const answer = await fixture.clients.control.interrupt({ id: warmupSession });
  assert.deepEqual(answer.texts, [], "the interrupt answers no texts");
  assert.equal(await Promise.race([after.then(() => "sent"), turn().then(() => "held")]), "held", "the stream sends no more");
  assert.deepEqual([...fixture.unserved], [], "the interrupt is not recorded as unserved");

  stream.abort();
  assert.equal(await after.then(() => "ended", () => "aborted"), "aborted", "the abort ends the wait");
});

test("FixtureTransport: an open session stream sends the interrupt's then frame once Interrupt is called, and an abort still ends it", async () => {
  const then = create(SessionsWatchConversationResponseSchema, { transcript: `${warmupSession}.jsonl`, seq: 2n });
  const fixture = createFixtureTransport({ ...sampleSlices, interrupt: { texts: [], then } });
  const stream = new AbortController();
  const frames = fixture.clients.sessions
    .watchConversation({ id: warmupSession }, { signal: stream.signal })
    [Symbol.asyncIterator]();
  const frame = await frames.next();
  assert.ok(!frame.done, "the stream sends its frame");
  const wanted = sampleSlices.sessionStreams.get(warmupSession);
  assert.ok(wanted !== undefined && equals(SessionsWatchConversationResponseSchema, frame.value, wanted), "the frame is the session's");

  const next = frames.next();
  assert.equal(await Promise.race([next.then(() => "sent"), turn().then(() => "held")]), "held", "the stream sends nothing before the interrupt");
  await fixture.clients.control.interrupt({ id: warmupSession });
  const sent = await next;
  assert.ok(!sent.done && equals(SessionsWatchConversationResponseSchema, sent.value, then), "the interrupt sends the then frame");

  const after = frames.next();
  assert.equal(await Promise.race([after.then(() => "sent"), turn().then(() => "held")]), "held", "the stream sends no more");
  stream.abort();
  assert.equal(await after.then(() => "ended", () => "aborted"), "aborted", "the abort ends the wait");
});

test("FixtureInbox: List answers the open alerts", async () => {
  const fixture = createFixtureTransport();
  const list = await fixture.clients.inbox.list({});
  assert.deepEqual(
    list.alerts.map((alert) => [alert.id, alert.key, alert.title, alert.time, alert.seen]),
    [
      ["n-fixture-6", "session:sess-rota-14", "lighthouse · session sess-rot", at("@14:39"), 0n],
      ["n-fixture-7", "session:sess-beacon-12", "tidepool · session sess-bea", at("@14:41"), 0n],
    ],
    "the two notices the history leaves unread are the open alerts, oldest first",
  );
  assert.deepEqual([...fixture.unserved], [], "the list is not recorded as unserved");
});

test("FixtureInbox: Take sends the alerts and the clears in seq order and stays open", async () => {
  const fixture = createFixtureTransport();
  const stream = new AbortController();
  const items = fixture.clients.inbox.take({ after: 4n }, { signal: stream.signal })[Symbol.asyncIterator]();
  const sent: [bigint, string, string, string][] = [];
  for (let index = 0; index < 12; index++) {
    const next = await items.next();
    assert.ok(!next.done, `item ${index + 1} is sent`);
    const { seq, item } = next.value;
    const id = item.case === "alert" || item.case === "cleared" ? item.value.id : "";
    const reason = item.case === "cleared" ? item.value.reason : "";
    sent.push([seq, item.case ?? "", id, reason]);
  }
  assert.deepEqual(
    sent,
    [
      [5n, "alert", "n-fixture-1", ""],
      [6n, "alert", "n-fixture-2", ""],
      [7n, "alert", "n-fixture-3", ""],
      [8n, "alert", "n-fixture-4", ""],
      [9n, "alert", "n-fixture-5", ""],
      [10n, "alert", "n-fixture-6", ""],
      [11n, "alert", "n-fixture-7", ""],
      [12n, "cleared", "n-fixture-1", "seen"],
      [13n, "cleared", "n-fixture-2", "seen"],
      [14n, "cleared", "n-fixture-3", "seen"],
      [15n, "cleared", "n-fixture-4", "seen"],
      [16n, "cleared", "n-fixture-5", "seen"],
    ],
    "the seven alerts come first, then the five read ones cleared as seen, numbered from the request's after",
  );
  const next = items.next();
  assert.equal(await Promise.race([next.then(() => "sent"), turn().then(() => "held")]), "held", "the stream sends nothing more");
  stream.abort();
  assert.equal(await next.then(() => "ended", () => "aborted"), "aborted", "the abort ends the wait");
  assert.deepEqual([...fixture.unserved], [], "the take is not recorded as unserved");
});

test("FixtureInbox: Ack is absorbed and records no refusal", async () => {
  const fixture = createFixtureTransport();
  const ack = await fixture.clients.inbox.ack({ through: 7n });
  assert.deepEqual(toJson(InboxAckResponseSchema, ack), {}, "Ack answers an empty message");
  assert.deepEqual([...fixture.unserved], [], "the ack is not recorded as unserved");
});

// moonRow is the row key of Moon phase rounding, an archived conversation.
const moonRow = "session:e7c4b2a1-5d9f-4e3a-9b61-2a8f0c4d7e13";

test("FixtureTransport: app/inbox draws the inbox rows, without an archived conversation", (t) => {
  mockTimers(t, ["setTimeout"]);
  return withStory(
    t,
    App.inbox,
    (root) => listView(root) === "inbox",
    (root) => {
      assertNoFailure(root);
      assert.equal(listView(root), "inbox");
      assertNone(root.querySelector(`[data-key="${moonRow}"]`), "Moon phase rounding is archived, so the inbox does not list it");
    },
  );
});

test("FixtureTransport: app/archived draws the archived rows, with the Archived head, and no conversation that is not archived", (t) => {
  mockTimers(t, ["setTimeout"]);
  return withStory(
    t,
    App.archived,
    (root) => listView(root) === "archived" && root.querySelector(`[data-key="${moonRow}"]`) !== null,
    (root) => {
      assertNoFailure(root);
      assert.equal(listView(root), "archived");
      assert.equal(root.querySelector(".inbox-attn .name")?.textContent, "Archived", "the Archived head is drawn");
      assertNone(root.querySelector(`[data-key="session:${warmupSession}"]`), "the warm-up is not archived");
    },
  );
});

test("FixtureTransport: app/session draws the headless session's row as the cursor's row", (t) => {
  mockTimers(t, ["setTimeout"]);
  const cursorRow = '.row.cur[data-key="session:4be0c6d2-8f3a-4c71-9e25-ephemeris001"]';
  return withStory(
    t,
    App.session,
    (root) => root.querySelector(cursorRow) !== null,
    (root) => {
      assertNoFailure(root);
      assert.ok(root.querySelector(cursorRow) !== null, "the headless session is the cursor's row");
    },
  );
});

test("FixtureTransport: app/pane draws pane %13's row as the cursor's row", (t) => {
  mockTimers(t, ["setTimeout"]);
  const cursorRow = '.row.cur[data-key="pane:halyard:%13"]';
  return withStory(
    t,
    App.pane,
    (root) => root.querySelector(cursorRow) !== null,
    (root) => {
      assertNoFailure(root);
      assert.ok(root.querySelector(cursorRow) !== null, "pane %13 is the cursor's row");
    },
  );
});

test("FixtureTransport: page/inbox-home, page/convo-working and page/ask-session each draw their own state, and fail the other two predicates", async (t) => {
  mockTimers(t, ["setTimeout"]);
  const predicates = [
    ["inbox-home", inboxHome],
    ["convo-working", convoWorking],
    ["ask-session", askSession],
  ] as const;
  for (const [state, own] of predicates) {
    await withStory(t, Page[state], own, (root) => {
      assertNoFailure(root);
      for (const [other, predicate] of predicates) {
        assert.equal(predicate(root), other === state, `${state}: the ${other} predicate`);
      }
    });
  }
});

test("FixtureTransport: page/ask-permission draws the Bash permission's command, with its three answers", (t) => {
  mockTimers(t, ["setTimeout"]);
  return withStory(
    t,
    Page["ask-permission"],
    (root) => askText(root, ".q") === "Run this command?",
    (root) => {
      assertNoFailure(root);
      assert.equal(askText(root, "figure.cmd code"), "git push origin rota-export --force-with-lease", "the command is drawn");
      assert.deepEqual(optionNames(root), ["Yes", "Yes, and don’t ask again", "No"], "the three permission answers are drawn");
    },
  );
});

test("FixtureTransport: page/ask-many draws five options, each with its key, and says the question is 1 of 2", (t) => {
  mockTimers(t, ["setTimeout"]);
  return withStory(
    t,
    Page["ask-many"],
    (root) => askText(root, ".head .cut")?.endsWith("question 1 of 2") === true,
    (root) => {
      assertNoFailure(root);
      assert.equal(optionNames(root).length, 5, "all five options are drawn");
      assert.equal(askOf(root)?.querySelectorAll(".opts .opt kbd").length, 0, "no option has a keyboard shortcut");
    },
  );
});

test("FixtureTransport: page/ask-sending holds the picked option, and its foot says sending", (t) => {
  mockTimers(t, ["setTimeout"]);
  return withStory(
    t,
    Page["ask-sending"],
    (root) => askText(root, ".foot .inote") === "sending…",
    (root) => {
      assertNoFailure(root);
      assert.equal(
        askOf(root)?.querySelector(".opt.picked .nm")?.textContent,
        "One query per week",
        "option 1 is held",
      );
      assert.equal(askText(root, ".opt.picked .chip"), null, "the held option is not marked recommended");
    },
  );
});

test("FixtureTransport: page/ask-error keeps the Ask open with the refused-answer note, and holds no option", (t) => {
  mockTimers(t, ["setTimeout"]);
  return withStory(
    t,
    Page["ask-error"],
    (root) =>
      askText(root, ".inote.error")?.includes("Not answered: the question changed before your answer arrived.") === true,
    (root) => {
      assertNoFailure(root);
      assertNone(askOf(root)?.querySelector(".opt.picked"), "no option is held once the answer is refused");
      assert.equal(askText(root, ".foot .inote"), null, "no sending foot is drawn");
    },
  );
});

test("FixtureTransport: page/ask-answered folds the Ask to its answered line once the stream drops the question", (t) => {
  mockTimers(t, ["setTimeout"]);
  return withStory(
    t,
    Page["ask-answered"],
    (root) => root.querySelector(".ask.folded") !== null,
    (root) => {
      assertNoFailure(root);
      const line = root.querySelector(".ask.folded");
      assert.deepEqual(
        [...(line?.children ?? [])].map((part) => part.textContent),
        ["You answered", "One query per week", "· Which fix should I make?"],
        "the line says what was answered, and the question",
      );
      assert.equal(askOf(root), null, "no Ask is drawn open");
    },
  );
});

test("FixtureTransport: page/ask-answered draws the reply, the answered line, then the Edit line", (t) => {
  mockTimers(t, ["setTimeout"]);
  return withStory(
    t,
    Page["ask-answered"],
    (root) => root.querySelector(".ask.folded") !== null,
    (root) => {
      assertNoFailure(root);
      const drawn = [...(root.querySelector(".reader")?.children ?? [])];
      const line = drawn.findIndex((element) => element.matches(".ask.folded"));
      assert.ok(line > 0, "the answered line is drawn after the items");
      assert.ok(
        drawn[line - 1]?.textContent.includes("Each shift row loads its keeper"),
        "the reply that was newest at the press is drawn right before the answered line",
      );
      const edit = drawn.findIndex(
        (element) => element.textContent.includes("Edit") && element.textContent.includes("internal/roster/query.go"),
      );
      assert.ok(edit > line, "the Edit line the stream added is drawn after the answered line");
    },
  );
});

test("FixtureTransport: page/ask-stale says the question has waited five days, and draws Archive this session", (t) => {
  mockTimers(t, ["setTimeout"]);
  return withStory(
    t,
    Page["ask-stale"],
    (root) => askText(root, ".foot .inote") === "Asked 5 days ago and still waiting.",
    (root) => {
      assertNoFailure(root);
      assert.equal(
        askOf(root)?.querySelector(".foot .btn.quiet")?.textContent.includes("Archive this session"),
        true,
        "the archive button is drawn",
      );
      assert.equal(askText(root, ".opts .opt:first-child .chip"), null, "the first option is not marked recommended");
      assert.equal(askOf(root)?.querySelector(".opts .opt:first-child .nm")?.textContent, "Raise the budget line by $100");
    },
  );
});

test("FixtureTransport: page/ask-later draws the whole question under Put off, with Bring it back and its age five days", (t) => {
  mockTimers(t, ["setTimeout"]);
  const question =
    "The AWS fleet won’t launch: the budget pace check puts November spend ahead of today’s line. How should the tests run?";
  return withStory(
    t,
    Page["ask-later"],
    (root) => askText(root, ".lbl") === "Put off",
    (root) => {
      assertNoFailure(root);
      assert.equal(askText(root, ".q"), question, "the whole question is drawn");
      assert.equal(askText(root, ".age"), "· 5d ago", "the age is five days");
      assert.equal(
        askOf(root)?.querySelector(".end")?.textContent.includes("Bring it back"),
        true,
        "Bring it back is drawn",
      );
    },
  );
});

test("FixtureTransport: page/ask-decline opens More, and its menu holds Decline and end the turn", (t) => {
  mockTimers(t, ["setTimeout"]);
  return withStory(
    t,
    Page["ask-decline"],
    (root) => askOf(root)?.querySelector(".menu-item.danger")?.textContent.includes("Decline and end the turn") === true,
    (root) => {
      assertNoFailure(root);
      assert.equal(
        askOf(root)?.querySelector('button[aria-label="More for this question"]')?.getAttribute("aria-expanded"),
        "true",
        "More is open",
      );
    },
  );
});

test("FixtureTransport: page/ask-unanswerable draws the note that the question cannot be answered here, and no option", (t) => {
  mockTimers(t, ["setTimeout"]);
  return withStory(
    t,
    Page["ask-unanswerable"],
    (root) => askText(root, "p.inote") === "This question cannot be answered from here. Reply in words below.",
    (root) => {
      assertNoFailure(root);
      assertNone(askOf(root)?.querySelector(".opts"), "no option is drawn");
    },
  );
});

test("FixtureTransport: page/dock-running holds the session's first sub-agent open as a card", (t) => {
  mockTimers(t, ["setTimeout"]);
  return withStory(
    t,
    Page["dock-running"],
    dockRunning,
    (root) => {
      assertNoFailure(root);
      assert.ok(dockRunning(root), "the sub-agent's card is held, and its line is lit");
    },
  );
});

test("FixtureTransport: page/dock-background holds the session's shell left running open as a card", (t) => {
  mockTimers(t, ["setTimeout"]);
  return withStory(
    t,
    Page["dock-background"],
    dockBackground,
    (root) => {
      assertNoFailure(root);
      assert.ok(dockBackground(root), "the shell's card is held, and its line is lit");
    },
  );
});

test("FixtureTransport: page/convo-notices keeps activity in the bell without covering the conversation", (t) => {
  mockTimers(t, ["setTimeout"]);
  return withStory(
    t,
    Page["convo-notices"],
    (root) => !!root.querySelector('[aria-label="Notices"] .n'),
    (root) => {
      assertNoFailure(root);
      assertNone(root.querySelector(".notices, .notices-more"));
    },
  );
});

test("FixtureTransport: page/inbox-rail draws the inbox collapsed to its rail beside pane %11's reader, with no flyout", (t) => {
  mockTimers(t, ["setTimeout"]);
  return withStory(
    t,
    Page["inbox-rail"],
    (root) => inboxState(root) === "collapsed" && (root.textContent ?? "").includes(lampFragment),
    (root) => {
      assertNoFailure(root);
      assert.ok(root.querySelectorAll("nav.rail.start .rail-tiles .vtile").length > 0, "the rail draws a tile per project");
      assertNone(root.querySelector(".pfly"), "no flyout is open");
    },
  );
});

test("FixtureTransport: page/inbox-flyout draws the flyout of the current project's tile beside the collapsed rail", (t) => {
  mockTimers(t, ["setTimeout"]);
  return withStory(
    t,
    Page["inbox-flyout"],
    (root) => root.querySelector("nav.rail.start > .pfly") !== null,
    (root) => {
      assertNoFailure(root);
      assert.equal(inboxState(root), "collapsed");
      const current = root.querySelector("nav.rail.start .vtile.cur");
      assert.ok(current !== null, "a tile is current");
      assert.equal(current.classList.contains("open"), true, "the current tile's flyout is the one open");
    },
  );
});

test("FixtureTransport: page/inbox-narrow draws the expanded inbox beside pane %11's reader", (t) => {
  mockTimers(t, ["setTimeout"]);
  return withStory(
    t,
    Page["inbox-narrow"],
    (root) => convoWorking(root),
    (root) => {
      assertNoFailure(root);
      assertNone(root.querySelector("nav.rail.start"), "no rail is drawn");
    },
  );
});

test("FixtureTransport: page/notices-centre draws the centre open over the page, with a row for each notice of the log", (t) => {
  mockTimers(t, ["setTimeout"]);
  return withStory(
    t,
    Page["notices-centre"],
    (root) => root.querySelectorAll(".ncentre .notice").length === sampleSlices.alerts.length,
    (root) => {
      assertNoFailure(root);
      assert.equal(root.querySelector(".ncentre")?.getAttribute("role"), "dialog", "the centre is the wide overlay");
    },
  );
});

test("FixtureTransport: page/notices-none draws the open centre with no rows, and the sentences that say what collects there", (t) => {
  mockTimers(t, ["setTimeout"]);
  return withStory(
    t,
    Page["notices-none"],
    (root) => root.querySelector(".ncentre .blank") !== null,
    (root) => {
      assertNoFailure(root);
      assert.equal(root.querySelectorAll(".ncentre .notice").length, 0, "no row is drawn");
      assert.ok(
        (root.querySelector(".ncentre .blank")?.textContent ?? "").includes("No notices."),
        "the centre says there are no notices",
      );
    },
  );
});

test("FixtureTransport: page/notices-page at 412 wide draws the Notices page, with a row for each notice of the log", (t) => {
  mockTimers(t, ["setTimeout"]);
  return withStory(
    t,
    Page["notices-page"],
    (root) => root.querySelectorAll('section[aria-label="notices"].flat .notice').length === sampleSlices.alerts.length,
    (root) => {
      assertNoFailure(root);
    },
    phoneWidth,
  );
});

test("FixtureTransport: page's keys are exactly the 59 catalog names of its scenario states", () => {
  assert.deepEqual(Object.keys(Page).map((state) => storyName("Page", state)).sort(), [
    "page/ask-answered",
    "page/ask-decline",
    "page/ask-error",
    "page/ask-later",
    "page/ask-many",
    "page/ask-permission",
    "page/ask-sending",
    "page/ask-session",
    "page/ask-stale",
    "page/ask-unanswerable",
    "page/convo-blocks",
    "page/convo-empty",
    "page/convo-find",
    "page/convo-lines",
    "page/convo-loading",
    "page/convo-markdown",
    "page/convo-notices",
    "page/convo-shell",
    "page/convo-working",
    "page/dock-background",
    "page/dock-cancelled",
    "page/dock-cut-off",
    "page/dock-draft",
    "page/dock-failed",
    "page/dock-idle",
    "page/dock-interrupt-queue",
    "page/dock-interrupted",
    "page/dock-interrupting",
    "page/dock-pane-queue",
    "page/dock-queued",
    "page/dock-running",
    "page/dock-send-error",
    "page/dock-send-unknown",
    "page/dock-stopped",
    "page/dock-waiting",
    "page/inbox-archived",
    "page/inbox-empty",
    "page/inbox-error",
    "page/inbox-flyout",
    "page/inbox-folded",
    "page/inbox-home",
    "page/inbox-loading",
    "page/inbox-narrow",
    "page/inbox-new",
    "page/inbox-rail",
    "page/inbox-row-menu",
    "page/inbox-search",
    "page/inbox-search-none",
    "page/inbox-waiting",
    "page/new-empty",
    "page/new-error",
    "page/new-form",
    "page/new-none",
    "page/new-results",
    "page/new-working",
    "page/notices-centre",
    "page/notices-none",
    "page/notices-page",
    "page/project",
  ]);
});

test("FixtureTransport: page/new-empty draws New session with its field empty, its hint, and no result", (t) => {
  mockTimers(t, ["setTimeout"]);
  return withStory(
    t,
    Page["new-empty"],
    (root) => newPanel(root) !== null && fieldText(root) === "" && (newPanel(root)?.textContent ?? "").includes("Name a directory"),
    (root) => {
      assertNoFailure(root);
      assert.equal(newPanel(root)?.querySelectorAll(".pick-row").length, 0, "no result is drawn");
    },
  );
});

test("FixtureTransport: page/new-working draws New session with the words typed and the ask waiting", (t) => {
  mockTimers(t, ["setTimeout"]);
  return withStory(
    t,
    Page["new-working"],
    (root) => fieldText(root) === rosterWords && newPanel(root)?.querySelector(".count")?.textContent === "asking…",
    (root) => {
      assertNoFailure(root);
      assert.equal(newPanel(root)?.querySelectorAll(".pick-row").length, 0, "no result is drawn while the ask runs");
    },
  );
});

test("FixtureTransport: page/new-results draws the four results, each with its word, and the chip on the directory that starts with the words", (t) => {
  mockTimers(t, ["setTimeout"]);
  return withStory(
    t,
    Page["new-results"],
    (root) => newPanel(root)?.querySelectorAll(".pick-row").length === 4,
    (root) => {
      assertNoFailure(root);
      const panel = newPanel(root);
      assert.deepEqual(
        [...(panel?.querySelectorAll(".pick-row .k") ?? [])].map((word) => word.textContent),
        ["go to", "resume", "start in", "start in"],
        "each row leads with its kind's word",
      );
      const rows = [...(panel?.querySelectorAll(".pick-row") ?? [])];
      assert.ok(rows[0]?.classList.contains("cur"), "the first row is current");
      assert.deepEqual(
        rows.map((row) => row.querySelector(".chip.live") !== null),
        [false, false, true, false],
        "only the directory that starts with the words has the chip",
      );
    },
  );
});

test("FixtureTransport: page/new-form closes the finder and opens the Starter with the directory typed", (t) => {
  mockTimers(t, ["setTimeout"]);
  return withStory(
    t,
    Page["new-form"],
    (root) => starterFolder(root) === "/home/owner/code/tidepool",
    (root) => {
      assertNoFailure(root);
      assertNone(newPanel(root), "the finder closes");
    },
  );
});

test("FixtureTransport: page/new-none says nothing was found for the words", (t) => {
  mockTimers(t, ["setTimeout"]);
  return withStory(
    t,
    Page["new-none"],
    (root) => (newPanel(root)?.querySelector(".inote")?.textContent ?? "").includes("Nothing found"),
    (root) => {
      assertNoFailure(root);
      assert.equal(fieldText(root), "harbour pilot", "the field keeps the words");
    },
  );
});

test("FixtureTransport: page/new-error draws the ask's reason, and the field keeps the words", (t) => {
  mockTimers(t, ["setTimeout"]);
  return withStory(
    t,
    Page["new-error"],
    (root) => newPanel(root)?.querySelector(".inote.error")?.textContent === askFailure,
    (root) => {
      assertNoFailure(root);
      assert.equal(fieldText(root), rosterWords, "the field keeps the words");
    },
  );
});

test("FixtureTransport: a story whose after rejects draws no failure and no error, and reports the rejection once", async (t) => {
  mockTimers(t, ["setTimeout"]);
  const reports: unknown[][] = [];
  t.mock.method(console, "error", (...args: unknown[]) => {
    reports.push(args);
  });
  const story = () =>
    h(PageStory, {
      address: inbox,
      after: async () => {
        throw new Error("the after step broke");
      },
    });
  await withStory(
    t,
    story,
    () => reports.length > 0,
    (root) => {
      assertNoFailure(root);
      assertNone(root.querySelector(".error"), "App drew no error");
      assert.deepEqual(reports, [["story #/inbox: the after step broke"]], "the rejection is reported once");
    },
  );
});

// searchValue is the words in the inbox's search field, or null while the field is shut.
function searchValue(root: HTMLElement): string | null {
  const field = root.querySelector<HTMLInputElement>('.inbox-search input[aria-label="Search conversations"]');
  return field?.value ?? null;
}

// blankText is the text of the inbox body's blank state: loading, the error, nothing running or nothing matching. It
// is empty when the body draws a list.
function blankText(root: HTMLElement): string {
  return root.querySelector(".inbox-rows .blank")?.textContent ?? "";
}

test("InboxTree page/inbox-waiting draws the waiting chip on, and no other chip on", (t) => {
  mockTimers(t, ["setTimeout"]);
  return withStory(
    t,
    Page["inbox-waiting"],
    (root) => root.querySelector(".fchip.attention.on") !== null,
    (root) => {
      assertNoFailure(root);
      assert.equal(root.querySelectorAll(".fchip.on").length, 1, "one chip is on");
    },
  );
});

test("InboxTree page/inbox-new draws the new chip on, and no other chip on", (t) => {
  mockTimers(t, ["setTimeout"]);
  return withStory(
    t,
    Page["inbox-new"],
    (root) => root.querySelector(".fchip.new.on") !== null,
    (root) => {
      assertNoFailure(root);
      assert.equal(root.querySelectorAll(".fchip.on").length, 1, "one chip is on");
    },
  );
});

test("InboxTree page/inbox-search draws the search field holding tide, with rows under it", (t) => {
  mockTimers(t, ["setTimeout"]);
  return withStory(
    t,
    Page["inbox-search"],
    (root) => searchValue(root) === "tide",
    (root) => {
      assertNoFailure(root);
      assert.equal(searchValue(root), "tide", "the field holds the words");
      assertNone(root.querySelector(".inbox-rows .blank"), "the search draws its blank state, not its rows");
    },
  );
});

test("InboxTree page/inbox-search-none draws the search field holding harbour-pilot, and Nothing matches", (t) => {
  mockTimers(t, ["setTimeout"]);
  return withStory(
    t,
    Page["inbox-search-none"],
    (root) => blankText(root).includes("Nothing matches"),
    (root) => {
      assertNoFailure(root);
      assert.equal(searchValue(root), "harbour-pilot", "the field holds the words");
      assert.ok(blankText(root).includes("Nothing matches “harbour-pilot”."), "the blank says what was searched");
    },
  );
});

test("InboxTree page/inbox-row-menu draws pane %12's row with its More menu open", (t) => {
  mockTimers(t, ["setTimeout"]);
  return withStory(
    t,
    Page["inbox-row-menu"],
    (root) => root.querySelector('[data-key="pane:halyard:%12"] .row-menu-list') !== null,
    (root) => {
      assertNoFailure(root);
      assert.ok(
        root.querySelector('[data-key="pane:halyard:%12"]')?.classList.contains("menu-open"),
        "pane %12's row is not marked menu-open",
      );
      const labels = [...root.querySelectorAll('[data-key="pane:halyard:%12"] .row-menu-list [role="menuitem"] span')];
      assert.ok(
        labels.some((label) => label.textContent === "Archive"),
        "pane %12's More menu offers Archive, since its row has an orrery_id",
      );
    },
  );
});

test("InboxTree page/inbox-folded folds the orrery directory", (t) => {
  mockTimers(t, ["setTimeout"]);
  return withStory(
    t,
    Page["inbox-folded"],
    (root) => root.querySelector('button.fold[aria-label="Unfold orrery"]') !== null,
    (root) => {
      assertNoFailure(root);
      assertNone(root.querySelector('section.dir[aria-label="orrery"] .dir-kids'));
    },
  );
});

test("InboxTree page/inbox-archived draws the archived view with its Archived head", (t) => {
  mockTimers(t, ["setTimeout"]);
  return withStory(
    t,
    Page["inbox-archived"],
    (root) => listView(root) === "archived",
    (root) => {
      assertNoFailure(root);
      assert.equal(root.querySelector(".inbox-attn .name")?.textContent, "Archived", "the Archived head is drawn");
    },
  );
});

test("InboxTree page/inbox-loading draws the inbox as loading, with no project, before the first load", (t) => {
  mockTimers(t, ["setTimeout"]);
  return withPage(
    t,
    Page["inbox-loading"],
    (root) => blankText(root) === "loading…",
    (root) => {
      assertNoFailure(root);
      assertNone(root.querySelector(".dir"), "a project is drawn before the first load answered");
      assertNone(root.querySelector("[data-loaded]"), "the held first load answered");
    },
  );
});

test("InboxTree page/inbox-empty draws the inbox with nothing running, and no project", (t) => {
  mockTimers(t, ["setTimeout"]);
  return withStory(
    t,
    Page["inbox-empty"],
    (root) => blankText(root).includes("Nothing is running."),
    (root) => {
      assertNoFailure(root);
      assertNone(root.querySelector(".dir"), "a project is drawn with nothing running");
    },
  );
});

test("InboxTree page/inbox-error draws the server did not answer in place of the rows, with no note line", (t) => {
  mockTimers(t, ["setTimeout"]);
  return withStory(
    t,
    Page["inbox-error"],
    (root) => blankText(root).includes("The server did not answer."),
    (root) => {
      assertNoFailure(root);
      assertNone(root.querySelector('[role="alert"]'), "the list's failure is drawn as a note line");
      const buttons = [...root.querySelectorAll("button")].map((button) => button.textContent ?? "");
      assert.ok(buttons.some((text) => text.includes("Try now")), `the error offers no Try now; buttons were ${JSON.stringify(buttons)}`);
    },
  );
});
