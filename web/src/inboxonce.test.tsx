import assert from "node:assert/strict";
import { test } from "node:test";

import { render } from "preact";
import { act } from "preact/test-utils";

import { App } from "./app";
import { createClients, createTransport } from "./client";
import type { Address } from "./router";
import type { Row } from "./rows";
import { assertNone, installTestDom, removeTestDom, teardownOnce } from "./testdom";

// Each test's name carries the prefix InboxWebOnce: a conversation is drawn once in the inbox and in the Archived view. The
// App is drawn over invented rows, in a window wide enough for the inbox to draw its rows and its page beside them.

const now = 1000;
const dir = "/home/owner/code/widgets";

// The conversations of the fixture: one in the tree, one behind the ended line, and one archived.
const treeKey = "session:sess-tree";
const behindKey = "session:sess-behind";
const archivedKey = "session:sess-old";
const conversationKeys = [treeKey, behindKey, archivedKey];

// fakeFetch answers every call with an empty message, and holds each conversation stream open.
async function fakeFetch(input: RequestInfo | URL, init?: RequestInit): Promise<Response> {
  const request = new Request(input, init);
  const path = new URL(request.url).pathname;
  await request.text();
  if (path.endsWith("/WatchConversation")) {
    return new Response(new ReadableStream<Uint8Array>(), {
      status: 200,
      headers: { "content-type": "application/connect+json" },
    });
  }
  return new Response("{}", { status: 200, headers: { "content-type": "application/json" } });
}

// row is a headless session of the fixture's directory, in the given state, under the label given, with the fields init
// gives over it.
function row(sessionId: string, state: string, label: string, init: Partial<Row> = {}): Row {
  return {
    putOff: false,
    tool: "",
    id: sessionId,
    kind: "session",
    label,
    project: dir,
    host: "",
    state,
    summary: "",
    question: "",
    questionHash: "",
    changed: 0,
    seen: 0,
    unseen: false,
    archived: false,
    archiveKind: "headless",
    archiveId: sessionId,
    key: `session:${sessionId}`,
    ...init,
  };
}

// fixtureRows are the conversations of the fixture: the tree one, the one behind the ended line, and the archived one.
const fixtureRows: Row[] = [
  row("sess-tree", "done", "Plans the rota"),
  row("sess-behind", "stopped", "Checked the widgets", { ended: true }),
  row("sess-old", "done", "Old plan", { archived: true }),
];

// inboxAddress is the inbox, and archivedAddress the Archived view.
const inboxAddress: Address = { view: "inbox", entry: null };
const archivedAddress: Address = { view: "archived", entry: null };

interface Setup {
  rows: Row[];
  address: Address;
}

// draw renders App over the setup into container.
function draw(container: HTMLElement, setup: Setup): Promise<void> {
  const clients = createClients(createTransport({ baseUrl: "https://orrery.test", fetch: fakeFetch }));
  return act(() => {
    render(
      <App
        rows={setup.rows}
        now={now}
        clients={clients}
        address={setup.address}
        host={null}
        onAddress={() => {}}
      />,
      container,
    );
  });
}

// withApp mounts App over the setup in a fresh DOM and runs check with the container it draws into. App is unmounted and
// the DOM removed when the test ends, or as soon as signal aborts first.
async function withApp(
  signal: AbortSignal,
  setup: Setup,
  check: (container: HTMLElement) => void | Promise<void>,
): Promise<void> {
  const window = installTestDom();
  window.innerWidth = 1600;
  const container = document.createElement("div");
  document.body.append(container);
  const teardown = teardownOnce(signal, async () => {
    await act(() => {
      render(null, container);
    });
    container.remove();
    await removeTestDom(window);
  });
  try {
    await draw(container, setup);
    await check(container);
  } finally {
    await teardown();
  }
}

// press clicks an element and lets Preact draw what the click changed.
async function press(element: HTMLElement): Promise<void> {
  await act(() => {
    element.dispatchEvent(new Event("click"));
  });
}

// shutFold is the first fold the list draws shut: a project's ended line.
const shutFold = '.list section.dir > .dir-kids > button.fold-line[aria-expanded="false"]';

// openEveryFold presses each shut fold until none is shut. Each press opens one fold, and a fold it reveals is pressed in
// turn; the bound is far above the folds the fixture holds.
async function openEveryFold(container: HTMLElement): Promise<void> {
  for (let presses = 0; presses < 8; presses++) {
    const next = container.querySelector<HTMLButtonElement>(shutFold);
    if (next === null) {
      return;
    }
    await press(next);
  }
  assertNone(container.querySelector(shutFold), "a fold stays shut after it is pressed");
}

// listKeys is the data-key of each element the list draws, in order.
function listKeys(container: HTMLElement): string[] {
  return [...container.querySelectorAll<HTMLElement>(".list [data-key]")].map((element) => element.getAttribute("data-key") ?? "");
}

// repeatedConversations is each conversation key the list draws more than once.
function repeatedConversations(container: HTMLElement): string[] {
  const keys = listKeys(container);
  return conversationKeys.filter((key) => keys.filter((drawn) => drawn === key).length > 1);
}

// behindLineKeys is the data-key of each element a project draws after its ended line, in order.
function behindLineKeys(container: HTMLElement): string[] {
  const line = container.querySelector<HTMLElement>(".list section.dir > .dir-kids > button.fold-line");
  assert.ok(line !== null, "the project draws no ended line");
  const keys: string[] = [];
  for (let element = line.nextElementSibling; element !== null; element = element.nextElementSibling) {
    for (const drawn of [element, ...element.querySelectorAll("[data-key]")]) {
      keys.push(drawn.getAttribute("data-key") ?? "");
    }
  }
  return keys;
}

test("InboxWebOnce: no conversation key is drawn twice in the inbox, with every fold open", (t) =>
  withApp(t.signal, { rows: fixtureRows, address: inboxAddress }, async (container) => {
    await openEveryFold(container);
    assert.ok(listKeys(container).includes(treeKey), "the inbox draws no conversation in the tree");
    assert.deepEqual(repeatedConversations(container), [], "a conversation key is drawn twice in the inbox");
  }));

test("InboxWebOnce: no conversation key is drawn twice in the Archived view, with every fold open", (t) =>
  withApp(t.signal, { rows: fixtureRows, address: archivedAddress }, async (container) => {
    await openEveryFold(container);
    assert.ok(listKeys(container).includes(archivedKey), "the Archived view draws no archived conversation");
    assert.deepEqual(repeatedConversations(container), [], "a conversation key is drawn twice in the Archived view");
  }));

test("InboxWebOnce: opening all folds shows each conversation of the inbox once, the ended one after the tree's", (t) =>
  withApp(t.signal, { rows: fixtureRows, address: inboxAddress }, async (container) => {
    await openEveryFold(container);
    assert.deepEqual(listKeys(container), [treeKey, behindKey]);
  }));

test("InboxWebOnce: a conversation in the tree is not drawn behind the ended line", (t) =>
  withApp(t.signal, { rows: fixtureRows, address: inboxAddress }, async (container) => {
    const line = container.querySelector<HTMLButtonElement>(".list section.dir > .dir-kids > button.fold-line");
    assert.ok(line !== null, "the project draws no ended line");
    await press(line);
    assert.deepEqual(behindLineKeys(container), [behindKey], "the ended line does not draw the ended conversation alone");
  }));
