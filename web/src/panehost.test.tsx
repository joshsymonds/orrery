import assert from "node:assert/strict";
import { test } from "node:test";

import { createClients, createTransport } from "./client";
import { start } from "./main";
import { until } from "./testwait";
import { installTestDom, removeTestDom, teardownOnce } from "./testdom";

// These tests open a pane row on a page whose serve routes each pane call by the host it names, as serve does once
// hosts.toml lists a host besides the controller's: a pane call that names no host is refused invalid_argument.

const panesListPath = "/orrery.v1.Panes/List";
const sessionsListPath = "/orrery.v1.Sessions/List";
const panesWatchPath = "/orrery.v1.Panes/WatchConversation";
// A poll interval far longer than any test waits, so the rows load once, when the page starts.
const longPollMs = 60_000;
const retryMs = 5;

// FakeServe answers the pane list with one pane on host, and records the body of each pane stream the page opens. A
// stream that names the pane's host gets one reset delta; one that names no host is refused as serve refuses it.
interface FakeServe {
  fetch: typeof globalThis.fetch;
  streams: Record<string, unknown>[];
}

function fakeServe(host: string): FakeServe {
  const serve: FakeServe = {
    streams: [],
    fetch: async (input, init) => {
      const request = new Request(input, init);
      const path = new URL(request.url).pathname;
      if (path === panesListPath) {
        return json({ panes: [pane(host)] });
      }
      if (path === sessionsListPath || path === "/orrery.v1.Sessions/ListHeadless") {
        return json({ sessions: [], seq: "0" });
      }
      if (path === panesWatchPath) {
        const body = decodeRequest(new Uint8Array(await request.arrayBuffer()));
        serve.streams.push(body);
        if ((body.host ?? "") === "") {
          return streamOf(envelope(2, { error: { code: "invalid_argument", message: "pane call names no host" } }));
        }
        return streamOf(
          envelope(0, { transcript: "t1", seq: "9", reset: true, items: [{ kind: "reply", time: "40", text: "capacity notes" }] }),
        );
      }
      return new Response("{}", { status: 404, headers: { "content-type": "application/json" } });
    },
  };
  return serve;
}

function pane(host: string): object {
  return {
    id: "%1",
    host,
    session: "orrery",
    label: "Orrery host capacity fix",
    cwd: "/work/orrery",
    state: "done",
    summary: "",
    question: "",
    claudeSession: "claude-1",
    changed: "40",
    seen: "40",
  };
}

function json(body: unknown): Response {
  return new Response(JSON.stringify(body), { status: 200, headers: { "content-type": "application/json" } });
}

// streamOf answers a server-streaming call with frames and leaves the stream open after them, as a live stream stays.
function streamOf(...frames: Uint8Array[]): Response {
  const body = new ReadableStream<Uint8Array>({
    start: (controller) => {
      for (const frame of frames) {
        controller.enqueue(frame);
      }
    },
  });
  return new Response(body, { status: 200, headers: { "content-type": "application/connect+json" } });
}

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

async function withPage(
  signal: AbortSignal,
  host: string,
  check: (root: HTMLElement, serve: FakeServe) => Promise<void>,
): Promise<void> {
  const window = installTestDom();
  const root = document.createElement("div");
  const serve = fakeServe(host);
  const stop = start(
    root,
    createClients(createTransport({ baseUrl: "https://orrery.test", fetch: serve.fetch })),
    longPollMs,
    retryMs,
  );
  const teardown = teardownOnce(signal, async () => {
    stop();
    await removeTestDom(window);
  });
  try {
    await check(root, serve);
  } finally {
    await teardown();
  }
}

function readerText(root: HTMLElement): string {
  return root.querySelector(".reader")?.textContent ?? "";
}

test("PaneHost: a pane row's conversation stream names the pane's host, and its conversation draws", (t) =>
  withPage(t.signal, "vermissian", async (root, serve) => {
    await until(t.signal, () => serve.streams.length === 1, "the pane's stream");
    assert.equal(serve.streams[0].host, "vermissian", "the stream did not name the pane's host");
    assert.equal(serve.streams[0].pane, "%1");
    await until(t.signal, () => readerText(root).includes("capacity notes"), "the pane's conversation");
  }));

test("PaneHost: a pane stream serve refuses shows the refusal in the reader in place of loading", (t) =>
  withPage(t.signal, "", async (root) => {
    await until(
      t.signal,
      () => root.querySelector(".reader-loading")?.textContent === "could not load the conversation: pane call names no host",
      "the refusal in the reader",
    );
  }));
