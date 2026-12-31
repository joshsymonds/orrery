import assert from "node:assert/strict";
import { test, type TestContext } from "node:test";

import { ConversationPlaces, createClients, createTransport } from "./client";
import type { DeviceStorage } from "./device";
import { ackDelayMs, ackedStorageKey, retryDelayMs, watchInbox } from "./inboxtake";
import { turn, until } from "./testwait";

const origin = "https://vada.test";
const takePath = "/vada.v1.Inbox/Take";
const ackPath = "/vada.v1.Inbox/Ack";

// memoryStorage is the page's local storage as a test holds it, holding the items given.
function memoryStorage(items: Map<string, string> = new Map()): DeviceStorage {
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

// FakeInbox answers Inbox.Take streams and Inbox.Ack calls through the transport's fetch, as the server does. Each Take
// is recorded with the seq it named, and each Ack with the seq it names through; an Ack that names alerts is recorded
// with its alerts as the wire carries them. The test decides what each stream sends, and whether and how it ends. It
// also decides how many of the next Acks the server refuses, and records each Take whose request was aborted.
class FakeInbox {
  readonly takes: bigint[] = [];
  readonly acks: bigint[] = [];
  readonly seenAcks: object[][] = [];
  readonly aborted: number[] = [];
  refusals = 0;
  private readonly streams: (ReadableStreamDefaultController<Uint8Array> | null)[] = [];

  readonly fetch = async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
    const request = new Request(input, init);
    const path = new URL(request.url).pathname;
    // A server-streaming call frames its one request message in an envelope, and a unary call sends it bare.
    const bytes = new Uint8Array(await request.arrayBuffer());
    const message = JSON.parse(new TextDecoder().decode(path === takePath ? bytes.subarray(5) : bytes)) as {
      after?: string;
      through?: string;
      alerts?: object[];
    };
    if (path === ackPath) {
      if (message.alerts === undefined) {
        this.acks.push(BigInt(message.through ?? "0"));
      } else {
        this.seenAcks.push(message.alerts);
      }
      if (this.refusals > 0) {
        this.refusals--;
        return refused();
      }
      return json({});
    }
    if (path !== takePath) {
      throw new Error(`the fake server has no ${path}`);
    }
    const index = this.streams.length;
    request.signal.addEventListener("abort", () => {
      this.aborted.push(index);
    });
    this.takes.push(BigInt(message.after ?? "0"));
    this.streams.push(null);
    const stream = new ReadableStream<Uint8Array>({
      start: (controller) => {
        this.streams[index] = controller;
      },
    });
    return new Response(stream, { status: 200, headers: { "content-type": "application/connect+json" } });
  };

  // send sends each message on the stream at index.
  send(index: number, ...messages: object[]): void {
    for (const message of messages) {
      this.open(index).enqueue(envelope(0, message));
    }
  }

  // end ends the stream at index cleanly, as a drop does.
  end(index: number): void {
    this.finish(index, envelope(2, {}));
  }

  // fail ends the stream at index with an error, as a server does when its stream fails.
  fail(index: number): void {
    this.finish(index, envelope(2, { error: { code: "unavailable", message: "the stream failed" } }));
  }

  private open(index: number): ReadableStreamDefaultController<Uint8Array> {
    const controller = this.streams[index];
    if (controller === null || controller === undefined) {
      throw new Error(`stream ${index} has ended`);
    }
    return controller;
  }

  private finish(index: number, last: Uint8Array): void {
    const controller = this.open(index);
    controller.enqueue(last);
    controller.close();
    this.streams[index] = null;
  }
}

// json answers a unary call with body.
function json(body: unknown): Response {
  return new Response(JSON.stringify(body), { status: 200, headers: { "content-type": "application/json" } });
}

// refused answers a unary call the server refuses, as an unavailable error.
function refused(): Response {
  return new Response(JSON.stringify({ code: "unavailable", message: "the ack was refused" }), {
    status: 503,
    headers: { "content-type": "application/json" },
  });
}

// settle lets the promise jobs that a stop, or a refused Ack, started run, so a Take or an Ack that would still follow
// has come by the time the test judges. It arms no timer and reads no clock.
async function settle(): Promise<void> {
  for (let i = 0; i < 10; i++) {
    await turn();
  }
}

// envelope frames one Connect message: a flag byte, a 4-byte big-endian length, and the JSON payload.
function envelope(flag: number, message: object): Uint8Array {
  const payload = new TextEncoder().encode(JSON.stringify(message));
  const bytes = new Uint8Array(5 + payload.byteLength);
  bytes[0] = flag;
  new DataView(bytes.buffer).setUint32(1, payload.byteLength);
  bytes.set(payload, 5);
  return bytes;
}

// taken is the inbox item the server sends at seq: an alert cleared.
function taken(seq: number): object {
  return { seq: String(seq), cleared: { id: `alert-${seq}`, reason: "answered" } };
}

// keepalive is the none item the server sends while no item is waiting.
const keepalive = { none: true };

// inboxFor is the inbox client of a page whose transport calls fake.
function inboxFor(fake: FakeInbox) {
  const device = { id: "device-1", name: "Firefox on Linux" };
  return createClients(createTransport({ baseUrl: origin, fetch: fake.fetch, device })).inbox;
}

test("DeviceWeb opens Take after the stored acknowledged seq", async (t) => {
  const fake = new FakeInbox();
  const clock = fakeClock();
  const storage = memoryStorage(new Map([[ackedStorageKey, "2"]]));
  watchInbox(inboxFor(fake), storage, new ConversationPlaces(), () => undefined, clock.clock);
  await until(t.signal, () => fake.takes.length === 1, "the first Take", { step: turn });
  assert.deepEqual(fake.takes, [2n]);
});

test("DeviceWeb opens Take from seq 0 when no seq is stored", async (t) => {
  const fake = new FakeInbox();
  const clock = fakeClock();
  watchInbox(inboxFor(fake), memoryStorage(), new ConversationPlaces(), () => undefined, clock.clock);
  await until(t.signal, () => fake.takes.length === 1, "the first Take", { step: turn });
  assert.deepEqual(fake.takes, [0n]);
});

test("DeviceWeb sends one Ack for the items taken in a burst and keeps its seq", async (t) => {
  const fake = new FakeInbox();
  const clock = fakeClock();
  const storage = memoryStorage();
  const heard: bigint[] = [];
  watchInbox(
    inboxFor(fake),
    storage,
    new ConversationPlaces(),
    (response) => {
      heard.push(response.seq);
    },
    clock.clock,
  );
  await until(t.signal, () => fake.takes.length === 1, "the first Take", { step: turn });
  fake.send(0, taken(3), keepalive, taken(4), taken(5));
  await until(t.signal, () => heard.length === 3, "the burst's three items", { step: turn });
  assert.deepEqual(heard, [3n, 4n, 5n], "the listener was not handed each item and no keepalive");
  assert.deepEqual(fake.acks, [], "an Ack was sent before the burst's window closed");
  clock.advance(ackDelayMs);
  await until(t.signal, () => storage.getItem(ackedStorageKey) === "5", "the seq the Ack names is kept", {
    step: turn,
  });
  assert.deepEqual(fake.acks, [5n], "the burst was not acknowledged by one Ack through its newest seq");
});

// reopensFromAcknowledged takes one item and acknowledges it, then ends the stream with end. It checks that Take opens
// again from the acknowledged seq once retryDelayMs has passed.
async function reopensFromAcknowledged(t: TestContext, end: (fake: FakeInbox) => void): Promise<void> {
  const fake = new FakeInbox();
  const clock = fakeClock();
  const storage = memoryStorage();
  const heard: bigint[] = [];
  watchInbox(
    inboxFor(fake),
    storage,
    new ConversationPlaces(),
    (response) => {
      heard.push(response.seq);
    },
    clock.clock,
  );
  await until(t.signal, () => fake.takes.length === 1, "the first Take", { step: turn });
  fake.send(0, taken(3));
  await until(t.signal, () => heard.length === 1, "the item taken", { step: turn });
  clock.advance(ackDelayMs);
  await until(t.signal, () => storage.getItem(ackedStorageKey) === "3", "the seq the Ack names is kept", {
    step: turn,
  });
  end(fake);
  await until(t.signal, () => clock.pending() === 1, "the reopen waits on the clock", { step: turn });
  clock.advance(retryDelayMs);
  await until(t.signal, () => fake.takes.length === 2, "the reopened Take", { step: turn });
  assert.deepEqual(fake.takes, [0n, 3n], "Take did not open again from the acknowledged seq");
}

test("DeviceWeb opens Take again from the acknowledged seq after a drop", (t) =>
  reopensFromAcknowledged(t, (fake) => fake.end(0)));

test("DeviceWeb opens Take again from the acknowledged seq after the stream errors", (t) =>
  reopensFromAcknowledged(t, (fake) => fake.fail(0)));

test("InboxSeen: seen sends one Ack naming each alert seen with its time", async (t) => {
  const fake = new FakeInbox();
  const clock = fakeClock();
  const reader = watchInbox(inboxFor(fake), memoryStorage(), new ConversationPlaces(), () => undefined, clock.clock);
  await until(t.signal, () => fake.takes.length === 1, "the first Take", { step: turn });
  reader.seen(["alert-3", "alert-4"], 1700000000n);
  await until(t.signal, () => fake.seenAcks.length === 1, "the seen Ack", { step: turn });
  assert.deepEqual(
    fake.seenAcks,
    [
      [
        { alertId: "alert-3", state: "ALERT_ACK_STATE_SEEN", time: "1700000000" },
        { alertId: "alert-4", state: "ALERT_ACK_STATE_SEEN", time: "1700000000" },
      ],
    ],
    "the seen Ack did not name each alert seen with its time",
  );
});

test("InboxSeen: a refused seen Ack is sent again after the retry delay", async (t) => {
  const fake = new FakeInbox();
  fake.refusals = 2;
  const clock = fakeClock();
  const reader = watchInbox(inboxFor(fake), memoryStorage(), new ConversationPlaces(), () => undefined, clock.clock);
  await until(t.signal, () => fake.takes.length === 1, "the first Take", { step: turn });
  reader.seen(["alert-3"], 1700000000n);
  await until(t.signal, () => fake.seenAcks.length === 1 && clock.pending() === 1, "the refusal waits on the clock", {
    step: turn,
  });
  reader.seen(["alert-4"], 1700000001n);
  await until(t.signal, () => fake.seenAcks.length === 2 && clock.pending() === 1, "the second refusal waits", {
    step: turn,
  });
  clock.advance(retryDelayMs - 1);
  await settle();
  assert.equal(fake.seenAcks.length, 2, "the refused Acks were sent again before the retry delay");
  clock.advance(1);
  await until(t.signal, () => fake.seenAcks.length === 3, "the retried Ack", { step: turn });
  assert.deepEqual(
    fake.seenAcks[2],
    [
      { alertId: "alert-3", state: "ALERT_ACK_STATE_SEEN", time: "1700000000" },
      { alertId: "alert-4", state: "ALERT_ACK_STATE_SEEN", time: "1700000001" },
    ],
    "the retry did not name the refused alerts with the seen alerts since",
  );
  reader.seen(["alert-5"], 1700000002n);
  await until(t.signal, () => fake.seenAcks.length === 4, "the Ack of a later seen", { step: turn });
  assert.deepEqual(
    fake.seenAcks[3],
    [{ alertId: "alert-5", state: "ALERT_ACK_STATE_SEEN", time: "1700000002" }],
    "an Ack the server took was sent again",
  );
});

test("InboxSeen: stop ends Take and sends nothing after", async (t) => {
  const fake = new FakeInbox();
  const clock = fakeClock();
  const heard: bigint[] = [];
  const reader = watchInbox(
    inboxFor(fake),
    memoryStorage(),
    new ConversationPlaces(),
    (response) => {
      heard.push(response.seq);
    },
    clock.clock,
  );
  await until(t.signal, () => fake.takes.length === 1, "the first Take", { step: turn });
  fake.send(0, taken(3));
  await until(t.signal, () => heard.length === 1, "the item taken", { step: turn });
  fake.send(0, taken(4));
  reader.stop();
  assert.equal(clock.pending(), 0, "stop left a timer pending");
  await until(t.signal, () => fake.aborted.length === 1, "stop aborted the open Take", { step: turn });
  await settle();
  assert.deepEqual(heard, [3n], "an item reached the listener after stop");
  reader.seen(["alert-9"], 1700000009n);
  assert.equal(clock.pending(), 0, "seen set a timer after stop");
  clock.advance(ackDelayMs + retryDelayMs);
  await settle();
  assert.deepEqual(fake.seenAcks, [], "a seen Ack was sent after stop");
  assert.deepEqual(fake.acks, [], "the burst's through-Ack was sent after stop");
  assert.deepEqual(fake.takes, [0n], "Take was opened again after stop");
});

test("Desktop inbox opens Take for a new owner while the previous owner still holds its lock", async (t) => {
  const queues = new Map<string, Promise<void>>();
  const locks = {
    request(name: string, _options: LockOptions, run: () => Promise<void>) {
      const pending = (queues.get(name) ?? Promise.resolve()).then(run);
      queues.set(name, pending);
      return pending;
    },
  } as LockManager;
  function open(owner: string) {
    const fake = new FakeInbox();
    const heard: bigint[] = [];
    const channel = new BroadcastChannel(JSON.stringify(["vada.device.inbox", owner]));
    const reader = watchInbox(inboxFor(fake), null, new ConversationPlaces(), (item) => {
      heard.push(item.seq);
    }, fakeClock().clock, { locks, channel });
    t.after(() => reader.stop());
    return { fake, heard, reader };
  }

  const previous = open("A");
  await until(t.signal, () => previous.fake.takes.length === 1, "previous owner's Take", { step: turn });
  const current = open("B");
  const follower = open("B");
  await settle();
  assert.deepEqual(current.fake.takes, [0n]);
  assert.deepEqual(previous.fake.aborted, []);
  assert.deepEqual(follower.fake.takes, []);

  current.fake.send(0, taken(3));
  await until(t.signal, () => follower.heard.length === 1, "same owner receives broadcast", { step: turn });
  assert.deepEqual(current.heard, [3n]);
  assert.deepEqual(follower.heard, [3n]);
  assert.deepEqual(previous.heard, []);
  current.reader.stop();
  await until(t.signal, () => follower.fake.takes.length === 1, "same owner takes over", { step: turn });
  assert.deepEqual(previous.fake.aborted, []);
});
