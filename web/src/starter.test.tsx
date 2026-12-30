import assert from "node:assert/strict";
import { test } from "node:test";

import { create } from "@bufbuild/protobuf";
import { Code, ConnectError, createRouterTransport } from "@connectrpc/connect";
import { render } from "preact";
import { act } from "preact/test-utils";

import type { Clients } from "./actions";
import { createClients } from "./client";
import {
  Control,
  Picker,
  Host,
  type StartRequest,
  StartResponseSchema,
} from "./gen/vada/v1/vada_pb";
import { Starter } from "./starter";
import { assertNone, installTestDom, removeTestDom, teardownOnce } from "./testdom";
import { turn, until } from "./testwait";

// Synthetic places only: invented hosts and folders. brine is the host that does not answer, so it is not reachable.
const reachable = ["halyard", "dock"];
const api = { host: "halyard", dir: "/work/api" };
const web = { host: "dock", dir: "/work/web" };
const unreachable = { host: "brine", dir: "/work/ops" };
const prompt = "fix the flaky api test";

class FakeServices {
  constructor(private readonly folders?: string[]) {}
  readonly proposeCalls: string[] = [];
  readonly startCalls: StartRequest[] = [];
  startError: ConnectError | null = null;
  readonly clients: Clients = createClients(createRouterTransport(router => {
    router.service(Host, {
      status: request => ({ hosts: [api, web, unreachable].map(({host, dir}) => ({
        name: host, reachable: reachable.includes(host), folders: request.includeFolders ? this.folders ?? [dir] : [],
      })) }),
    });
    router.service(Picker, { propose: request => { this.proposeCalls.push(request.text); return {}; } });
    router.service(Control, {
      start: request => {
        this.startCalls.push(request);
        if (this.startError) throw this.startError;
        return create(StartResponseSchema, {id: "sess-new"});
      },
    });
  }));
}

// Opening is what the Starter is opened with: a folder and a host given, whether it is a sheet, and what it reports.
interface Opening {
  folders?: string[];
  defaultHost?: string;
  folder?: string;
  host?: string;
  sheet?: boolean;
  onStarted?: (session: string) => void;
  onClose?: () => void;
}

// withStarter opens the Starter in a fresh DOM over a fake server. It is unmounted and its DOM removed when the test ends,
// or as soon as signal aborts if it times out first.
async function withStarter(
  signal: AbortSignal,
  opening: Opening,
  check: (container: HTMLElement, services: FakeServices) => Promise<void>,
): Promise<void> {
  const window = installTestDom();
  const container = document.createElement("div");
  document.body.append(container);
  const teardown = teardownOnce(signal, async () => {
    await act(() => {
      render(null, container);
    });
    container.remove();
    await removeTestDom(window);
  });
  const services = new FakeServices(opening.folders);
  try {
    await act(() => {
      render(
        <Starter
          clients={services.clients}
          hosts={reachable}
          defaultHost={opening.defaultHost ?? api.host}
          folder={opening.folder}
          host={opening.host}
          sheet={opening.sheet ?? false}
          onStarted={opening.onStarted ?? (() => {})}
          onClose={opening.onClose ?? (() => {})}
        />,
        container,
      );
    });
    await check(container, services);
  } finally {
    await teardown();
  }
}

// untilTurn waits for check one setImmediate turn at a time inside act, so the renders each turn lets through are applied.
// It reads no clock and arms no timer.
function untilTurn(signal: AbortSignal, check: () => boolean, what: string): Promise<void> {
  return until(signal, check, what, { step: () => act(turn) });
}

function promptBox(container: HTMLElement): HTMLTextAreaElement {
  const box = container.querySelector<HTMLTextAreaElement>('textarea[aria-label="Prompt"]');
  assert.ok(box, "the Starter has its prompt field");
  return box;
}

function folderBox(container: HTMLElement): HTMLInputElement {
  const box = container.querySelector<HTMLInputElement>('input[aria-label="Folder"]');
  assert.ok(box, "the Starter has its folder field");
  return box;
}

function hostSelect(container: HTMLElement): HTMLSelectElement {
  const select = container.querySelector<HTMLSelectElement>('select[aria-label="Host"]');
  assert.ok(select, "the Starter has its host choice");
  return select;
}

function startButton(container: HTMLElement): HTMLButtonElement {
  const button = container.querySelector<HTMLButtonElement>("button.primary");
  assert.ok(button, "the Starter has its Start the session button");
  return button;
}

// optionsOf lists the directories in the listbox, in the order drawn; none when no listbox is drawn.
function optionsOf(container: HTMLElement): HTMLButtonElement[] {
  return [...container.querySelectorAll<HTMLButtonElement>('[role="listbox"] [role="option"]')];
}

// textOf is the text the container draws.
function textOf(container: HTMLElement): string {
  return container.textContent ?? "";
}

// alertTexts lists the text of each line in the error role.
function alertTexts(container: HTMLElement): string[] {
  return [...container.querySelectorAll('[role="alert"]')].map((element) => element.textContent ?? "");
}

async function typeInto(box: HTMLInputElement | HTMLTextAreaElement, text: string): Promise<void> {
  await act(() => {
    box.value = text;
    box.dispatchEvent(new Event("input", { bubbles: true }));
  });
}

async function pressKey(element: Element, key: string, init: KeyboardEventInit = {}): Promise<void> {
  await act(() => {
    element.dispatchEvent(new KeyboardEvent("keydown", { key, bubbles: true, cancelable: true, ...init }));
  });
}

async function click(element: HTMLElement): Promise<void> {
  await act(() => {
    element.dispatchEvent(new Event("click", { bubbles: true }));
  });
}

async function chooseValue(select: HTMLSelectElement, value: string): Promise<void> {
  await act(() => {
    select.value = value;
    select.dispatchEvent(new Event("change", { bubbles: true }));
  });
}

test("Starter: Sol + Daybreak submits once and remains editable after refusal", (t) =>
  withStarter(t.signal, { folder: api.dir }, async (container, services) => {
    const harness = container.querySelector<HTMLSelectElement>('select[aria-label="Harness"]');
    const model = container.querySelector<HTMLInputElement>('input[aria-label="Model"]');
    assert.ok(harness && model);
    await typeInto(promptBox(container), prompt);
    const sol = container.querySelector<HTMLButtonElement>('[aria-label="GPT-6 Sol + Daybreak"]');
    assert.ok(sol);
    await click(sol);
    assert.equal(harness.value, "codex");
    assert.equal(model.value, "gpt-6-sol+daybreak");
    assert.equal(services.startCalls.length, 0);
    services.startError = new ConnectError("unsupported model", Code.InvalidArgument);
    await click(startButton(container));
    await act(turn);
    assert.match(alertTexts(container)[0], /unsupported model/);
    assert.equal(model.value, "gpt-6-sol+daybreak");
    await chooseValue(harness, "claude");
    assert.equal(model.value, "");
    assert.deepEqual(services.startCalls.map(call => [call.harness, call.model]), [["codex", "gpt-6-sol+daybreak"]]);
  }));

test("Starter: harness and model are independent overrides, editable after refusal on the phone", (t) =>
  withStarter(t.signal, { folder: api.dir, sheet: true }, async (container, services) => {
    const harness = container.querySelector<HTMLSelectElement>('select[aria-label="Harness"]');
    const model = container.querySelector<HTMLInputElement>('input[aria-label="Model"]');
    assert.ok(harness, "the Starter offers a harness choice");
    assert.ok(model, "the Starter accepts a native model ID");
    assert.deepEqual([...harness.options].map((option) => [option.value, option.textContent]), [
      ["", "Default"], ["claude", "Claude Code"], ["codex", "Codex"],
      ["antigravity", "Google Antigravity"], ["muse", "Meta Muse Code"],
    ]);
    assert.equal(harness.value, "");
    assert.equal(model.value, "");
    await typeInto(promptBox(container), prompt);
    services.startError = new ConnectError("unsupported model", Code.InvalidArgument);
    await chooseValue(harness, "codex");
    await typeInto(model, "  example-native  ");
    await click(startButton(container));
    await act(turn);
    assert.match(alertTexts(container)[0], /unsupported model/);
    assert.equal(harness.value, "codex");
    assert.equal(model.value, "  example-native  ");
    await chooseValue(harness, "claude");
    await typeInto(model, "  ");
    await click(startButton(container));
    await act(turn);
    await chooseValue(harness, "");
    await typeInto(model, "example-model-only");
    services.startError = null;
    await click(startButton(container));
    await act(turn);
    assert.deepEqual(services.startCalls.map((call) => [call.harness, call.model]), [
      ["codex", "example-native"], ["claude", ""], ["", "example-model-only"],
    ]);
    assert.equal(new Set(services.startCalls.map((call) => call.id)).size, 1);
    assert.deepEqual(alertTexts(container), []);
  }));

test("Starter ranks names before worktrees and parent matches and resets a scrolled list", (t) => {
  const folders = ["/work/archive/tide-a", "/work/my-tide", "/work/tide-runner", "/work/tide.dev",
    "/work/Tide/tools", "/work/Tide/ui", "/work/archive/tide", "/work/Tide", "/work/my-tide/bin"];
  return withStarter(t.signal, { folders }, async container => {
    const field = folderBox(container);
    const paths = () => optionsOf(container).map(option => option.title);
    const list = () => container.querySelector<HTMLElement>('[role="listbox"]')!;
    await typeInto(field, "");
    await untilTurn(t.signal, () => paths().length === folders.length, "all folders");
    assert.deepEqual(paths(), folders);
    await typeInto(field, "tid");
    assert.equal(paths()[0], "/work/Tide");
    list().scrollTop = 120;
    await pressKey(field, "ArrowDown");
    await typeInto(field, " TIDE ");
    assert.equal(list().scrollTop, 0);
    assert.deepEqual(paths(), ["/work/Tide", "/work/archive/tide", "/work/tide.dev", "/work/tide-runner",
      "/work/archive/tide-a", "/work/my-tide", "/work/Tide/ui", "/work/my-tide/bin", "/work/Tide/tools"]);
    await pressKey(field, "Enter");
    assert.equal(field.value, "/work/Tide");
    await typeInto(field, "tide/");
    assert.deepEqual(paths(), ["/work/Tide/ui", "/work/Tide/tools"]);
    await typeInto(field, "/work/Tide/to");
    assert.deepEqual(paths(), ["/work/Tide/tools"]);
  });
});

test("Starter completes on the selected machine and Enter sends one prompt without a proposal", (t) =>
  withStarter(t.signal, {}, async (container, services) => {
    assert.deepEqual([...hostSelect(container).options].map(option => option.value), ["", ...reachable]);
    await typeInto(folderBox(container), "API");
    await untilTurn(t.signal, () => optionsOf(container).length === 1, "controller folders");
    assert.equal(optionsOf(container)[0].getAttribute("aria-label"), api.dir);
    assert.equal(optionsOf(container)[0].querySelector(".folder-copy strong")?.textContent, api.dir.split("/").pop());
    assert.equal(optionsOf(container)[0].querySelector(".folder-copy span")?.textContent, "/work/");
    await chooseValue(hostSelect(container), web.host);
    await typeInto(folderBox(container), "we");
    assert.equal(optionsOf(container).length, 1);
    assert.equal(optionsOf(container)[0].getAttribute("aria-label"), web.dir);
    assert.equal(optionsOf(container)[0].querySelector(".folder-copy strong")?.textContent, web.dir.split("/").pop());
    assert.equal(optionsOf(container)[0].querySelector(".folder-copy span")?.textContent, "/work/");
    await pressKey(folderBox(container), "ArrowDown");
    await pressKey(folderBox(container), "Enter");
    assert.equal(folderBox(container).value, web.dir);
    assert.equal(startButton(container).disabled, true);
    await typeInto(promptBox(container), prompt);
    await pressKey(promptBox(container), "Enter", {shiftKey:true});
    assert.equal(services.startCalls.length, 0);
    await pressKey(promptBox(container), "Enter");
    await untilTurn(t.signal, () => services.startCalls.length === 1, "start");
    const [call] = services.startCalls;
    assert.deepEqual([call.host, call.dir, call.prompt], [web.host, web.dir, prompt]);
    assert.match(call.id, /^[0-9a-f]{32}$/);
    assert.deepEqual(services.proposeCalls, []);
  }));

test("Starter keeps an offline project on its host and allows a full path on a live machine", (t) =>
  withStarter(t.signal, {host:unreachable.host, folder:unreachable.dir}, async (container, services) => {
    await typeInto(promptBox(container), prompt);
    assert.ok(startButton(container).disabled);
    await chooseValue(hostSelect(container), web.host);
    assert.equal(folderBox(container).value, "");
    await typeInto(folderBox(container), "/work/web/deeper path");
    await click(startButton(container));
    await untilTurn(t.signal, () => services.startCalls.length === 1, "typed path");
    assert.equal(services.startCalls[0].dir, "/work/web/deeper path");
  }));

test("HostsWebStarter: a refused Start keeps everything and shows why, and the retry names the same start id", (t) => {
  const started: string[] = [];
  return withStarter(t.signal, { onStarted: (session) => started.push(session) }, async (container, services) => {
    await typeInto(folderBox(container), api.dir);
    services.startError = new ConnectError("failed_precondition: dir is not under home", Code.FailedPrecondition);
    await typeInto(promptBox(container), prompt);
    await click(startButton(container));
    await untilTurn(t.signal, () => alertTexts(container).length === 1, "the refusal is said");
    assert.match(alertTexts(container)[0], /dir is not under home/);
    assert.equal(promptBox(container).value, prompt, "the prompt is kept");
    assert.equal(folderBox(container).value, "/work/api", "the folder is kept");
    assert.deepEqual(started, [], "no session is reported");
    services.startError = null;
    await click(startButton(container));
    await untilTurn(t.signal, () => started.length === 1, "the retried session is reported");
    assert.equal(services.startCalls.length, 2);
    assert.equal(services.startCalls[1].id, services.startCalls[0].id, "the retry names the same start id");
  });
});

test("HostsWebStarter: given a folder and a host, it opens with them typed, and Start is on once the prompt has words", (t) =>
  withStarter(t.signal, { folder: "/work/api", host: "dock" }, async (container) => {
    assertNone(container.querySelector('[role="listbox"]'), "no proposal is listed when the place is given");
    assert.equal(hostSelect(container).value, "dock", "the given host is chosen");
    assert.equal(folderBox(container).value, "/work/api", "the given folder is typed");
    assert.equal(startButton(container).disabled, true, "Start is off until the prompt has words");
    await typeInto(promptBox(container), prompt);
    assert.equal(startButton(container).disabled, false, "Start is on once the prompt has words");
  }));

test("HostsWebStarter: Escape closes it", (t) => {
  let closes = 0;
  return withStarter(t.signal, { onClose: () => (closes += 1) }, async (container) => {
    await pressKey(promptBox(container), "Escape");
    assert.equal(closes, 1, "Escape closes the Starter once");
  });
});

test("Fleet default leaves placement to the server, even with a live controller first", t =>
  withStarter(t.signal, { defaultHost: web.host }, async (container, services) => {
    assert.match(hostSelect(container).selectedOptions[0].textContent ?? "", /dock/);
    await typeInto(folderBox(container), "web");
    await untilTurn(t.signal, () => optionsOf(container).length === 1, "default host folders");
    await click(optionsOf(container)[0]);
    assert.equal(folderBox(container).value, web.dir);
    await typeInto(promptBox(container), prompt);
    await click(startButton(container));
    await act(turn);
    assert.deepEqual(services.startCalls.map(call => call.host), [""]);
  }));

test("Fleet default offline stays visible until an explicit fallback is chosen", t =>
  withStarter(t.signal, { defaultHost: unreachable.host, folder: unreachable.dir }, async (container, services) => {
    assert.match(hostSelect(container).selectedOptions[0].textContent ?? "", /brine.*offline/);
    await typeInto(promptBox(container), prompt);
    assert.ok(startButton(container).disabled);
    assert.match(textOf(container), /choose another/i);
    await chooseValue(hostSelect(container), api.host);
    await typeInto(folderBox(container), api.dir);
    await click(startButton(container));
    await act(turn);
    assert.deepEqual(services.startCalls.map(call => call.host), [api.host]);
  }));

test("Fleet default and a named choice equal to it have different wire values", t =>
  withStarter(t.signal, { defaultHost: web.host }, async (container, services) => {
    await chooseValue(hostSelect(container), web.host);
    await typeInto(folderBox(container), web.dir);
    await typeInto(promptBox(container), prompt);
    await click(startButton(container));
    await act(turn);
    assert.deepEqual(services.startCalls.map(call => call.host), [web.host]);
  }));
