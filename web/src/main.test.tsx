import assert from "node:assert/strict";
import { getEventListeners } from "node:events";
import { spawn } from "node:child_process";
import { test, type TestContext } from "node:test";
import { fileURLToPath } from "node:url";

import { Code, ConnectError } from "@connectrpc/connect";
import { act } from "preact/test-utils";

import { createClients, createTransport } from "./client";
import { start as startPage } from "./main";
import { fixture } from "./desktop/fixture";
import { newTab } from "./desktop/tabs";
import { mockTimers } from "./testclock";
import { turn, until } from "./testwait";
import { assertNone, installTestDom, removeTestDom, teardownOnce } from "./testdom";

const panesPath = "/vada.v1.Panes/List";
const sessionsPath = "/vada.v1.Sessions/List";
const headlessPath = "/vada.v1.Sessions/ListHeadless";
const watchPath = "/vada.v1.Events/Watch";
const presencePath = "/vada.v1.Presence/Report";
const inboxListPath = "/vada.v1.Inbox/List";
const inboxTakePath = "/vada.v1.Inbox/Take";
const hostStatusPath = "/vada.v1.Host/Status";
const clientHeader = "X-Vada-Client";
const clientValue = "vada web";
const intervalMs = 5;
// The pause before a stream that failed unavailable reopens, short so a test that waits for the reopen does not wait long.
const retryMs = 5;
// A poll interval longer than the suite's --test-timeout lets a test run, so only events and the stream can reload the
// list while a test runs.
const longPollMs = 600_000;

// Synthetic fixtures: one pane and one headless session, no real hosts or paths.
// paneOf is one pane on the box host, as Panes.List answers it, under the synthetic directory dir, titled dir.
function paneOf(id: string, dir: string) {
  return {
    id,
    host: "box",
    session: "work",
    cwd: `/work/${dir}`,
    state: "waiting",
    label: dir,
    summary: dir,
    question: "",
    claudeSession: "claude-1",
    changed: "40",
    seen: "10",
  };
}

function paneBody(dir: string) {
  return { panes: [paneOf("%1", dir)] };
}

const sessionBody = {
  sessions: [
    {
      id: "s1",
      pane: "",
      label: "notes",
      state: "working",
      summary: "",
      question: "",
      changed: "30",
      seen: "30",
    },
  ],
};

// headlessSession is one headless session as Sessions.ListHeadless answers it, under a synthetic directory, whose stored
// title is base, so its row is titled base.
function headlessSession(id: string, base: string) {
  return {
    id,
    dir: `/work/${base}`,
    label: base,
    headline: base,
    state: "working",
    changed: "50",
    seen: "0",
    summary: "",
    question: "",
  };
}

// The host Host.Status answers with: the controller's entry, which holds one stat, as the server answers it. The strip names the
// host, and a conversation's band draws the stat its entry holds.
const hostBody = {
  host: "den",
  hosts: [{ name: "den", reachable: true, stats: [{ label: "cpu", value: "12%", percent: 12, level: "ok" }] }],
};

// One Events.Watch call the fake server received. The test decides what its stream sends and when it ends.
interface Watch {
  // The seq the call resumes after.
  after: bigint;
  // The call's signal, aborted when the page stops.
  signal: AbortSignal;
  // The client header the call carried.
  header: string | null;
  // The stream's controller, or null once the test has ended it.
  controller: ReadableStreamDefaultController<Uint8Array> | null;
}

interface FakeServer {
  fetch: typeof globalThis.fetch;
  // The directory the next Panes.List answers its pane in, named by its last element.
  paneDir: string;
  // While set, Panes.List waits for it before answering.
  gate: Promise<void> | null;
  panesCalls: number;
  panesInFlight: number;
  maxPanesInFlight: number;
  // The store position Sessions.List reports with its sessions.
  storeSeq: bigint;
  // The headless sessions Sessions.ListHeadless answers with.
  headless: ReturnType<typeof headlessSession>[];
  // The Events.Watch calls, in order. Only a server built with streaming answers them.
  watches: Watch[];
  // The Presence.Report calls, in order: the client header each carried and the input age it sent.
  reports: { header: string | null; inputAgeMs: string }[];
  // While set, Presence.Report answers with a server error.
  presenceFails: boolean;
  // The panes Panes.List answers after the pane paneBody gives, for a test that needs more rows.
  extraPanes: ReturnType<typeof paneOf>[];
  // While set, Host.Status answers with a server error.
  hostFails: boolean;
  // While set, Host.Status waits for it before answering.
  hostGate: Promise<void> | null;
  hostCalls: number;
  // Every path the page has called.
  paths: Set<string>;
}

// fakeServer answers the lists from its fields, so a test can change what the next reload shows. Without streaming,
// Events.Watch answers 404, so the stream is down and the poll alone reloads.
function fakeServer(paneDir: string, streaming = false): FakeServer {
  const server: FakeServer = {
    fetch: async (input, init) => {
      const request = new Request(input, init);
      const path = new URL(request.url).pathname;
      server.paths.add(path);
      if (path === sessionsPath) {
        return json({ ...sessionBody, seq: String(server.storeSeq) });
      }
      if (path === headlessPath) {
        return json({ sessions: server.headless });
      }
      if (path === watchPath && streaming) {
        const body = decodeRequest(new Uint8Array(await request.arrayBuffer()));
        const watch: Watch = {
          after: BigInt(String(body.after ?? "0")),
          // The signal the transport passed: a Request's own signal stops following it once the garbage collector
          // takes the Request.
          signal: init?.signal ?? request.signal,
          header: request.headers.get(clientHeader),
          controller: null,
        };
        const stream = new ReadableStream<Uint8Array>({
          start: (controller) => {
            watch.controller = controller;
          },
        });
        server.watches.push(watch);
        return new Response(stream, { status: 200, headers: { "content-type": "application/connect+json" } });
      }
      if (path === presencePath) {
        // proto3 JSON omits a zero age, so an absent inputAgeMs is "0".
        const body = (await request.json()) as { inputAgeMs?: string };
        server.reports.push({
          header: request.headers.get(clientHeader),
          inputAgeMs: body.inputAgeMs ?? "0",
        });
        if (server.presenceFails) {
          return new Response(JSON.stringify({ code: "internal", message: "presence detail" }), {
            status: 500,
            headers: { "content-type": "application/json" },
          });
        }
        return json({});
      }
      if (path === hostStatusPath) {
        server.hostCalls++;
        if (server.hostGate) {
          await server.hostGate;
        }
        if (server.hostFails) {
          return new Response(JSON.stringify({ code: "internal", message: "host detail" }), {
            status: 500,
            headers: { "content-type": "application/json" },
          });
        }
        return json(hostBody);
      }
      if (path !== panesPath) {
        return new Response("{}", { status: 404, headers: { "content-type": "application/json" } });
      }
      server.panesCalls++;
      server.panesInFlight++;
      server.maxPanesInFlight = Math.max(server.maxPanesInFlight, server.panesInFlight);
      try {
        if (server.gate) {
          await server.gate;
        } else {
          // Longer than intervalMs, so a reload that ignored the in-flight one would overlap it.
          await new Promise((resolve) => setTimeout(resolve, intervalMs * 3));
        }
        return json({ panes: [...paneBody(server.paneDir).panes, ...server.extraPanes] });
      } finally {
        server.panesInFlight--;
      }
    },
    paneDir,
    gate: null,
    panesCalls: 0,
    panesInFlight: 0,
    maxPanesInFlight: 0,
    storeSeq: 7n,
    headless: [],
    watches: [],
    reports: [],
    presenceFails: false,
    extraPanes: [],
    hostFails: false,
    hostGate: null,
    hostCalls: 0,
    paths: new Set(),
  };
  return server;
}

function json(body: unknown): Response {
  return new Response(JSON.stringify(body), { status: 200, headers: { "content-type": "application/json" } });
}

// failing answers each path in failed with a server error that carries server text, and every other call from server.
function failing(server: FakeServer, failed: string[]): typeof globalThis.fetch {
  return async (input, init) => {
    const path = new URL(new Request(input, init).url).pathname;
    if (failed.includes(path)) {
      return new Response(JSON.stringify({ code: "internal", message: "server detail" }), {
        status: 500,
        headers: { "content-type": "application/json" },
      });
    }
    return server.fetch(input, init);
  };
}

function clientsFor(server: FakeServer): ReturnType<typeof createClients> {
  return createClients(createTransport({ baseUrl: "https://vada.test", fetch: server.fetch }));
}

function sleep(ms: number): Promise<void> {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

// nameOf names a session or pane row by its title, which is its label.
function nameOf(row: Element): string {
  return row.querySelector(".title")?.textContent ?? "";
}

// labels names each row that is drawn, in the order drawn.
function labels(root: HTMLElement): string[] {
  return [...root.querySelectorAll(".row[data-key]")].map(nameOf).filter((name) => name !== "");
}

// blankText is the text of the inbox's body state, loading or the server's silence or nothing listed, or "" when the
// body draws none.
function blankText(root: HTMLElement): string {
  return root.querySelector(".inbox-rows .blank")?.textContent ?? "";
}

// tryNow is the Try now button the server's silence draws, or null when none is drawn.
function tryNow(root: HTMLElement): HTMLButtonElement | null {
  return [...root.querySelectorAll<HTMLButtonElement>(".inbox-rows .blank button")].find((button) =>
    (button.textContent ?? "").includes("Try now"),
  ) ?? null;
}

// ageOf returns the age text of the row named name, or "" when no such row is rendered.
function ageOf(root: HTMLElement, name: string): string {
  const rows = [...root.querySelectorAll(".row[data-key]")];
  const row = rows.find((element) => nameOf(element) === name);
  return row?.querySelector(".age")?.textContent ?? "";
}

// stripHostOf is the host the strip's host part names, or null when no strip draws one.
function stripHostOf(root: HTMLElement): string | null {
  return root.querySelector(".pane-strip-host")?.textContent ?? null;
}

// hostPartShown is whether a strip draws its host part.
function hostPartShown(root: HTMLElement): boolean {
  return root.querySelector(".pane-strip-host") !== null;
}

// errorText is the page's error line, or "" when it shows none.
function errorText(root: HTMLElement): string {
  return root.querySelector(".error")?.textContent ?? "";
}

// withPage runs check with a fresh DOM, a root element, and a start that starts a page and returns its stop. Every page
// that start started is stopped, and the DOM removed, when the test ends, or as soon as signal aborts if the test times
// out first, so a page never runs on into the next test (see teardownOnce). A stop is the page's only once.
async function withPage(
  signal: AbortSignal,
  check: (root: HTMLElement, start: typeof startPage, view: ReturnType<typeof installTestDom>) => Promise<void>,
): Promise<void> {
  const window = installTestDom();
  const root = document.createElement("div");
  const stops: (() => void)[] = [];
  const start: typeof startPage = (...args) => {
    const stop = startPage(...args);
    let stopped = false;
    const once = () => {
      if (!stopped) {
        stopped = true;
        stop();
      }
    };
    stops.push(once);
    return once;
  };
  const teardown = teardownOnce(signal, async () => {
    for (const stop of stops) {
      stop();
    }
    await removeTestDom(window);
  });
  try {
    await check(root, start, window);
  } finally {
    await teardown();
  }
}

// sendEvent writes one event onto a watch's stream. The client only needs the event to arrive, not its content.
function sendEvent(watch: Watch, seq: number): void {
  enqueue(watch, 0, { seq: String(seq), sessionId: "%1" });
}

// sendEngineAdded sends the engine_added event of the headless session id in dir.
function sendEngineAdded(watch: Watch, seq: number, id: string, dir: string): void {
  enqueue(watch, 0, { seq: String(seq), sessionId: id, engineAdded: { dir, state: "working" } });
}

function endStream(watch: Watch): void {
  finishStream(watch, {});
}

function failStream(watch: Watch, code: string): void {
  finishStream(watch, { error: { code, message: "stream failed" } });
}

function finishStream(watch: Watch, last: object): void {
  enqueue(watch, 2, last);
  watch.controller?.close();
  watch.controller = null;
}

function enqueue(watch: Watch, flag: number, message: object): void {
  if (watch.controller === null) {
    throw new Error("the stream has ended");
  }
  watch.controller.enqueue(envelope(flag, message));
}

// decodeRequest reads the one message a server-stream call sends: a flag byte, a 4-byte length, and the JSON payload.
function decodeRequest(bytes: Uint8Array): Record<string, unknown> {
  const length = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength).getUint32(1);
  return JSON.parse(new TextDecoder().decode(bytes.subarray(5, 5 + length)));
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

test("loaded rows render into the root", (t) =>
  withPage(t.signal, async (root, start) => {
    const server = fakeServer("api");
    const stop = start(root, clientsFor(server), intervalMs);
    try {
      await until(t.signal, () => labels(root).includes("api"), "the pane row");
      assert.ok(labels(root).includes("notes"), `labels were ${JSON.stringify(labels(root))}`);
    } finally {
      stop();
    }
  }));

test("before the first load lands the root holds no rows", (t) =>
  withPage(t.signal, async (root, start) => {
    const server = fakeServer("api");
    let release: () => void = () => {};
    server.gate = new Promise<void>((resolve) => {
      release = resolve;
    });
    const stop = start(root, clientsFor(server), intervalMs);
    try {
      assert.deepEqual(labels(root), []);
      release();
      await until(t.signal, () => labels(root).includes("api"), "the pane row after release");
    } finally {
      stop();
    }
  }));

test("a reload shows the changed pane", (t) =>
  withPage(t.signal, async (root, start) => {
    const server = fakeServer("api");
    const stop = start(root, clientsFor(server), intervalMs);
    try {
      await until(t.signal, () => labels(root).includes("api"), "the first pane label");
      server.paneDir = "web";
      await until(t.signal, () => labels(root).includes("web") && !labels(root).includes("api"), "the renamed pane");
    } finally {
      stop();
    }
  }));

test("InboxTree: a failed Panes.List draws the server did not answer and Try now in place of the tree", (t) =>
  withPage(t.signal, async (root, start) => {
    const failing: typeof globalThis.fetch = async (input, init) => {
      const path = new URL(new Request(input, init).url).pathname;
      if (path === panesPath) {
        return new Response(JSON.stringify({ code: "unavailable", message: "panes server detail" }), {
          status: 503,
          headers: { "content-type": "application/json" },
        });
      }
      return json(sessionBody);
    };
    const clients = createClients(createTransport({ baseUrl: "https://vada.test", fetch: failing }));
    const stop = start(root, clients, intervalMs);
    try {
      await until(t.signal, () => blankText(root).includes("The server did not answer."), "the server did not answer");
      assert.ok(blankText(root).includes("Trying again every few seconds."), "the error does not say it retries");
      assert.ok(tryNow(root) !== null, "the error offers no Try now");
      assert.deepEqual(labels(root), [], "the tree was drawn beside the error");
      assertNone(root.querySelector('[role="alert"]'), "a fixed error line was drawn");
    } finally {
      stop();
    }
  }));

test("a reload never starts while the last one is in flight", (t) =>
  withPage(t.signal, async (root, start) => {
    const server = fakeServer("api");
    const stop = start(root, clientsFor(server), intervalMs);
    try {
      await until(t.signal, () => server.panesCalls >= 3, "three loads");
      assert.equal(server.maxPanesInFlight, 1);
    } finally {
      stop();
    }
  }));

test("a headless session from Sessions.ListHeadless is a row on the first load", (t) =>
  withPage(t.signal, async (root, start) => {
    const server = fakeServer("api");
    server.headless = [headlessSession("170bf619aa00bb11cc22dd33ee44ff55", "gatehouse")];
    const stop = start(root, clientsFor(server), longPollMs);
    try {
      await until(t.signal, () => labels(root).includes("api"), "the first load");
      await until(t.signal, () => labels(root).includes("gatehouse"), "the headless session's row");
      assert.ok(server.paths.has(headlessPath), "the page never called Sessions.ListHeadless");
    } finally {
      stop();
    }
  }));

test("an engine_added on the open stream adds the new headless session's row without a poll", (t) =>
  withPage(t.signal, async (root, start) => {
    const server = fakeServer("api", true);
    server.headless = [headlessSession("170bf619aa00bb11cc22dd33ee44ff55", "gatehouse")];
    const stop = start(root, clientsFor(server), longPollMs);
    try {
      await until(
        t.signal,
        () => server.watches.length === 1 && labels(root).includes("gatehouse"),
        "the first load and stream",
      );
      // The poll waits longPollMs, longer than the suite lets a test run, so the row this wait sees can only come from
      // the event's reload.
      const added = headlessSession("cfe64ee3aa00bb11cc22dd33ee44ff55", "vada");
      server.headless = [...server.headless, added];
      sendEngineAdded(server.watches[0], 8, added.id, added.dir);
      await until(t.signal, () => labels(root).includes("vada"), "the added session's row");
      assert.ok(labels(root).includes("gatehouse"), "the first headless session's row went away");
    } finally {
      stop();
    }
  }));

// childEnv marks the run of this file that holds a page open past its test's timeout. Only that run defines the two
// tests named with childPrefix, and it runs only those.
const childEnv = "VADA_MAIN_TEST_CHILD";
const childPrefix = "child run: ";
// childTimeoutMs is the child run's --test-timeout, short, as testwait's is: its first test can only end by timing out,
// and its second carries its own longer timeout, because a page's first load against a fake server can take longer
// than 300 ms under load.
const childTimeoutMs = 300;

if (process.env[childEnv] === "1") {
  test(`${childPrefix}a page whose wait never ends`, (t) =>
    withPage(t.signal, async (root, start) => {
      start(root, clientsFor(fakeServer("api")), longPollMs);
      await until(t.signal, () => false, "a state that never comes");
    }));

  test(`${childPrefix}a page that loads after it`, { timeout: 120_000 }, (t) =>
    withPage(t.signal, async (root, start) => {
      start(root, clientsFor(fakeServer("api")), longPollMs);
      await until(t.signal, () => labels(root).includes("api"), "the first load");
    }));
}

// The test waits for a child node run, the suite's slowest test; the suite's 120 s limit bounds a hang.
test("a page whose test times out stops before the next test, which fails only on its own", async () => {
  // The forced order: in a child run, the first test's page is up when its test times out, and node:test starts the
  // second test at once. A page that ran on past its test would render into the second test's DOM, or remove it, and
  // fail the second test in the first one's place. The child must report the first test alone as failed.
  const { NODE_TEST_CONTEXT: _, ...env } = process.env;
  const child = spawn(
    process.execPath,
    [
      "--test",
      "--test-reporter=spec",
      `--test-timeout=${childTimeoutMs}`,
      `--test-name-pattern=^${childPrefix}`,
      fileURLToPath(import.meta.url),
    ],
    { env: { ...env, [childEnv]: "1" }, stdio: ["ignore", "pipe", "pipe"] },
  );
  let output = "";
  child.stdout.on("data", (chunk: Buffer) => {
    output += chunk.toString();
  });
  child.stderr.on("data", (chunk: Buffer) => {
    output += chunk.toString();
  });
  const code = await new Promise<number | null>((resolve) => child.on("close", resolve));
  assert.notEqual(code, 0, `the child run passed:\n${output}`);
  assert.ok(output.includes(`✖ ${childPrefix}a page whose wait never ends`), `the first test did not fail:\n${output}`);
  assert.ok(output.includes(`✔ ${childPrefix}a page that loads after it`), `the second test did not pass:\n${output}`);
  // node:test counts a test its timeout ends as cancelled, not failed: the first test is the run's one test that did not
  // pass, and the only one its failing list names.
  for (const count of ["ℹ pass 1\n", "ℹ fail 0\n", "ℹ cancelled 1\n"]) {
    assert.ok(output.includes(count), `the child's counts lack ${count.trim()}:\n${output}`);
  }
  const failing = output.slice(output.indexOf("failing tests:"));
  assert.ok(!failing.includes(`${childPrefix}a page that loads after it`), `the second test is listed as failing:\n${output}`);
});

test("stop unmounts the root and stops reloading", (t) =>
  withPage(t.signal, async (root, start) => {
    const server = fakeServer("api");
    const stop = start(root, clientsFor(server), intervalMs);
    await until(t.signal, () => labels(root).includes("api"), "the first load");
    stop();
    assert.equal(root.childNodes.length, 0, "stop left nodes in the root");
    const callsAtStop = server.panesCalls;
    await sleep(intervalMs * 10);
    assert.equal(server.panesCalls, callsAtStop, "a reload ran after stop");
    assert.equal(root.childNodes.length, 0, "a reload rendered after stop");
  }));

test("an event on the open stream reloads without waiting for the poll", (t) =>
  withPage(t.signal, async (root, start) => {
    const server = fakeServer("api", true);
    const stop = start(root, clientsFor(server), longPollMs);
    try {
      await until(t.signal, () => server.watches.length === 1 && labels(root).includes("api"), "the first load and stream");
      assert.equal(server.watches[0].header, clientValue, "the stream call lacked the client header");
      server.paneDir = "web";
      // The poll waits longPollMs, longer than the suite lets a test run, so the reload this wait sees can only be the
      // event's.
      sendEvent(server.watches[0], 8);
      await until(t.signal, () => labels(root).includes("web"), "the reload after the event");
    } finally {
      stop();
    }
  }));

test("a burst of events gives one reload", (t) =>
  withPage(t.signal, async (root, start) => {
    const server = fakeServer("api", true);
    const stop = start(root, clientsFor(server), longPollMs);
    try {
      await until(t.signal, () => server.watches.length === 1 && labels(root).includes("api"), "the first load and stream");
      const before = server.panesCalls;
      for (let seq = 8; seq < 13; seq++) {
        sendEvent(server.watches[0], seq);
      }
      await until(t.signal, () => server.panesCalls > before, "the reload after the burst");
      await sleep(300);
      assert.equal(server.panesCalls, before + 1, "the burst gave more than one reload");
    } finally {
      stop();
    }
  }));

test("while the stream is open, poll ticks reload nothing", (t) =>
  withPage(t.signal, async (root, start) => {
    const server = fakeServer("api", true);
    const stop = start(root, clientsFor(server), intervalMs);
    try {
      await until(t.signal, () => server.watches.length === 1 && labels(root).includes("api"), "the first load and stream");
      const before = server.panesCalls;
      await sleep(intervalMs * 40);
      assert.equal(server.panesCalls, before, "a poll tick reloaded while the stream was open");
      assert.equal(server.watches.length, 1, "the stream was reopened while it was open");
    } finally {
      stop();
    }
  }));

test("while the stream is open, poll ticks advance the age labels without reloading", (t) =>
  withPage(t.signal, async (root, start) => {
    // The clock starts 120 s after the fixture's changed (40 s), so the label reads minutes and not days.
    const realNow = Date.now;
    let offsetMs = 160_000 - realNow();
    Date.now = () => realNow() + offsetMs;
    const server = fakeServer("api", true);
    const stop = start(root, clientsFor(server), intervalMs);
    try {
      await until(t.signal, () => server.watches.length === 1 && labels(root).includes("api"), "the first load and stream");
      assert.equal(ageOf(root, "api"), "2m", "the first load did not show the minutes label");
      const before = server.panesCalls;
      offsetMs += 300_000;
      await sleep(intervalMs * 40);
      assert.equal(ageOf(root, "api"), "7m", "the age label did not advance while the stream was open");
      assert.equal(server.panesCalls, before, "a poll tick reloaded while the stream was open");
    } finally {
      stop();
      Date.now = realNow;
    }
  }));

// pollTakesOver ends the first stream with finish, then checks that the poll reloads and the stream reopens from the
// newest seq the next load reports.
async function pollTakesOver(signal: AbortSignal, finish: (watch: Watch) => void): Promise<void> {
  await withPage(signal, async (root, start) => {
    const server = fakeServer("api", true);
    const stop = start(root, clientsFor(server), intervalMs);
    try {
      await until(signal, () => server.watches.length === 1 && labels(root).includes("api"), "the first load and stream");
      assert.equal(server.watches[0].after, 7n, "the first stream did not resume from the loaded seq");
      server.storeSeq = 9n;
      const before = server.panesCalls;
      finish(server.watches[0]);
      await until(signal, () => server.watches.length === 2, "the stream reopened");
      assert.ok(server.panesCalls > before, "the poll did not reload after the stream went down");
      assert.equal(server.watches[1].after, 9n, "the stream did not reopen from the newest seq");
    } finally {
      stop();
    }
  });
}

test("after the stream ends, the poll reloads and the stream reopens from the newest seq", (t) =>
  pollTakesOver(t.signal, endStream));

test("after the stream fails with another code, the poll reloads and the stream reopens from the newest seq", (t) =>
  pollTakesOver(t.signal, (watch) => failStream(watch, "internal")));

test("event retries release old timers and stop when the window hides during backoff", (t) =>
  withPage(t.signal, async (root, start) => {
    mockTimers(t, ["setInterval", "setTimeout"]);
    const server = fakeServer("api", true);
    server.gate = Promise.resolve();
    const clients = clientsFor(server);
    const listeners: number[] = [];
    let signal: AbortSignal | undefined;
    clients.events.watch = async function* (_, options) {
      signal = options!.signal!;
      listeners.push(getEventListeners(signal, "abort").length);
      throw new ConnectError("offline", Code.Unavailable);
    };
    const stop = start(root, clients, longPollMs, retryMs);
    const waiting = () => signal !== undefined && getEventListeners(signal, "abort").length > 0;
    try {
      await until(t.signal, waiting, "first retry scheduled", { step: turn });
      t.mock.timers.tick(retryMs);
      await until(t.signal, () => listeners.length === 2 && waiting(), "second retry scheduled", { step: turn });
      assert.deepEqual(listeners, [0, 0]);
      Object.defineProperty(document, "visibilityState", { configurable: true, value: "hidden" });
      document.dispatchEvent(new Event("visibilitychange"));
      t.mock.timers.tick(retryMs);
      await turn();
      assert.equal(listeners.length, 2);
      assert.ok(signal?.aborted);
      assert.equal(getEventListeners(signal, "abort").length, 0);
    } finally {
      stop();
    }
  }));

test("after the stream fails unavailable, it reopens from the last seq it delivered, not from the poll", (t) =>
  withPage(t.signal, async (root, start) => {
    // longPollMs keeps the poll from running, so only the retry can reopen the stream.
    const server = fakeServer("api", true);
    const stop = start(root, clientsFor(server), longPollMs, retryMs);
    try {
      await until(t.signal, () => server.watches.length === 1 && labels(root).includes("api"), "the first load and stream");
      sendEvent(server.watches[0], 8);
      failStream(server.watches[0], "unavailable");
      await until(t.signal, () => server.watches.length === 2, "the stream reopened");
      assert.equal(server.watches[1].after, 8n, "the stream did not reopen from the last seq it delivered");
    } finally {
      stop();
    }
  }));

test("a load that reports seq 0 opens no stream, and the poll reloads until a load reports a seq", (t) =>
  withPage(t.signal, async (root, start) => {
    const server = fakeServer("api", true);
    server.storeSeq = 0n;
    const stop = start(root, clientsFor(server), intervalMs);
    try {
      await until(t.signal, () => server.panesCalls >= 3, "the poll's reloads");
      assert.equal(server.watches.length, 0, "a stream opened from seq 0");
      server.storeSeq = 9n;
      await until(t.signal, () => server.watches.length === 1, "the stream after a load with a seq");
      assert.equal(server.watches[0].after, 9n);
    } finally {
      stop();
    }
  }));

test("stop aborts the open stream", (t) =>
  withPage(t.signal, async (root, start) => {
    const server = fakeServer("api", true);
    const stop = start(root, clientsFor(server), longPollMs);
    try {
      await until(t.signal, () => server.watches.length === 1, "the stream");
      stop();
      assert.ok(server.watches[0].signal.aborted, "stop left the stream open");
    } finally {
      stop();
    }
  }));

test("the page calls only the list, get and watch paths it reads", (t) =>
  withPage(t.signal, async (root, start) => {
    const server = fakeServer("api", true);
    const stop = start(root, clientsFor(server), intervalMs);
    try {
      await until(t.signal, () => server.paths.has("/vada.v1.Panes/WatchConversation") && server.watches.length === 1,
        "the pane and event streams");
      assert.deepEqual(
        [...server.paths].sort(),
        [
          "/vada.v1.Accounts/List",
          hostStatusPath,
          inboxListPath,
          inboxTakePath,
          panesPath,
          "/vada.v1.Panes/WatchConversation",
          sessionsPath,
          headlessPath,
          "/vada.v1.Routes/Get",
          "/vada.v1.Schedules/List",
          "/vada.v1.Usage/Readings",
          "/vada.v1.Usage/Spend",
          watchPath,
        ].sort(),
      );
    } finally {
      stop();
    }
  }));

test("InboxTree: a failed Panes.List keeps the error until a load answers", (t) =>
  withPage(t.signal, async (root, start) => {
    const server = fakeServer("api");
    const failedPaths = [panesPath];
    const fetch: typeof globalThis.fetch = (input, init) => failing(server, failedPaths)(input, init);
    const clients = createClients(createTransport({ baseUrl: "https://vada.test", fetch }));
    const stop = start(root, clients, intervalMs);
    try {
      await until(t.signal, () => blankText(root).includes("The server did not answer."), "the server did not answer");
      assert.ok(!(root.textContent ?? "").includes("server detail"), "the page showed server text");
      assert.deepEqual(labels(root), [], "the tree was drawn while Panes.List failed");
      failedPaths.length = 0;
      await until(t.signal, () => labels(root).includes("api"), "the tree after Panes.List answers");
      assert.equal(blankText(root), "", "the error stayed drawn once the list answered");
    } finally {
      stop();
    }
  }));

test("InboxTree: before the rows answer the first time the inbox says loading and draws no tree", (t) =>
  withPage(t.signal, async (root, start) => {
    const server = fakeServer("api");
    let release: () => void = () => {};
    server.gate = new Promise<void>((resolve) => {
      release = resolve;
    });
    const stop = start(root, clientsFor(server), longPollMs);
    try {
      await until(t.signal, () => server.panesCalls === 1, "the held first load");
      assert.equal(blankText(root), "loading…", "the inbox did not say loading before any answer");
      assert.deepEqual(labels(root), [], "the tree was drawn before the rows answered");
      release();
      await until(t.signal, () => labels(root).includes("api"), "the rows once they answer");
      assert.equal(blankText(root), "", "the inbox still says loading once the rows answered");
    } finally {
      release();
      stop();
    }
  }));

test("InboxTree: Try now loads the rows at once, and the tree returns once they answer", (t) =>
  withPage(t.signal, async (root, start) => {
    const server = fakeServer("api");
    const failedPaths = [panesPath];
    const asked: string[] = [];
    const fetch: typeof globalThis.fetch = (input, init) => {
      asked.push(new URL(new Request(input, init).url).pathname);
      return failing(server, failedPaths)(input, init);
    };
    const panesAsked = () => asked.filter((path) => path === panesPath).length;
    const clients = createClients(createTransport({ baseUrl: "https://vada.test", fetch }));
    const stop = start(root, clients, longPollMs);
    try {
      await until(t.signal, () => tryNow(root) !== null, "the error with Try now");
      const before = panesAsked();
      tryNow(root)?.click();
      await until(t.signal, () => panesAsked() > before, "Try now asking for the rows");
      assert.equal(panesAsked(), before + 1, "Try now asked Panes.List more than once");
      assert.ok(blankText(root).includes("The server did not answer."), "the error cleared while the list still failed");
      failedPaths.length = 0;
      tryNow(root)?.click();
      await until(t.signal, () => labels(root).includes("api"), "the tree after Try now");
      assert.equal(blankText(root), "", "the error stayed drawn after the list answered");
    } finally {
      stop();
    }
  }));

test("InboxTree: nothing listed draws Nothing is running.", (t) =>
  withPage(t.signal, async (root, start) => {
    const server = fakeServer("api");
    const fetch: typeof globalThis.fetch = async (input, init) => {
      const path = new URL(new Request(input, init).url).pathname;
      if (path === panesPath) {
        return json({ panes: [] });
      }
      if (path === sessionsPath) {
        return json({ sessions: [], seq: "0" });
      }
      return server.fetch(input, init);
    };
    const clients = createClients(createTransport({ baseUrl: "https://vada.test", fetch }));
    const stop = start(root, clients, longPollMs);
    try {
      await until(t.signal, () => blankText(root).includes("Nothing is running."), "the empty inbox");
      assert.equal(tryNow(root), null, "an empty inbox offers Try now");
    } finally {
      stop();
    }
  }));

// The engine_text test mocks the page's timers, so each fires only when the test advances the clock. Advancing eventWaitMs
// runs the page's event reload wait, which is shorter, and stays short of the poll's next firing at pollMs. mockedRetryMs is
// out of reach of every advance it makes.
const pollMs = 60_000;
const eventWaitMs = 1_000;
const mockedRetryMs = 600_000;

// fireEvent sends an event on the watch, lets the page read it, which starts its event reload wait, and fires that wait.
async function fireEvent(t: TestContext, watch: Watch, seq: number): Promise<void> {
  sendEvent(watch, seq);
  await turn();
  t.mock.timers.tick(eventWaitMs);
}

// sendTyped writes one event of a typed kind onto a watch's stream, as Events.Watch sends it in JSON.
function sendTyped(watch: Watch, seq: number, sessionId: string, payload: Record<string, object>): void {
  enqueue(watch, 0, { seq: String(seq), sessionId, ...payload });
}

test("an engine_text event reloads nothing, while an event of a kind the page does not know reloads the rows", (t) =>
  withPage(t.signal, async (root, start) => {
    mockTimers(t, ["setInterval", "setTimeout"]);
    const server = fakeServer("api", true);
    server.gate = Promise.resolve();
    const stop = start(root, clientsFor(server), pollMs, mockedRetryMs);
    try {
      await until(
        t.signal,
        () => server.watches.length === 1 && labels(root).includes("api"),
        "the first load and stream",
        { step: turn },
      );
      const panes = server.panesCalls;
      sendTyped(server.watches[0], 7, "s1", {
        engineText: { messageId: "m1", index: 0, kind: "text", text: "so far" },
      });
      await turn();
      t.mock.timers.tick(eventWaitMs);
      // The next event, of no kind the page knows, reloads the rows. Had the text armed a reload, its wait would have run
      // one first.
      server.paneDir = "web";
      await fireEvent(t, server.watches[0], 8);
      await until(t.signal, () => labels(root).includes("web"), "the unknown event's reload", { step: turn });
      assert.equal(server.panesCalls, panes + 1, "the engine_text reloaded the rows");
    } finally {
      stop();
    }
  }));

test("a keydown reports the input age to Presence.Report with the client header", (t) =>
  withPage(t.signal, async (root, start) => {
    const server = fakeServer("api");
    const stop = start(root, clientsFor(server), longPollMs);
    try {
      await until(t.signal, () => labels(root).includes("api"), "the first load");
      document.dispatchEvent(new KeyboardEvent("keydown"));
      // The keydown sends at once. The page may send one more report when App's effect first names the cursor's view,
      // which can land after the keydown, so the test waits for a report rather than for exactly one.
      await until(t.signal, () => server.reports.length >= 1, "the report after the keydown");
      for (const report of server.reports) {
        assert.equal(report.header, clientValue, "a report lacked the client header");
        assert.match(report.inputAgeMs, /^\d+$/, "a report did not carry an age in milliseconds");
      }
    } finally {
      stop();
    }
  }));

// No report has gone out before stop, so a live watch would send this keydown at once.
test("a keydown after stop reports nothing", (t) =>
  withPage(t.signal, async (root, start) => {
    const server = fakeServer("api");
    const stop = start(root, clientsFor(server), longPollMs);
    try {
      await until(t.signal, () => labels(root).includes("api"), "the first load");
      stop();
      document.dispatchEvent(new KeyboardEvent("keydown"));
      await sleep(intervalMs * 10);
      assert.equal(server.reports.length, 0, "a keydown after stop reported");
    } finally {
      stop();
    }
  }));

test("a failed Presence.Report leaves the page without an error line and keeps the rows", (t) =>
  withPage(t.signal, async (root, start) => {
    const server = fakeServer("api");
    server.presenceFails = true;
    const stop = start(root, clientsFor(server), longPollMs);
    try {
      await until(t.signal, () => labels(root).includes("api"), "the first load");
      document.dispatchEvent(new KeyboardEvent("keydown"));
      // As above, a report naming the view may follow the keydown's; the test needs the first to have failed.
      await until(t.signal, () => server.reports.length >= 1, "the failed report");
      await sleep(intervalMs * 10);
      assert.equal(root.querySelector(".error")?.textContent ?? "", "", "a failed report showed an error line");
      assert.ok(labels(root).includes("api"), "the rows went away after a failed report");
    } finally {
      stop();
    }
  }));

test("the start read shows the host in the strip's host part, before any poll tick", (t) =>
  withPage(t.signal, async (root, start) => {
    const server = fakeServer("api");
    // longPollMs means no tick runs, so only the read at start can show the button.
    const stop = start(root, clientsFor(server), longPollMs);
    try {
      // The cursor starts on the pane, which is on another host. A click moves it to the session, whose page names this host.
      await until(t.signal, () => labels(root).includes("notes"), "the notes row", { step: () => act(turn) });
      await act(() => {
        root.querySelector<HTMLElement>('[data-key="session:s1"]')?.click();
      });
      await until(t.signal, () => stripHostOf(root) === "den", "the strip's host part");
    } finally {
      stop();
    }
  }));

test("a refused Host.Status shows no strip host part and no error, while the rows and stream load", (t) =>
  withPage(t.signal, async (root, start) => {
    const server = fakeServer("api", true);
    server.hostFails = true;
    const stop = start(root, clientsFor(server), intervalMs);
    try {
      await until(
        t.signal,
        () => labels(root).includes("api") && server.watches.length === 1,
        "the rows and the stream",
      );
      // G moves the cursor to the session, whose page would name this host if a status had come.
      await until(t.signal, () => labels(root).includes("notes"), "the notes row", { step: () => act(turn) });
      await act(() => {
        root.querySelector<HTMLElement>('[data-key="session:s1"]')?.click();
      });
      // A read starts only once the one before it is handled, so the second read after the stream opens means a refusal
      // from after it has landed. No reload runs with the stream open, so nothing clears the error line after that.
      const readsAtOpen = server.hostCalls;
      await until(t.signal, () => server.hostCalls >= readsAtOpen + 2, "two refused reads with the stream open");
      assert.equal(hostPartShown(root), false, "a refused Host.Status drew a host part in the strip");
      assert.equal(errorText(root), "", "a refused Host.Status showed in the error line");
    } finally {
      stop();
    }
  }));

test("a Host.Status that starts failing takes the strip's host part away", (t) =>
  withPage(t.signal, async (root, start) => {
    const server = fakeServer("api", true);
    const stop = start(root, clientsFor(server), intervalMs);
    try {
      await until(t.signal, () => labels(root).includes("notes"), "the notes row", { step: () => act(turn) });
      await act(() => {
        root.querySelector<HTMLElement>('[data-key="session:s1"]')?.click();
      });
      await until(t.signal, () => stripHostOf(root) === "den", "the strip's host part");
      server.hostFails = true;
      await until(t.signal, () => !hostPartShown(root), "the strip's host part gone after a refused read");
    } finally {
      stop();
    }
  }));

test("each poll tick reads Host.Status while the stream is down", (t) =>
  withPage(t.signal, async (root, start) => {
    const server = fakeServer("api", true);
    server.storeSeq = 0n;
    const stop = start(root, clientsFor(server), intervalMs);
    try {
      await until(t.signal, () => server.hostCalls >= 2 && server.watches.length === 0, "ticks with the stream down");
    } finally {
      stop();
    }
  }));

test("a tick during a slow Host.Status starts no second read", (t) =>
  withPage(t.signal, async (root, start) => {
    const server = fakeServer("api");
    let release: () => void = () => {};
    server.hostGate = new Promise<void>((resolve) => {
      release = resolve;
    });
    const stop = start(root, clientsFor(server), intervalMs);
    try {
      await until(t.signal, () => server.hostCalls === 1, "the first read");
      // With the stream down every tick reloads the rows, so three Panes.List calls mean at least two ticks ran.
      const panesAtFirstRead = server.panesCalls;
      await until(t.signal, () => server.panesCalls >= panesAtFirstRead + 3, "ticks while the first read is in flight");
      assert.equal(server.hostCalls, 1, "a tick started a second read while the first was in flight");
      // G moves the cursor to the session, whose page names the host once the read lands.
      await until(t.signal, () => labels(root).includes("notes"), "the notes row", { step: () => act(turn) });
      await act(() => {
        root.querySelector<HTMLElement>('[data-key="session:s1"]')?.click();
      });
      release();
      await until(t.signal, () => stripHostOf(root) === "den", "the host after release");
    } finally {
      release();
      stop();
    }
  }));

// narrowWidth is a window under the 760px the wide layout starts at. In the wide layout a row's click hides the inbox,
// and the list's keys then pop it out rather than move the cursor. Under 760px a row's page draws alone, the list hidden
// behind it, and the list's keys still move the cursor, so the test that presses j runs narrow.
const narrowWidth = 700;

// settle is the wait between checks in a test whose timers are mocked: act applies the renders the page has queued, and
// the turn after it lets the answers the fake server has queued reach the page. It waits on no timer.
function settle(): Promise<void> {
  return act(turn);
}

// cursorKey is the key of the row the cursor rests on, or null when none does.
function cursorKey(root: HTMLElement): string | null {
  return root.querySelector(".row.cur")?.getAttribute("data-key") ?? null;
}

// rowDrawn reports whether the list draws the row under key.
function rowDrawn(root: HTMLElement, key: string): boolean {
  return root.querySelector(`[data-key="${key}"]`) !== null;
}

// viewOn is the view the list shows, which its rows name in data-list.
function viewOn(root: HTMLElement): string {
  return root.querySelector(".inbox-rows")?.getAttribute("data-list") ?? "";
}

// answeringServer is a fake server whose Panes.List answers at once. Without a gate, Panes.List waits on a timer, which a
// test with mocked timers would wait on forever.
function answeringServer(): FakeServer {
  const server = fakeServer("api");
  server.gate = Promise.resolve();
  return server;
}

// holdLists holds the answer of Panes.List until the test releases it, so the page's first render shows no rows. It returns
// the release.
function holdLists(server: FakeServer): () => void {
  let release: () => void = () => {};
  server.gate = new Promise<void>((resolve) => {
    release = resolve;
  });
  return () => release();
}

// clickRow clicks the row under key, which moves the cursor to it, then blurs what the click focused: a click on a row
// focuses its reply box, and the keys would type into it.
async function clickRow(root: HTMLElement, key: string): Promise<void> {
  const row = root.querySelector(`[data-key="${key}"]`);
  assert.ok(row, `no row under ${key}`);
  await act(() => {
    row.dispatchEvent(new Event("click", { bubbles: true }));
  });
  await act(() => {
    if (document.activeElement instanceof HTMLElement) {
      document.activeElement.blur();
    }
  });
}

// press sends one keydown to the document, as a key press does, and lets the page apply what it changed.
async function press(key: string): Promise<void> {
  await act(() => {
    document.dispatchEvent(new KeyboardEvent("keydown", { key, cancelable: true }));
  });
}

// openAfterArrival loads the page at hash over server, with its rows held, so the first render shows none. It then lets the
// rows answer, and waits until the cursor rests on key.
async function openAfterArrival(
  signal: AbortSignal,
  root: HTMLElement,
  start: typeof startPage,
  server: FakeServer,
  hash: string,
  key: string,
): Promise<void> {
  window.history.replaceState(null, "", hash);
  const release = holdLists(server);
  start(root, clientsFor(server), longPollMs);
  assert.equal(cursorKey(root), null, "the page opened an entry before its rows answered");
  release();
  await until(signal, () => cursorKey(root) === key, `the page for ${key}`, { step: settle });
}

test("HashRoute: a loaded session address opens its row once the rows arrive after the first render", (t) => {
  mockTimers(t, ["setTimeout", "setInterval"]);
  return withPage(t.signal, (root, start) =>
    openAfterArrival(t.signal, root, start, fakeServer("api"), "#/inbox/session/s1", "session:s1"),
  );
});

test("HashRoute: a loaded pane address whose id is %3 opens its row once the rows arrive after the first render", (t) => {
  mockTimers(t, ["setTimeout", "setInterval"]);
  return withPage(t.signal, (root, start) => {
    const server = fakeServer("api");
    server.extraPanes = [paneOf("%3", "three")];
    return openAfterArrival(t.signal, root, start, server, "#/inbox/pane/box/%253", "pane:box:%3");
  });
});

test("InboxTree: an old project address whose pane the answered rows lack opens the inbox, and the hash becomes the inbox", (t) => {
  mockTimers(t, ["setTimeout", "setInterval"]);
  return withPage(t.signal, async (root, start) => {
    const before = window.history.length;
    window.history.replaceState(null, "", "#/project/pane/box/%259");
    start(root, clientsFor(answeringServer()), longPollMs);
    await until(t.signal, () => window.location.hash === "#/inbox", "the hash rewritten to the inbox", {
      step: settle,
    });
    assert.equal(viewOn(root), "inbox", "the page does not show the inbox");
    assert.equal(window.history.length, before, "the fallback added a history entry");
  });
});

test("HashRoute: a malformed percent escape in the hash opens the inbox", (t) => {
  mockTimers(t, ["setTimeout", "setInterval"]);
  return withPage(t.signal, async (root, start) => {
    window.history.replaceState(null, "", "#/archived/session/%E0%A4%A");
    start(root, clientsFor(answeringServer()), longPollMs);
    await until(t.signal, () => rowDrawn(root, "pane:box:%1"), "the rows", { step: settle });
    assert.equal(viewOn(root), "inbox", "the page does not show the inbox");
  });
});

test("HashRoute: two clicks separated by inert j keys leave two entries, and Back returns to the first", (t) => {
  mockTimers(t, ["setTimeout", "setInterval"]);
  return withPage(t.signal, async (root, start, view) => {
    view.happyDOM.setViewport({ width: narrowWidth, height: 800 });
    const server = answeringServer();
    server.extraPanes = [paneOf("%3", "three"), paneOf("%4", "four"), paneOf("%5", "five")];
    start(root, clientsFor(server), longPollMs);
    await until(t.signal, () => rowDrawn(root, "pane:box:%5") && rowDrawn(root, "session:s1"), "the rows", {
      step: settle,
    });
    // The cursor rests on the first row, so the click is on another row, and typing j leaves it there.
    const before = window.history.length;
    await clickRow(root, "pane:box:%3");
    await settle();
    assert.equal(cursorKey(root), "pane:box:%3", "the click did not move the cursor to the clicked row");
    assert.equal(window.history.length, before + 1, "the click did not add one entry");
    for (const key of ["j", "j", "j"]) {
      await press(key);
    }
    await settle();
    assert.equal(cursorKey(root), "pane:box:%3");
    assert.equal(window.history.length, before + 1);
    await clickRow(root, "pane:box:%1");
    await settle();
    assert.equal(window.history.length, before + 2);
    window.history.back();
    await until(
      t.signal,
      () => window.location.hash === "#/inbox/pane/box/%253" && cursorKey(root) === "pane:box:%3",
      "Back to the clicked row",
      { step: settle },
    );
  });
});

test("HashRoute: after a loaded session address opens and a click opens another row, Back reopens the loaded row", (t) => {
  mockTimers(t, ["setTimeout", "setInterval"]);
  return withPage(t.signal, async (root, start) => {
    window.history.replaceState(null, "", "#/inbox/session/s1");
    start(root, clientsFor(answeringServer()), longPollMs);
    await until(t.signal, () => cursorKey(root) === "session:s1", "the loaded session under the cursor", {
      step: settle,
    });
    await clickRow(root, "pane:box:%1");
    await until(t.signal, () => cursorKey(root) === "pane:box:%1", "the clicked row under the cursor", {
      step: settle,
    });
    window.history.back();
    await until(
      t.signal,
      () => window.location.hash === "#/inbox/session/s1" && cursorKey(root) === "session:s1",
      "Back to the loaded session",
      { step: settle },
    );
  });
});

test("HashRoute: a page loaded with no hash writes no history", (t) => {
  mockTimers(t, ["setTimeout", "setInterval"]);
  return withPage(t.signal, async (root, start) => {
    const before = window.history.length;
    start(root, clientsFor(answeringServer()), longPollMs);
    await until(t.signal, () => rowDrawn(root, "pane:box:%1"), "the rows", { step: settle });
    assert.equal(window.location.hash, "", "the page wrote a hash");
    assert.equal(window.history.length, before, "the bare load added a history entry");
  });
});

test("A restart cannot replace a window's session with a neighbouring conversation", (t) =>
  withPage(t.signal, async (root, start) => {
    const server = fakeServer("api");
    const hash = "#/inbox/session/my-work";
    window.history.replaceState(null, "", hash);
    server.headless = [headlessSession("my-work", "Widget fixes")];
    const failed = [headlessPath];
    const clients = createClients(createTransport({ baseUrl: "https://vada.test", fetch: failing(server, failed) }));
    start(root, clients, intervalMs);
    await until(t.signal, () => server.panesCalls >= 2, "the second read");
    assert.equal(window.location.hash, hash);
    failed.length = 0;
    await until(t.signal, () => cursorKey(root) === "session:my-work", "the recovered session");
    await settle();
    assert.equal(cursorKey(root), "session:my-work");
    assert.equal(document.title, "Widget fixes · Vada");
    const before = labels(root);
    failed.push(headlessPath);
    const calls = server.panesCalls;
    await until(t.signal, () => server.panesCalls >= calls + 2, "the interrupted reload");
    assert.deepEqual(labels(root), before);
    assert.equal(cursorKey(root), "session:my-work");
    assert.equal(window.location.hash, hash);
    failed.length = 0;
    server.headless = [headlessSession("my-work", "Renamed")];
    await until(t.signal, () => document.title === "Renamed · Vada", "a renamed session");
    server.headless = [headlessSession("my-work", "Vada")];
    await until(t.signal, () => document.title === "Vada", "a session named Vada");
    await clickRow(root, "pane:box:%1");
    assert.equal(document.title, "api · Vada");
  }));

test("Reloading a bare window keeps its conversation when an earlier project arrives", (t) =>
  withPage(t.signal, async (root, start) => {
    const server = fakeServer("widget");
    const stop = start(root, clientsFor(server), longPollMs);
    await until(t.signal, () => document.title === "widget · Vada", "the implicit selection");
    assert.equal(window.history.state?.vada, "#/inbox/pane/box/%251");
    stop();
    server.extraPanes = [paneOf("%2", "api")];
    start(root, clientsFor(server), longPollMs);
    await until(t.signal, () => rowDrawn(root, "pane:box:%2") && cursorKey(root) === "pane:box:%1", "the original pane with both projects drawn");
    await settle();
    assert.equal(cursorKey(root), "pane:box:%1");
    assert.equal(window.location.hash, "");
    assert.equal(document.title, "widget · Vada");
    await clickRow(root, "pane:box:%2");
    assert.equal(document.title, "api · Vada");
    window.history.back();
    await until(t.signal, () => window.location.hash === "" && cursorKey(root) === "pane:box:%1", "Back to the original pane");
  }));

test("Reloading an ended conversation opens its ended line", (t) =>
  withPage(t.signal, async (root, start) => {
    const server = fakeServer("api");
    const ended = { ...headlessSession("s2", "Notes"), ended: true, endedAt: "51" };
    server.headless = [ended];
    window.history.replaceState(null, "", "#/inbox/session/s2");
    start(root, clientsFor(server), longPollMs);
    await until(t.signal, () => cursorKey(root) === "session:s2", "the ended conversation");
    assert.equal(window.location.hash, "#/inbox/session/s2");
    assert.equal(document.title, "Notes · Vada");
  }));

test("A quiet Shipper refreshes on an equal-sequence event and recovers a missed hint after reconnect", t =>
  withPage(t.signal, async (root, start) => {
    const server = fakeServer("api", true);
    const ship = {...headlessSession("ship","app"), serviceRole:"shipper", repositoryId:"opaque", roleStatus:"Idle"};
    server.headless = [ship];
    const stop = start(root, clientsFor(server), longPollMs, retryMs);
    const status = () => root.querySelector(".service-status")?.textContent;
    try {
      await until(t.signal, () => server.watches.length === 1 && status() === "Idle", "initial Shipper status");
      const watch = server.watches[0];
      ship.roleStatus = "Held";
      enqueue(watch, 0, {seq:String(watch.after), sessionId:ship.id, engineChanged:{}});
      await until(t.signal, () => status() === "Held", "status without a new stored event");
      ship.roleStatus = "In review";
      failStream(watch, "unavailable");
      await until(t.signal, () => server.watches.length === 2 && status() === "In review", "reconnected status");
      assert.equal(server.watches[1].after, watch.after);
    } finally {
      stop();
    }
  }));

test("Desktop polls share a held initial inventory read", t =>
  withPage(t.signal, async (root, start) => {
    mockTimers(t, ["setInterval"]);
    const server = fakeServer("api");
    let release!: () => void;
    server.gate = new Promise<void>(resolve => { release = resolve; });
    const { bridge } = fixture();
    const stop = start(root, clientsFor(server), 5000, retryMs, window, undefined, { bridge });
    try {
      await until(t.signal, () => server.panesCalls === 1, "initial inventory", { step: turn });
      t.mock.timers.tick(5000);
      await act(turn);
      assert.equal(server.panesCalls, 1);
    } finally {
      release();
      stop();
    }
  }));

test("Desktop live changes refresh after foregrounding over a stalled poll", t =>
  withPage(t.signal, async (root, start) => {
    mockTimers(t, ["setInterval", "setTimeout"]);
    const server = fakeServer("api", true);
    server.gate = Promise.resolve();
    const ship = { ...headlessSession("ship", "app"), serviceRole: "shipper", repositoryId: "opaque", roleStatus: "Idle" };
    server.headless = [ship];
    const { bridge, state } = fixture();
    const home = newTab({ kind: "inbox" }, []);
    state.windows[0].tabs = [home];
    state.windows[0].selected = home.id;
    const stop = start(root, clientsFor(server), 5000, retryMs, window, undefined, { bridge });
    const status = () => root.querySelector(".service-status")?.textContent;
    let release = () => {};
    try {
      const conversations = () => [...root.querySelectorAll("button")].find(b => b.textContent === "Conversations");
      await until(t.signal, () => !!conversations(), "Field mounted", {step:turn});
      await act(() => conversations()!.click());
      await until(t.signal, () => server.watches.length === 1 && status() === "Idle", "initial desktop Shipper", { step: turn });
      release = holdLists(server);
      t.mock.timers.tick(5000);
      await until(t.signal, () => server.panesInFlight === 1, "held desktop poll", { step: turn });
      server.gate = Promise.resolve();
      ship.roleStatus = "Held";
      for (const value of ["hidden", "visible"]) {
        Object.defineProperty(document, "visibilityState", { configurable: true, value });
        document.dispatchEvent(new Event("visibilitychange"));
      }
      await until(t.signal, () => server.watches.length === 2 && status() === "Held", "foreground inventory", { step: turn });
      const watch = server.watches[1];
      ship.roleStatus = "In review";
      enqueue(watch, 0, { seq: String(watch.after), sessionId: ship.id, engineChanged: {} });
      await act(turn);
      t.mock.timers.tick(100);
      await act(turn);
      assert.equal(status(), "In review");
      ship.roleStatus = "Released";
      t.mock.timers.tick(5000);
      await act(turn);
      assert.equal(status(), "Released");
      assert.equal(server.panesInFlight, 1);
      release();
      await act(turn);
      assert.equal(status(), "Released");
    } finally {
      release();
      stop();
    }
  }));
