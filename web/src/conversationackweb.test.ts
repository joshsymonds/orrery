import assert from "node:assert/strict";
import { test } from "node:test";

import { createClients, createTransport } from "./client";
import type { Conversation } from "./conversation";
import type { DeviceStorage } from "./device";
import { follow, type Schedule } from "./follow";
import { ackDelayMs, retryDelayMs, watchInbox } from "./inboxtake";
import { turn, until } from "./testwait";

const origin = "https://orrery.test";
const takePath = "/orrery.v1.Inbox/Take";
const ackPath = "/orrery.v1.Inbox/Ack";
const panesPath = "/orrery.v1.Panes/WatchConversation";
const sessionsPath = "/orrery.v1.Sessions/WatchConversation";
const device = { id: "device-1", name: "Firefox on Linux" };
const jsonHeaders = { "content-type": "application/json" };
const streamHeaders = { "content-type": "application/connect+json" };

// Place is a conversation place as an Ack carries it on the wire. The wire leaves out a field at its default, so a pane
// carries no session and a session no pane.
interface Place {
  pane?: string;
  host?: string;
  session?: string;
  transcript?: string;
  seq?: string;
}

// Ack is an Ack the server took: the seq it names through, and the places it carries.
interface Ack {
  through: bigint;
  conversations: Place[];
}

// FakeServer answers a page's calls through the transport's fetch, as a router sends them by path. Take and the two
// WatchConversation calls are streams the test sends on with emit. Ack is a unary call: the server records each Ack it
// is sent, and refuses the next refusals of them as unavailable. calls holds the path of every call, as it is made.
class FakeServer {
  readonly calls: string[] = [];
  readonly acks: Ack[] = [];
  refusals = 0;
  private readonly streams = new Map<string, ReadableStreamDefaultController<Uint8Array>>();

  readonly fetch = async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
    const request = new Request(input, init);
    const path = new URL(request.url).pathname;
    this.calls.push(path);
    if (path === ackPath) {
      const body = JSON.parse(await request.text()) as { through?: string; conversations?: Place[] };
      this.acks.push({ through: BigInt(body.through ?? "0"), conversations: body.conversations ?? [] });
      if (this.refusals > 0) {
        this.refusals--;
        return new Response(JSON.stringify({ code: "unavailable", message: "the ack failed" }), {
          status: 503,
          headers: jsonHeaders,
        });
      }
      return new Response("{}", { status: 200, headers: jsonHeaders });
    }
    if (path !== takePath && path !== panesPath && path !== sessionsPath) {
      throw new Error(`the fake server has no ${path}`);
    }
    const body = new ReadableStream<Uint8Array>({
      start: (controller) => {
        this.streams.set(path, controller);
      },
    });
    return new Response(body, { status: 200, headers: streamHeaders });
  };

  hasStream(path: string): boolean {
    return this.streams.has(path);
  }

  // emit sends message on the stream at path.
  emit(path: string, message: object): void {
    const controller = this.streams.get(path);
    if (controller === undefined) {
      throw new Error(`there is no stream at ${path}`);
    }
    controller.enqueue(frame(message));
  }
}

// frame frames one Connect message: a flag byte of 0, a 4-byte big-endian length, and the JSON payload.
function frame(message: object): Uint8Array {
  const payload = new TextEncoder().encode(JSON.stringify(message));
  const bytes = new Uint8Array(5 + payload.byteLength);
  new DataView(bytes.buffer).setUint32(1, payload.byteLength);
  bytes.set(payload, 5);
  return bytes;
}

// memoryStorage is the page's local storage as a test holds it, empty.
function memoryStorage(): DeviceStorage {
  const items = new Map<string, string>();
  return {
    getItem: (key) => items.get(key) ?? null,
    setItem: (key, value) => {
      items.set(key, value);
    },
  };
}

// fakeClock is a clock whose timers fire only when the test advances it. pending counts the timers not yet fired.
function fakeClock() {
  let now = 0;
  let nextId = 1;
  const timers = new Map<number, { at: number; fn: () => void }>();
  return {
    clock: {
      setTimeout(fn: () => void, ms: number): unknown {
        const id = nextId++;
        timers.set(id, { at: now + ms, fn });
        return id;
      },
      clearTimeout(handle: unknown): void {
        timers.delete(handle as number);
      },
    },
    pending: () => timers.size,
    advance(ms: number) {
      const end = now + ms;
      for (;;) {
        let next: [number, { at: number; fn: () => void }] | undefined;
        for (const entry of timers) {
          if (entry[1].at <= end && (next === undefined || entry[1].at < next[1].at)) {
            next = entry;
          }
        }
        if (next === undefined) {
          break;
        }
        now = next[1].at;
        timers.delete(next[0]);
        next[1].fn();
      }
      now = end;
    },
  };
}

type Clock = ReturnType<typeof fakeClock>;

// Page is a page as a test drives it: its clients on the fake server, and what each followed conversation has drawn.
interface Page {
  clients: ReturnType<typeof createClients>;
  paneSeen: Conversation[];
  sessionSeen: Conversation[];
  close: () => void;
}

// openPage is a page that follows one pane and one session, and whose inbox is watched on clock.
function openPage(server: FakeServer, clock: Clock): Page {
  const clients = createClients(createTransport({ baseUrl: origin, fetch: server.fetch, device }));
  // A follow's retry wait runs on the fake clock, so no test waits on a real one. No stream here ends, so none is
  // armed.
  const schedule: Schedule = (run, ms) => {
    clock.clock.setTimeout(run, ms);
    return () => {};
  };
  const paneSeen: Conversation[] = [];
  const sessionSeen: Conversation[] = [];
  const pane = follow(
    clients,
    { kind: "pane", id: "%1", host: "vermissian" },
    (conversation) => paneSeen.push(conversation),
    { schedule },
  );
  const session = follow(
    clients,
    { kind: "session", id: "s1", host: "" },
    (conversation) => sessionSeen.push(conversation),
    { schedule },
  );
  watchInbox(clients.inbox, memoryStorage(), clients.places, () => undefined, clock.clock);
  return {
    clients,
    paneSeen,
    sessionSeen,
    close: () => {
      pane.stop();
      session.stop();
    },
  };
}

// said is a conversation item of text, as a stream's delta carries it.
function said(text: string): object {
  return { kind: "assistant", text };
}

// awaitStreams waits until the page's Take and both conversation streams are open.
async function awaitStreams(signal: AbortSignal, server: FakeServer): Promise<void> {
  await until(
    signal,
    () => server.hasStream(takePath) && server.hasStream(panesPath) && server.hasStream(sessionsPath),
    "the page's streams",
    { step: turn },
  );
}

// settle lets the work already queued run, so a call that the work makes has been made before a test checks. Each turn
// runs every job queued before it. It waits on no time.
async function settle(): Promise<void> {
  for (let round = 0; round < 5; round++) {
    await turn();
  }
}

test("ConversationAckWeb: one Ack carries the last transcript and seq of each followed conversation", async (t) => {
  const server = new FakeServer();
  const clock = fakeClock();
  const page = openPage(server, clock);
  try {
    await awaitStreams(t.signal, server);
    server.emit(panesPath, { transcript: "t1", seq: "3", reset: true, items: [said("one")] });
    server.emit(panesPath, { transcript: "t1", seq: "4", items: [said("two")] });
    server.emit(panesPath, { transcript: "t1", seq: "5", items: [said("three")] });
    server.emit(sessionsPath, { transcript: "s-t", seq: "7", reset: true, items: [said("notes")] });
    server.emit(sessionsPath, { transcript: "s-t", seq: "8", items: [said("more")] });
    server.emit(sessionsPath, { transcript: "s-t", seq: "9", items: [said("last")] });
    await until(
      t.signal,
      () => page.paneSeen.length === 3 && page.sessionSeen.length === 3,
      "every delta folded",
      { step: turn },
    );

    clock.advance(ackDelayMs);
    await until(t.signal, () => server.acks.length === 1, "the Ack", { step: turn });
    await settle();
    assert.equal(server.acks.length, 1, "more than one Ack was sent for the two conversations");
    const { conversations } = server.acks[0];
    assert.equal(conversations.length, 2, "the Ack did not carry one place per conversation");
    assert.deepEqual(conversations.find((place) => place.pane === "%1"), {
      pane: "%1",
      host: "vermissian",
      transcript: "t1",
      seq: "5",
    });
    assert.deepEqual(conversations.find((place) => place.session === "s1"), {
      session: "s1",
      transcript: "s-t",
      seq: "9",
    });
    assert.equal(clock.pending(), 0, "an Ack is still waiting after the one Ack was sent");
  } finally {
    page.close();
  }
});

test("ConversationAckWeb: no Ack is sent per delta, and a burst of deltas shares one Ack", async (t) => {
  const server = new FakeServer();
  const clock = fakeClock();
  const page = openPage(server, clock);
  const deltas: [string, object][] = [
    [panesPath, { transcript: "t1", seq: "3", reset: true, items: [said("one")] }],
    [sessionsPath, { transcript: "s-t", seq: "7", reset: true, items: [said("notes")] }],
    [panesPath, { transcript: "t1", seq: "4", items: [said("two")] }],
    [sessionsPath, { transcript: "s-t", seq: "8", items: [said("more")] }],
    [panesPath, { transcript: "t1", seq: "5", items: [said("three")] }],
    [sessionsPath, { transcript: "s-t", seq: "9", items: [said("last")] }],
  ];
  try {
    await awaitStreams(t.signal, server);
    for (const [index, [path, delta]] of deltas.entries()) {
      server.emit(path, delta);
      await until(
        t.signal,
        () => page.paneSeen.length + page.sessionSeen.length === index + 1,
        "the delta folded",
        { step: turn },
      );
      await settle();
      assert.equal(
        server.calls.filter((call) => call === ackPath).length,
        0,
        `an Ack was sent after delta ${index + 1}`,
      );
      assert.equal(clock.pending(), 1, `delta ${index + 1} did not leave the burst's one window armed`);
    }

    clock.advance(ackDelayMs);
    await until(t.signal, () => server.acks.length === 1, "the burst's Ack", { step: turn });
    await settle();
    assert.equal(server.acks.length, 1, "the burst was not acknowledged by one Ack");
  } finally {
    page.close();
  }
});

test("ConversationAckWeb: a conversation with no transcript yet names no place in an Ack", async (t) => {
  const server = new FakeServer();
  const clock = fakeClock();
  const page = openPage(server, clock);
  try {
    await awaitStreams(t.signal, server);
    // The pane's keepalive before its transcript is found: no transcript, no place.
    server.emit(panesPath, { transcript: "", seq: "0" });
    await until(t.signal, () => page.paneSeen.length === 1, "the pane's keepalive folded", { step: turn });
    server.emit(sessionsPath, { transcript: "s-t", seq: "7", reset: true, items: [said("notes")] });
    await until(t.signal, () => page.sessionSeen.length === 1, "the session's delta folded", { step: turn });

    clock.advance(ackDelayMs);
    await until(t.signal, () => server.acks.length === 1, "the Ack", { step: turn });
    assert.deepEqual(server.acks[0].conversations, [{ session: "s1", transcript: "s-t", seq: "7" }]);
  } finally {
    page.close();
  }
});

test("ConversationAckWeb: a failed Ack's places are carried by the next Ack", async (t) => {
  const server = new FakeServer();
  const clock = fakeClock();
  const page = openPage(server, clock);
  try {
    await awaitStreams(t.signal, server);
    server.refusals = 1;
    server.emit(panesPath, { transcript: "t1", seq: "3", reset: true, items: [said("one")] });
    server.emit(sessionsPath, { transcript: "s-t", seq: "7", reset: true, items: [said("notes")] });
    await until(
      t.signal,
      () => page.paneSeen.length === 1 && page.sessionSeen.length === 1,
      "both deltas folded",
      { step: turn },
    );

    clock.advance(ackDelayMs);
    await until(t.signal, () => clock.pending() === 1, "the retry after the refused Ack", { step: turn });
    assert.equal(server.acks.length, 1, "the refused Ack was not sent once");

    // A place noted while the retry waits joins the places the refused Ack kept, and the retry is still the only wait.
    server.emit(panesPath, { transcript: "t1", seq: "6", items: [said("two")] });
    await until(t.signal, () => page.paneSeen.length === 2, "the pane's newer delta folded", { step: turn });
    assert.equal(clock.pending(), 1, "a note armed a second Ack while the retry waited");

    clock.advance(retryDelayMs);
    await until(t.signal, () => server.acks.length === 2, "the retry Ack", { step: turn });
    const { conversations } = server.acks[1];
    assert.equal(conversations.length, 2, "the retry Ack did not carry both conversations");
    assert.deepEqual(
      conversations.find((place) => place.session === "s1"),
      { session: "s1", transcript: "s-t", seq: "7" },
      "the refused Ack's session place was not carried",
    );
    assert.deepEqual(
      conversations.find((place) => place.pane === "%1"),
      { pane: "%1", host: "vermissian", transcript: "t1", seq: "6" },
      "the retry Ack did not carry the pane's newest place",
    );

    // Once the retry has landed its places are dropped: an Ack for a later item carries none of them.
    await until(t.signal, () => page.clients.places.take().length === 0, "the landed places dropped", { step: turn });
    server.emit(takePath, { seq: "1", cleared: { id: "alert-1", reason: "answered" } });
    await until(t.signal, () => clock.pending() === 1, "the Ack for the later item", { step: turn });
    clock.advance(ackDelayMs);
    await until(t.signal, () => server.acks.length === 3, "the Ack for the later item was sent", { step: turn });
    assert.deepEqual(server.acks[2], { through: 1n, conversations: [] });
  } finally {
    page.close();
  }
});
