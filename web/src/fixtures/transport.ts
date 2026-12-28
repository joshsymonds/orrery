// The in-memory fixture transport: a Connect transport that answers the web client's calls from fixture slices, with no
// network. Each read is answered from the slices, each write the client makes is absorbed, and each stream sends the
// slices' frames and then stays open until its call aborts. Every other call is refused as Unimplemented and recorded in
// unserved, so a page that makes one shows it.

import { create } from "@bufbuild/protobuf";
import {
  Code,
  ConnectError,
  createClient,
  createRouterTransport,
  type HandlerContext,
  type Interceptor,
  type Transport,
} from "@connectrpc/connect";

import { createClients } from "../client";
import { FakeInbox } from "../fakeinbox";
import {
  AlertClearedSchema,
  Inbox,
  InboxListResponseSchema,
  InboxSendResponseSchema,
  InboxTakeResponseSchema,
  MessageReceiptSchema,
  ReceiptState,
} from "../gen/orrery/v1/inbox_pb";
import {
  AskResponseSchema,
  Control,
  Events,
  Host,
  Panes,
  Picker,
  Presence,
  Sessions,
  type SessionsWatchConversationResponse,
  type WatchConversationResponse,
} from "../gen/orrery/v1/orrery_pb";
import { accountsServe } from "./accounts";
import { schedulesServe, type SchedulesFake } from "./schedules";
import { type Slices, sampleSlices } from "./slices";
import { usageServe } from "./usage";

// FixtureTransport is the fixture a page is given: the transport, the clients made from it, the procedures it refused,
// and a way to hear each refusal as it is recorded.
export type FixtureTransport = {
  // schedules is the Schedules fake, with the calls made to it.
  readonly schedules: SchedulesFake;
  readonly transport: Transport;
  readonly clients: ReturnType<typeof createClients>;
  // unserved lists the procedure of each refused call, in the order the calls came, as "orrery.v1.Picker/Ask". It grows
  // as calls come, and the fixture is the only writer.
  readonly unserved: readonly string[];
  // onUnserved registers a listener, called with the procedure each time one is added to unserved. It returns the
  // function that unregisters the listener.
  onUnserved(listener: (procedure: string) => void): () => void;
  // onRowsChanged registers a listener, called each time a call changes what Panes.List serves, as an event the page
  // reloads its rows on does. It returns the function that unregisters the listener.
  onRowsChanged(listener: () => void): () => void;
};

type Listener = (procedure: string) => void;

// createFixtureTransport returns a fixture transport that answers from slices, or from the sample slices when it is given
// none.
export function createFixtureTransport(slices: Slices = sampleSlices): FixtureTransport {
  const unserved: string[] = [];
  const listeners = new Set<Listener>();
  const rowsListeners = new Set<() => void>();
  // panes is what Panes.List serves: the slices' panes, with each pane a SendKeys frame moves on set to that frame's state.
  let panes = slices.panes;

  // refuse records the procedure of a call the fixture does not serve, tells each listener, and fails the call.
  const refuse = (_request: unknown, context: HandlerContext): never => {
    const procedure = `${context.service.typeName}/${context.method.name}`;
    unserved.push(procedure);
    for (const listener of [...listeners]) {
      listener(procedure);
    }
    throw new ConnectError(`${procedure} is not served by the fixture`, Code.Unimplemented);
  };

  // absorb answers a write with an empty message. The fixture takes the write and records nothing.
  const absorb = () => ({});

  // named refuses a pane call that names no host, as serve refuses one once hosts.toml lists a host besides the
  // controller's: every pane call but List must name the host its pane runs on.
  const named = (request: { host: string }): void => {
    if (request.host === "") {
      throw new ConnectError("pane call names no host", Code.InvalidArgument);
    }
  };

  // say answers a say the page sends through Inbox.Send as the slices choose: absorbed when they set no say, and failed as
  // a refusal or as a call with no answer when they set one.
  const say = () => {
    if (slices.say === "refused") {
      throw new ConnectError("the session is not taking messages", Code.FailedPrecondition);
    }
    if (slices.say === "unanswered") {
      throw new ConnectError("no answer", Code.Unavailable);
    }
    return {};
  };

  // held waits until the call's signal aborts, so a stream stays open until its client ends it.
  const held = (signal: AbortSignal) =>
    new Promise<void>((resolve) => {
      if (signal.aborted) {
        resolve();
      } else {
        signal.addEventListener("abort", () => resolve(), { once: true });
      }
    });

  // gate is a client-side interceptor on every call: a procedure the slices name in fail answers Unavailable, and one they
  // name in hold stays unanswered until its call aborts. Every other call goes on to the router.
  const gate: Interceptor = (next) => async (request) => {
    const procedure = `${request.service.typeName}/${request.method.name}`;
    if (slices.fail?.has(procedure)) {
      throw new ConnectError(`${procedure} failed`, Code.Unavailable);
    }
    if (slices.hold?.has(procedure)) {
      await held(request.signal);
    }
    return next(request);
  };

  // wakers holds, for each session id, the wake of each open conversation stream of that session. A Control.Interrupt of
  // the session calls each one with the slices' then frame. paneWakers holds the same for each pane id, which a SendKeys
  // the page sends to the pane calls with the slices' keysThen frame.
  const wakers = new Map<string, Set<(frame?: SessionsWatchConversationResponse) => void>>();
  const paneWakers = new Map<string, Set<(frame?: WatchConversationResponse) => void>>();

  // awaitWake holds an open conversation stream of id in wakers until its call aborts or a wake of id sends it a frame. It
  // resolves with the frame the wake sends, or with undefined once the call aborts.
  function awaitWake<Frame>(
    waiters: Map<string, Set<(frame?: Frame) => void>>,
    id: string,
    signal: AbortSignal,
  ): Promise<Frame | undefined> {
    return new Promise((resolve) => {
      if (signal.aborted) {
        resolve(undefined);
        return;
      }
      const waiting = waiters.get(id) ?? new Set<(frame?: Frame) => void>();
      waiters.set(id, waiting);
      const finish = (frame?: Frame) => {
        waiting.delete(finish);
        signal.removeEventListener("abort", aborted);
        resolve(frame);
      };
      const aborted = () => finish();
      waiting.add(finish);
      signal.addEventListener("abort", aborted, { once: true });
    });
  }

  // interrupt answers Control.Interrupt as the slices choose: absorbed when they set no interrupt, and otherwise answered
  // with their texts, with their then frame sent to each open conversation stream of the session when they set one.
  const interrupt = (id: string) => {
    const answer = slices.interrupt;
    if (answer === undefined) {
      return {};
    }
    if (answer.then !== undefined) {
      for (const wake of [...(wakers.get(id) ?? [])]) {
        wake(answer.then);
      }
    }
    return { texts: answer.texts };
  };

  // sendKeys answers the SendKeys an Inbox.Send carries: absorbed, and then the slices' keysThen frame for the pane, if
  // they give one. The frame's pane replaces the pane in what Panes.List serves, and each rows listener is told, before
  // the frame is sent to each open conversation stream of the pane.
  const sendKeys = (id: string) => {
    const frame = slices.keysThen?.get(id);
    if (frame !== undefined) {
      const changed = frame.state?.pane;
      if (changed !== undefined) {
        panes = { ...panes, panes: panes.panes.map((listed) => (listed.id === id ? changed : listed)) };
        for (const listener of [...rowsListeners]) {
          listener();
        }
      }
      for (const wake of [...(paneWakers.get(id) ?? [])]) {
        wake(frame);
      }
    }
    return {};
  };

  // quiet is a stream that sends no frame, and stays open until its call aborts.
  async function* quiet(_request: unknown, context: HandlerContext): AsyncGenerator<never, void> {
    await held(context.signal);
  }

  // The accounts fake starts from the slices' accounts and registry, and serves Accounts and Routes from its own state.
  const accounts = accountsServe({ accounts: slices.accounts, registry: slices.registry });

  // The usage fake starts from the slices' readings and spend, and serves Usage from its own state.
  const usage = usageServe({ readings: slices.readings, spend: slices.spend });

  // The schedules fake starts from the slices' schedules, and serves Schedules from its own state.
  const schedules = schedulesServe(slices.schedules, slices.scheduleRuns, slices.schedulePrimaries);

  // inbox serves the keys and the session answers Inbox.Send carries: an answer to a pane's question is carried to the
  // SendKeys fake above, and a session's answer is absorbed. Its receipts go to the page's outbox, which the clients below
  // make.
  const inbox = new FakeInbox({
    control: { answer: absorb },
    panes: {
      sendKeys: (request) => {
        named(request);
        return sendKeys(request.pane);
      },
    },
  });

  // inboxSend sends a message to the inbox fake above: the router's Inbox.Send carries keys and a session's answer through it.
  const inboxSend = createClient(Inbox, createRouterTransport((router) => inbox.register(router)));

  const transport = createRouterTransport((router) => {
    accounts.register(router);
    usage.register(router);
    schedules.register(router);
    router.service(Panes, {
      list: () => panes,
      screen: refuse,
      conversation: refuse,
      sendKeys: refuse,
      markSeen: (request) => {
        named(request);
        return {};
      },
      pullQueued: (request) => {
        named(request);
        return {};
      },
      older: (request, context) => {
        named(request);
        return refuse(request, context);
      },
      // A reconnect, which names a transcript or a seq past 0, gets no frame. Each SendKeys the page sends to the pane
      // sends its keysThen frame, if the slices give one, and the stream stays open until its call aborts.
      watchConversation: async function* (request, context) {
        named(request);
        const pane = slices.paneStreams.get(request.pane);
        const reconnect = request.transcript !== "" || request.after > 0n;
        if (pane !== undefined && !reconnect) {
          yield pane;
        }
        let frame = await awaitWake(paneWakers, request.pane, context.signal);
        while (frame !== undefined) {
          yield frame;
          frame = await awaitWake(paneWakers, request.pane, context.signal);
        }
      },
    });
    router.service(Sessions, {
      list: () => slices.sessions,
      listHeadless: () => slices.headless,
      older: refuse,
      // A reconnect, which names a seq past 0, gets no frame and stays open. Each interrupt of the session sends its then
      // frame, if the slices give one, and the stream stays open until its call aborts.
      watchConversation: async function* (request, context) {
        const session = slices.sessionStreams.get(request.id);
        if (session !== undefined && request.after <= 0n) {
          yield session;
        }
        let frame = await awaitWake(wakers, request.id, context.signal);
        while (frame !== undefined) {
          yield frame;
          frame = await awaitWake(wakers, request.id, context.signal);
        }
      },
    });
    router.service(Events, { watch: quiet });
    router.service(Control, {
      start: () => ({ id: "fixture-new-session" }),
      answer: refuse,
      interrupt: (request) => interrupt(request.id),
      stop: absorb,
      seen: absorb,
      resume: absorb,
      withdraw: absorb,
      archive: refuse,
      unarchive: refuse,
    });
    router.service(Picker, {
      // An ask its slices hold no answer for is refused. A held ask stays open until its call aborts.
      ask: async (request, context) => {
        const answer = slices.asks.get(request.text);
        if (answer === undefined) {
          return refuse(request, context);
        }
        if ("rows" in answer) {
          return create(AskResponseSchema, { rows: [...answer.rows] });
        }
        if ("failure" in answer) {
          throw new ConnectError(`${context.service.typeName}/${context.method.name} failed`, answer.failure);
        }
        await held(context.signal);
        return create(AskResponseSchema);
      },
      run: refuse,
    });
    router.service(Presence, { report: absorb });
    router.service(Inbox, {
      // List answers the open alerts, the ones no device has seen, oldest first.
      list: () => create(InboxListResponseSchema, { alerts: slices.alerts.filter((alert) => alert.seen === 0n) }),
      // Take sends each alert, then a cleared item, as seen, for each alert a device has seen, numbering them in seq order
      // from the request's after. It then stays open until its call aborts, as Notices.Watch does.
      take: async function* (request, context) {
        let seq = request.after;
        for (const alert of slices.alerts) {
          seq += 1n;
          yield create(InboxTakeResponseSchema, { seq, item: { case: "alert", value: alert } });
        }
        for (const alert of slices.alerts) {
          if (alert.seen !== 0n) {
            seq += 1n;
            const cleared = create(AlertClearedSchema, { id: alert.id, reason: "seen", seen: alert.seen });
            yield create(InboxTakeResponseSchema, { seq, item: { case: "cleared", value: cleared } });
          }
        }
        await held(context.signal);
      },
      ack: absorb,
      // Inbox.Send carries the page's say and send-text messages to the fakes that answer them, as Control.Say and
      // Panes.SendText did: a refusal fails the Send itself, so the page shows the same line, and an answer is a receipt in
      // state sent, with nothing queued. Keys and a session's answer go to the inbox fake above, which answers them and
      // hands the page's outbox their receipts.
      send: (request, context) => {
        const message = request.message;
        if (message === undefined) {
          throw new ConnectError("the send names no message", Code.InvalidArgument);
        }
        if (message.body.case === "say") {
          say();
        } else if (message.body.case === "sendText") {
          named(message.body.value);
        } else if (message.body.case === "sendKeys" || message.body.case === "answer") {
          return inboxSend.send(request, { signal: context.signal });
        } else {
          return refuse(request, context);
        }
        return create(InboxSendResponseSchema, {
          receipt: create(MessageReceiptSchema, { id: message.id, state: ReceiptState.SENT }),
        });
      },
    });
    router.service(Host, { status: () => slices.host });
  }, { transport: { interceptors: [gate] } });
  const clients = createClients(transport);
  inbox.attach(clients.outbox);

  return {
    transport,
    clients,
    schedules,
    unserved,
    onUnserved(listener) {
      // Each registration is its own function, so the same listener registered twice is called twice.
      const registered: Listener = (procedure) => listener(procedure);
      listeners.add(registered);
      return () => {
        listeners.delete(registered);
      };
    },
    onRowsChanged(listener) {
      const registered = () => listener();
      rowsListeners.add(registered);
      return () => {
        rowsListeners.delete(registered);
      };
    },
  };
}
