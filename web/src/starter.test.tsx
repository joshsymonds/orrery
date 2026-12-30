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
import { FieldStarter, useFieldStarts, type FieldStart, type FieldStarts, type FieldStarterProps } from "./fieldstarter";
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
  readonly proposeCalls: string[] = [];
  readonly startCalls: StartRequest[] = [];
  startReply?: (request: StartRequest) => Promise<string>;
  startError: ConnectError | null = null;
  readonly clients: Clients = createClients(createRouterTransport(router => {
    router.service(Host, {
      status: request => ({ hosts: [api, web, unreachable].map(({host, dir}) => ({
        name: host, reachable: reachable.includes(host), folders: request.includeFolders ? [dir] : [],
      })) }),
    });
    router.service(Picker, { propose: request => { this.proposeCalls.push(request.text); return {}; } });
    router.service(Control, {
      start: async request => {
        this.startCalls.push(request);
        if (this.startError) throw this.startError;
        return create(StartResponseSchema, {id: await this.startReply?.(request) ?? "sess-new"});
      },
    });
  }));
}

// Opening is what the Starter is opened with: a folder and a host given, whether it is a sheet, and what it reports.
interface Opening {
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
  const services = new FakeServices();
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

const origin = { ...api, project: "p1", name: "Project" };
const square = { x: -3, y: 17 };
const catalog = [
  { harness: "codex", unavailable: false, models: [
    { id: "gpt-6-sol", name: "Sol", preset: false },
    { id: "gpt-6-sol+daybreak", name: "Sol + Daybreak", preset: true },
  ] },
  { harness: "muse", unavailable: true, models: [] },
  { harness: "antigravity", unavailable: false, models: [
    { id: "variant-high", name: "Variant High", preset: false },
  ] },
];

function deferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>(done => { resolve = done; });
  return { promise, resolve };
}

function fieldFixture(container: HTMLElement, services: FakeServices) {
  const confirmed: [FieldStart, boolean][] = [];
  const props: Omit<FieldStarterProps, "starts" | "draftKey"> = {
    clients: services.clients, hosts: reachable, sheet: false, onClose() {}, onPick() {},
    useCatalog: (_, host) => ({ host, loading: false, failed: false, groups: catalog }),
    resolve: async () => origin,
  };
  let starts: FieldStarts;
  function Workspace({ active, scope }: { active?: string; scope: string }) {
    starts = useFieldStarts(services.clients, scope, (snapshot, edited) => confirmed.push([snapshot, edited]));
    return active ? <FieldStarter starts={starts} draftKey={active} {...props} /> : null;
  }
  const show = (active?: string, scope = "owner") =>
    act(() => { render(<Workspace active={active} scope={scope} />, container); });
  const reload = async (active: string) => {
    await act(() => { render(null, container); });
    await show(active);
  };
  const open = async (key = "a", home = origin) => {
    await show();
    await act(() => { starts.open(key, home); });
    await show(key);
  };
  const chooseModel = async (name: string) => {
    const select = container.querySelector<HTMLSelectElement>('select[aria-label="Model"]')!;
    const option = [...select.options].find(entry => entry.text === name);
    assert.ok(option, `model ${name} offered`);
    await chooseValue(select, option.value);
  };
  const button = (name: string) => {
    const control = [...container.querySelectorAll("button")].find(b => b.textContent === name);
    assert.ok(control, `button ${name} offered`);
    return control;
  };
  services.startReply = async request => request.id;
  return { props, show, reload, open, chooseModel, button, confirmed, get starts() { return starts; } };
}

test("Field Start: a lost reply never lets edited text travel under the original id", t =>
  withStarter(t.signal, {}, async (container, services) => {
    const view = fieldFixture(container, services);
    await view.open();
    await act(() => { view.starts.place("a", square); });
    await view.chooseModel("Sol + Daybreak");
    services.startError = new ConnectError("lost reply", Code.Unavailable);
    await typeInto(promptBox(container), prompt);
    await click(startButton(container));
    await act(turn);
    await typeInto(promptBox(container), "second idea");
    await pressKey(promptBox(container), "Enter");
    await act(turn);
    assert.deepEqual(services.startCalls.map(call => call.prompt), [prompt]);
    const { id } = services.startCalls[0];
    assert.match(id, /^[0-9a-f]{32}$/);
    await click(view.button("Keep off Field"));
    await view.chooseModel("Sol");
    assert.match(textOf(container), /gpt-6-sol\+daybreak · Square \(-3, 17\)/);
    await view.open("b", { ...origin, ...web, project: "p2" });
    await typeInto(promptBox(container), prompt);
    await view.reload("b");
    assert.equal(promptBox(container).value, prompt);
    assert.equal(hostSelect(container).value, web.host);
    await act(() => view.starts.reconcile(["unrelated"]));
    assert.equal(view.confirmed.length, 0);
    await act(() => view.starts.reconcile([id]));
    await act(() => view.starts.reconcile([id]));
    assert.deepEqual(view.confirmed, [[{
      ...origin, key: "a", square, prompt, id, harness: "codex", model: "gpt-6-sol+daybreak",
    }, true]]);
    assert.equal(promptBox(container).value, prompt);
    await view.show("a");
    assert.equal(promptBox(container).value, "second idea");
    assert.match(textOf(container), /Off the Field/);
    assert.equal(services.startCalls.length, 1);
    services.startError = null;
    await click(startButton(container));
    await act(turn);
    assert.notEqual(services.startCalls[1].id, id);
    assert.equal(services.startCalls[1].model, "gpt-6-sol");
    assert.equal(view.confirmed[1][0].square, undefined);
    assert.equal(view.starts.get("a"), undefined);
  }));

test("Field Start: reload and explicitly retry only the pending snapshot, even while editing another checkout", t =>
  withStarter(t.signal, {}, async (container, services) => {
    const view = fieldFixture(container, services);
    await view.open();
    services.startError = new ConnectError("lost", Code.Unavailable);
    await typeInto(promptBox(container), prompt);
    await pressKey(promptBox(container), "Enter");
    await act(turn);
    await chooseValue(hostSelect(container), web.host);
    await typeInto(folderBox(container), web.dir);
    await typeInto(promptBox(container), "another prompt");
    await view.show("a", "other user");
    assertNone(container.querySelector("textarea"), "different principal does not see this draft");
    await view.reload("a");
    assert.equal(services.startCalls.length, 1);
    services.startError = null;
    await click(view.button("Retry original start"));
    await act(turn);
    assert.deepEqual(services.startCalls[1], services.startCalls[0]);
    assert.equal(view.confirmed[0][0].dir, api.dir);
    assert.equal(folderBox(container).value, web.dir);
    assert.equal(promptBox(container).value, "another prompt");
  }));

test("Field Start: pending can close, list handoff wins once over a delayed reply", t =>
  withStarter(t.signal, {}, async (container, services) => {
    const view = fieldFixture(container, services);
    let closes = 0;
    view.props.onClose = () => { closes++; };
    const reply = deferred<string>();
    services.startReply = () => reply.promise;
    await view.open();
    await typeInto(promptBox(container), prompt);
    await click(startButton(container));
    await click(startButton(container));
    await pressKey(promptBox(container), "Escape");
    assert.equal(closes, 1);
    await view.show();
    await act(turn);
    const id = services.startCalls[0].id;
    await act(() => view.starts.reconcile([id]));
    reply.resolve(id);
    await act(turn);
    assert.equal(services.startCalls.length, 1);
    assert.equal(view.confirmed.length, 1);
    assert.equal(view.confirmed[0][1], false);
  }));

test("Field Starter focuses prompt, remembers location and engine through picking, and allows correction after refusal", t =>
  withStarter(t.signal, {}, async (container, services) => {
    const view = fieldFixture(container, services);
    view.props.sheet = true;
    let picked = false;
    view.props.onPick = () => { picked = true; };
    await view.open();
    assert.ok(document.activeElement === promptBox(container));
    assert.equal(hostSelect(container).value, api.host);
    assert.equal(folderBox(container).value, api.dir);
    assert.match(textOf(container), /Could not check Meta Muse Code/);
    const groups = [...container.querySelectorAll("optgroup")].map(group => group.label);
    assert.deepEqual(groups, ["Codex", "Codex · Presets (unverified)", "Google Antigravity"]);
    await typeInto(promptBox(container), prompt);
    await view.chooseModel("Variant High");
    await click(view.button("Pick a square"));
    assert.equal(picked, true);
    await view.show();
    await act(() => view.starts.place("a", square));
    await view.show("a");
    await click(view.button("Keep off Field"));
    await click(view.button("Use this square"));
    assert.equal(promptBox(container).value, prompt);
    await pressKey(promptBox(container), "Enter", { isComposing: true });
    await pressKey(promptBox(container), "Enter", { shiftKey: true });
    assert.equal(services.startCalls.length, 0);
    services.startError = new ConnectError("unsupported model", Code.InvalidArgument);
    await click(startButton(container));
    await act(turn);
    assert.match(alertTexts(container)[0], /unsupported model/);
    assert.equal(services.startCalls[0].harness, "antigravity");
    assert.equal(services.startCalls[0].model, "variant-high");
    await view.chooseModel("Other model…");
    assert.ok(startButton(container).disabled);
    await typeInto(container.querySelector<HTMLInputElement>('[aria-label="Native model ID"]')!, "  provider-v2 ");
    services.startError = null;
    await pressKey(promptBox(container), "Enter");
    await act(turn);
    assert.equal(services.startCalls[1].model, "provider-v2");
    assert.notEqual(services.startCalls[0].id, services.startCalls[1].id);
    assert.deepEqual(view.confirmed[0][0].square, square);
  }));

test("Field Starter keeps an offline checkout and gates cross-project edits on a current explicit placement decision", t =>
  withStarter(t.signal, {}, async (container, services) => {
    const view = fieldFixture(container, services);
    const seen: string[] = [];
    view.props.useCatalog = (_, host) => {
      seen.push(host);
      return { host: api.host, groups: catalog, loading: false, failed: false };
    };
    const stale = deferred<typeof origin>();
    view.props.resolve = async (_, dir) => dir === "/old" ? stale.promise : { name: "Elsewhere", project: "p2" };
    await view.open("a", { ...origin, ...unreachable });
    await act(() => view.starts.place("a", square));
    await typeInto(promptBox(container), prompt);
    assert.equal(seen.at(-1), "");
    assert.equal(hostSelect(container).value, unreachable.host);
    assert.ok(startButton(container).disabled);
    await chooseValue(hostSelect(container), web.host);
    assert.equal(seen.at(-1), web.host);
    assert.doesNotMatch(textOf(container), /Sol/);
    await typeInto(folderBox(container), "/old");
    await typeInto(folderBox(container), web.dir);
    await act(turn);
    stale.resolve(origin);
    await act(turn);
    await pressKey(promptBox(container), "Enter");
    assert.equal(services.startCalls.length, 0);
    await click(view.button("Use Elsewhere off Field"));
    assert.equal(services.startCalls.length, 0);
    await click(startButton(container));
    await act(turn);
    assert.deepEqual(services.startCalls.map(c => [c.dir, c.host, c.harness, c.model]), [[web.dir, web.host, "", ""]]);
    assert.equal(view.confirmed[0][0].project, "p2");
    assert.equal(view.confirmed[0][0].square, undefined);
  }));

test("Field Starter restores a destination decision for the exact checkout, never for another path", t =>
  withStarter(t.signal, {}, async (container, services) => {
    const view = fieldFixture(container, services);
    view.props.resolve = async () => ({ project: "p2", name: "Elsewhere" });
    await view.open();
    await typeInto(promptBox(container), prompt);
    await typeInto(folderBox(container), "/work/another");
    await act(turn);
    await click(view.button("Use Elsewhere off Field"));
    await view.reload("a");
    await act(turn);
    assert.equal(startButton(container).disabled, false);
    await typeInto(folderBox(container), "/work/elsewhere");
    await act(turn);
    assert.ok(startButton(container).disabled);
    assert.equal(services.startCalls.length, 0);
    await click(view.button("Restore original checkout"));
    assert.equal(folderBox(container).value, api.dir);
    assert.equal(startButton(container).disabled, false);
  }));

test("Field Starter checks a model against the new host and keeps Field identity separate from execution", t =>
  withStarter(t.signal, {}, async (container, services) => {
    const view = fieldFixture(container, services);
    view.props.useCatalog = (_, host) => ({
      host, loading: false, failed: false, groups: host === web.host ? catalog.slice(2) : catalog,
    });
    await view.open();
    await typeInto(promptBox(container), prompt);
    await view.chooseModel("Sol");
    await chooseValue(hostSelect(container), web.host);
    await typeInto(folderBox(container), web.dir);
    await act(turn);
    assert.ok(startButton(container).disabled);
    assert.match(textOf(container), /gpt-6-sol \(not listed\)/);
    await chooseValue(container.querySelector<HTMLSelectElement>('[aria-label="Harness"]')!, "");
    await view.chooseModel("Variant High");
    await click(startButton(container));
    await act(turn);
    const [result] = view.confirmed[0];
    assert.deepEqual([result.project, result.host, result.dir, result.model],
      [origin.project, web.host, web.dir, "variant-high"]);
  }));

test("Field Start: a different id cannot confirm, even if that id appears in the session list", t =>
  withStarter(t.signal, {}, async (container, services) => {
    const view = fieldFixture(container, services);
    services.startReply = async () => "other";
    await view.open();
    await typeInto(promptBox(container), prompt);
    await click(startButton(container));
    await act(turn);
    await act(() => view.starts.reconcile(["other"]));
    assert.equal(view.confirmed.length, 0);
    assert.ok(startButton(container).disabled);
    assert.equal(view.starts.get("a")?.pending?.id, services.startCalls[0].id);
  }));

test("Field Start: a late reply after reload cannot consume the new workspace's receipt", t =>
  withStarter(t.signal, {}, async (container, services) => {
    const view = fieldFixture(container, services);
    const reply = deferred<string>();
    services.startReply = () => reply.promise;
    await view.open();
    await typeInto(promptBox(container), prompt);
    await click(startButton(container));
    await act(turn);
    const id = services.startCalls[0].id;
    await view.reload("a");
    await typeInto(promptBox(container), "changed after reload");
    reply.resolve(id);
    await act(turn);
    assert.equal(view.confirmed.length, 0);
    await view.reload("a");
    await act(() => view.starts.reconcile([id]));
    assert.equal(view.confirmed.length, 1);
    assert.equal(view.confirmed[0][0].prompt, prompt);
    assert.equal(promptBox(container).value, "changed after reload");
    assert.equal(services.startCalls.length, 1);
  }));

test("Field Start: cannot risk losing a pending identity when browser storage is unreadable", t =>
  withStarter(t.signal, {}, async (container, services) => {
    window.localStorage.setItem("vada.field.starts.v1.owner", "truncated");
    const view = fieldFixture(container, services);
    await view.open();
    await typeInto(promptBox(container), prompt);
    await click(startButton(container));
    await act(turn);
    assert.match(alertTexts(container)[0], /Could not load saved starts/);
    assert.equal(services.startCalls.length, 0);
    assert.equal(window.localStorage.getItem("vada.field.starts.v1.owner"), "truncated");
  }));

test("Field Starter shows unnamed controller presets and sends the exact ID", t =>
  withStarter(t.signal, {}, async (container, services) => {
    const view = fieldFixture(container, services);
    view.props.useCatalog = (_, host) => ({
      host, loading: false, failed: false,
      groups: [{harness:"codex",unavailable:false,models:[
        {id:"gpt-6-sol+daybreak",name:"",preset:true},
        {id:"custom-variant",name:"",preset:true},
      ]}],
    });
    await view.open();
    await typeInto(promptBox(container), prompt);
    await view.chooseModel("custom-variant");
    await view.chooseModel("GPT-6 Sol + Daybreak");
    await click(startButton(container));
    await act(turn);
    const [request] = services.startCalls;
    assert.deepEqual([request.harness,request.model],["codex","gpt-6-sol+daybreak"]);
  }));
