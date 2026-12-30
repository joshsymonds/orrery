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
  constructor(private readonly folders?: string[]) {}
  readonly proposeCalls: string[] = [];
  readonly startCalls: StartRequest[] = [];
  startReply?: (request: StartRequest) => Promise<string>;
  startError: ConnectError | null = null;
  readonly clients: Clients = createClients(createRouterTransport(router => {
    router.service(Host, {
      status: request => ({ hosts: [api, web, unreachable].map(({host, dir}) => ({
        name: host, reachable: reachable.includes(host), folders: request.includeFolders ? this.folders ?? [dir] : [],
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
  folders?: string[];
  defaultHost?: string;
  folder?: string;
  host?: string;
  sheet?: boolean;
  onStarted?: (session: string) => void;
  onClose?: () => void;
}

type CheckStarter = (container: HTMLElement, services: FakeServices) => Promise<void>;

async function withServices(signal: AbortSignal, check: CheckStarter, folders?: string[]): Promise<void> {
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
  const services = new FakeServices(folders);
  try {
    await check(container, services);
  } finally {
    await teardown();
  }
}

async function withStarter(signal: AbortSignal, opening: Opening, check: CheckStarter): Promise<void> {
  await withServices(signal, async (container, services) => {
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
  }, opening.folders);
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

const origin = { ...api, project: "p1", name: "Project" };
const destination = (dir: string, project = origin.project, name = origin.name) =>
  ({ dir, project, name, repositoryId: "repo-" + project });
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

function fieldFixture(container: HTMLElement, services: FakeServices, storage?: Storage) {
  const confirmed: [FieldStart, boolean][] = [];
  const props: Omit<FieldStarterProps, "starts" | "draftKey"> = {
    clients: services.clients, hosts: reachable, sheet: false, onClose() {}, onPick() {},
    useCatalog: (_, host) => ({ host, loading: false, failed: false, groups: catalog }),
    resolve: async (_, dir) => destination(dir),
  };
  let starts: FieldStarts;
  function Workspace({ active, scope }: { active?: string; scope: string }) {
    starts = useFieldStarts(services.clients, scope, (snapshot, edited) => confirmed.push([snapshot, edited]), storage);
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
  withServices(t.signal, async (container, services) => {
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
      ...origin, expectedRepositoryId: "repo-p1", exactModel: true, key: "a", square, prompt, id, harness: "codex", model: "gpt-6-sol+daybreak",
    }, true]]);
    assert.equal(promptBox(container).value, prompt);
    await view.show("a");
    await untilTurn(t.signal, () => !startButton(container).disabled, "checkout resolved after returning to the draft");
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
  withServices(t.signal, async (container, services) => {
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
  withServices(t.signal, async (container, services) => {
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
    assert.equal(view.confirmed.length, 1);
    assert.equal(view.confirmed[0][0].id, id);
    assert.equal(view.starts.get("a"), undefined);
    reply.resolve(id);
    await act(turn);
    assert.equal(services.startCalls.length, 1);
    assert.equal(view.confirmed.length, 1);
    assert.equal(view.confirmed[0][1], false);
  }));

test("Field Starter focuses prompt, remembers location and engine through picking, and allows correction after refusal", t =>
  withServices(t.signal, async (container, services) => {
    const view = fieldFixture(container, services);
    view.props.sheet = true;
    let picked = false;
    view.props.onPick = () => { picked = true; };
    await view.open();
    assert.ok(document.activeElement === promptBox(container));
    assert.equal(hostSelect(container).value, api.host);
    assert.equal(folderBox(container).value, api.dir);
    assert.match(textOf(container), /Could not check Meta Muse Code/);
    const groups = [...container.querySelectorAll("optgroup")].map(group =>
      [group.label, [...group.querySelectorAll("option")].map(option => option.value)]);
    assert.deepEqual(groups, [
      ["Codex", ["gpt-6-sol"]],
      ["Codex · Presets (unverified)", ["gpt-6-sol+daybreak"]],
      ["Google Antigravity", ["variant-high"]],
    ]);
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
  withServices(t.signal, async (container, services) => {
    const view = fieldFixture(container, services);
    const seen: string[] = [];
    view.props.useCatalog = (_, host) => {
      seen.push(host);
      return { host: api.host, groups: catalog, loading: false, failed: false };
    };
    const stale = deferred<ReturnType<typeof destination>>();
    view.props.resolve = async (_, dir) => dir === "/old" ? stale.promise : destination(dir, "p2", "Elsewhere");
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
    stale.resolve(destination("/old"));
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
  withServices(t.signal, async (container, services) => {
    const view = fieldFixture(container, services);
    view.props.resolve = async (_, dir) => dir === origin.dir ? destination(dir) : destination(dir, "p2", "Elsewhere");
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
    await act(turn);
    assert.equal(folderBox(container).value, api.dir);
    assert.equal(startButton(container).disabled, false);
  }));

test("Field Starter checks a model against the new host and keeps Field identity separate from execution", t =>
  withServices(t.signal, async (container, services) => {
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
  withServices(t.signal, async (container, services) => {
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
  withServices(t.signal, async (container, services) => {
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
  withServices(t.signal, async (container, services) => {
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
  withServices(t.signal, async (container, services) => {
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

test("Field Starter waits for a deliberate Enter after IME confirmation", t =>
  withServices(t.signal, async (container, services) => {
    const view = fieldFixture(container, services);
    await view.open();
    await typeInto(promptBox(container), "変換");
    const confirmation = new KeyboardEvent("keydown", { key: "Enter", bubbles: true, cancelable: true });
    Object.defineProperty(confirmation, "keyCode", { value: 229 });
    await act(() => { promptBox(container).dispatchEvent(confirmation); });
    await act(turn);
    assert.equal(services.startCalls.length, 0);
    assert.ok(!confirmation.defaultPrevented);
    await typeInto(promptBox(container), "変換後");
    await pressKey(promptBox(container), "Enter");
    await act(turn);
    assert.deepEqual(services.startCalls.map(call => call.prompt), ["変換後"]);
  }));

test("Field Starter never sends a native ID through default model routing", t =>
  withServices(t.signal, async (container, services) => {
    const view = fieldFixture(container, services);
    await view.open();
    await typeInto(promptBox(container), prompt);
    await view.chooseModel("Other model…");
    await typeInto(container.querySelector<HTMLInputElement>('[aria-label="Native model ID"]')!, "sonnet");
    await pressKey(promptBox(container), "Enter");
    await act(turn);
    assert.equal(services.startCalls.length, 0);
    assert.ok(startButton(container).disabled);
    assert.match(textOf(container), /Choose a harness/);
    await act(() => view.starts.submit("a", view.starts.get("a")!, destination(origin.dir)));
    assert.equal(view.starts.get("a")?.pending, undefined);
    await view.reload("a");
    await chooseValue(container.querySelector<HTMLSelectElement>('[aria-label="Harness"]')!, "claude");
    assert.doesNotMatch(textOf(container), /Choose a harness/);
    assert.equal(promptBox(container).value, prompt);
    services.startError = new ConnectError("lost", Code.Unavailable);
    await click(startButton(container));
    await act(turn);
    await view.reload("a");
    services.startError = null;
    await click(view.button("Retry original start"));
    await act(turn);
    const id = services.startCalls[0].id;
    assert.deepEqual(services.startCalls.map(c => [c.id, c.harness, c.model, c.exactModel]), [
      [id, "claude", "sonnet", true], [id, "claude", "sonnet", true],
    ]);
  }));

test("Field Starter preserves native model input while choosing its harness", t =>
  withServices(t.signal, async (container, services) => {
    const view = fieldFixture(container, services);
    await view.open();
    await typeInto(promptBox(container), prompt);
    await view.chooseModel("Other model…");
    const harness = container.querySelector<HTMLSelectElement>('[aria-label="Harness"]')!;
    await chooseValue(harness, "claude");
    assert.ok(startButton(container).disabled);
    const id = "gpt-6-sol+daybreak";
    await typeInto(container.querySelector<HTMLInputElement>('[aria-label="Native model ID"]')!, id);
    await chooseValue(harness, "codex");
    await click(startButton(container));
    await act(turn);
    assert.deepEqual(services.startCalls.map(c => [c.harness, c.model]), [["codex", id]]);
  }));

test("Field Starter leaves Escape to a visible menu and ignores modified, repeated and IME Escape", t =>
  withServices(t.signal, async (container, services) => {
    const view = fieldFixture(container, services);
    let closes = 0;
    view.props.onClose = () => { closes++; };
    await view.open();
    const box = promptBox(container);
    const menu = document.createElement("div");
    menu.setAttribute("role", "menu");
    container.append(menu);
    let dismissed = false;
    document.addEventListener("keydown", event => {
      event.preventDefault();
      menu.remove();
      dismissed = true;
    }, { once: true });
    await pressKey(box, "Escape");
    assert.ok(dismissed);
    for (const init of [{ shiftKey: true }, { ctrlKey: true }, { repeat: true }, { isComposing: true }]) {
      await pressKey(box, "Escape", init);
    }
    const ime = new KeyboardEvent("keydown", { key: "Escape", bubbles: true });
    Object.defineProperty(ime, "keyCode", { value: 229 });
    box.dispatchEvent(ime);
    assert.equal(closes, 0);
    await pressKey(box, "Escape");
    assert.equal(closes, 1);
  }));

test("Field Starter rechecks the original path after reload and requires a decision for its new project", t =>
  withServices(t.signal, async (container, services) => {
    const view = fieldFixture(container, services);
    await view.open();
    await act(() => { view.starts.place("a", square); });
    await typeInto(promptBox(container), prompt);
    view.props.resolve = async (_, dir) => dir === origin.dir ? destination(dir, "p2", "Replacement") : destination(dir);
    await view.reload("a");
    await act(turn);
    assert.ok(startButton(container).disabled);
    await typeInto(folderBox(container), "/work/other");
    await act(turn);
    assert.ok(!startButton(container).disabled);
    await typeInto(folderBox(container), origin.dir);
    await act(turn);
    await pressKey(promptBox(container), "Enter");
    assert.equal(services.startCalls.length, 0);
    await click(view.button("Use Replacement off Field"));
    await click(startButton(container));
    await act(turn);
    assert.equal(view.confirmed[0][0].project, "p2");
    assert.equal(view.confirmed[0][0].square, undefined);
  }));

test("Field Starter detects checkout replacement after the form is ready and cancels a stale Start", t =>
  withServices(t.signal, async (container, services) => {
    const view = fieldFixture(container, services);
    const replacement = destination(origin.dir, "p2", "Replacement");
    let current = Promise.resolve(destination(origin.dir));
    view.props.resolve = () => current;
    await view.open();
    await act(() => view.starts.place("a", square));
    await typeInto(promptBox(container), prompt);
    assert.ok(!startButton(container).disabled);
    current = Promise.resolve(replacement);
    await click(startButton(container));
    await act(turn);
    assert.equal(services.startCalls.length, 0);
    assert.ok(startButton(container).disabled);
    await click(view.button("Use Replacement off Field"));
    const late = deferred<typeof replacement>();
    current = late.promise;
    await click(startButton(container));
    await typeInto(promptBox(container), "changed");
    late.resolve(replacement);
    await act(turn);
    assert.equal(services.startCalls.length, 0);
    assert.ok(!startButton(container).disabled);
    await click(startButton(container));
    await act(turn);
    assert.deepEqual(services.startCalls.map(c => [c.prompt, c.dir, c.expectedRepositoryId]),
      [["changed", origin.dir, replacement.repositoryId]]);
    assert.equal(view.confirmed[0][0].project, replacement.project);
    assert.equal(view.confirmed[0][0].square, undefined);
  }));

test("Field Starter isolates an unsavable edit from another draft's recoverable start", t =>
  withServices(t.signal, async (container, services) => {
    const view = fieldFixture(container, services);
    await view.open("b");
    await view.open();
    const large = "x".repeat(5000);
    const storage = window.localStorage;
    const write = storage.setItem.bind(storage);
    Object.defineProperty(storage, "setItem", { value(key: string, value: string) {
      if (value.length > 3000) throw new Error("quota");
      write(key, value);
    }});
    await typeInto(promptBox(container), large);
    assert.match(alertTexts(container).join(" "), /Could not save/);
    await click(startButton(container));
    await act(turn);
    assert.equal(services.startCalls.length, 0);
    await view.show("b");
    services.startError = new ConnectError("lost", Code.Unavailable);
    await typeInto(promptBox(container), prompt);
    await click(startButton(container));
    await act(turn);
    assert.deepEqual(services.startCalls.map(c => c.prompt), [prompt]);
    await view.show("a");
    assert.equal(promptBox(container).value, large);
    assert.match(alertTexts(container).join(" "), /Could not save/);
    await view.reload("b");
    assert.equal(view.starts.get("b")?.pending?.id, services.startCalls[0].id);
  }));

test("Field Starter reload reconciles a placed start independently of a cloned browser window", t =>
  withServices(t.signal, async (container, services) => {
    const original = fieldFixture(container, services, window.sessionStorage);
    await original.open();
    await act(() => { original.starts.place("a", square); });
    await typeInto(promptBox(container), prompt);
    // Simulate a duplicate tab. Its initial storage is a copy with the same window scope.
    const copy = new window.Storage();
    for (const key of Object.keys(window.sessionStorage)) copy.setItem(key, window.sessionStorage.getItem(key)!);
    const second = document.createElement("div");
    const clone = fieldFixture(second, services, copy);
    try {
      await clone.show("a");
      assert.equal(promptBox(second).value, prompt);
      services.startError = new ConnectError("lost", Code.Unavailable);
      await click(startButton(container));
      await act(turn);
      const id = services.startCalls[0].id;
      await typeInto(promptBox(container), "original edit");
      await typeInto(promptBox(second), "clone edit");
      await clone.open("b");
      await original.reload("a");
      await clone.reload("a");
      await act(() => original.starts.reconcile([id]));
      await act(() => clone.starts.reconcile([id]));
      assert.equal(clone.confirmed.length, 0);
      assert.equal(promptBox(second).value, "clone edit");
      assert.equal(promptBox(container).value, "original edit");
      assert.equal(original.starts.get("b"), undefined);
      assert.deepEqual(original.confirmed, [[{
        ...origin, expectedRepositoryId: "repo-p1", exactModel: false, key: "a", square, prompt, id, harness: "", model: "",
      }, true]]);
      assert.equal(services.startCalls.length, 1);
      assert.equal(window.localStorage.length, 0);
    } finally {
      await act(() => render(null, second));
    }
  }));

test("Field Starter sends the resolved path and keeps it for a lost reply", t =>
  withServices(t.signal, async (container, services) => {
    const view = fieldFixture(container, services);
    view.props.resolve = async () => destination("/work/real");
    await view.open();
    await typeInto(folderBox(container), "/work/link");
    await typeInto(promptBox(container), prompt);
    await act(turn);
    services.startError = new ConnectError("lost", Code.Unavailable);
    await click(startButton(container));
    await act(turn);
    assert.equal(services.startCalls[0].dir, "/work/real");
    await view.reload("a");
    services.startError = null;
    await click(view.button("Retry original start"));
    await act(turn);
    assert.deepEqual(services.startCalls[1], services.startCalls[0]);
    assert.equal(view.confirmed[0][0].dir, "/work/real");
  }));

test("Field Starter requires a canonical checkout and repository admission before starting", t =>
  withServices(t.signal, async (container, services) => {
    const view = fieldFixture(container, services);
    let resolved = { ...destination(origin.dir), repositoryId: "" };
    view.props.resolve = async () => resolved;
    await view.open();
    await typeInto(promptBox(container), prompt);
    await act(turn);
    assert.ok(startButton(container).disabled);
    resolved = destination("");
    await click(view.button("Check again"));
    await act(turn);
    await pressKey(promptBox(container), "Enter");
    assert.equal(services.startCalls.length, 0);
    resolved = destination(origin.dir);
    await click(view.button("Check again"));
    await act(turn);
    assert.ok(!startButton(container).disabled);
  }));

test("Field Starter pins admission and exact model inputs for retry when inventory changes", t =>
  withServices(t.signal, async (container, services) => {
    const view = fieldFixture(container, services);
    const control = services.clients.control;
    const requests = t.mock.method(control, "start");
    await view.open();
    await view.chooseModel("Sol + Daybreak");
    await typeInto(promptBox(container), prompt);
    services.startError = new ConnectError("lost", Code.Unavailable);
    await click(startButton(container));
    await act(turn);
    view.props.useCatalog = (_, host) => ({ host, loading: false, failed: true, groups: [] });
    view.props.resolve = async () => destination("/replacement", "p2");
    await view.reload("a");
    services.startError = new ConnectError("model unavailable", Code.InvalidArgument);
    await click(view.button("Retry original start"));
    await act(turn);
    const sent = requests.mock.calls.map(call => call.arguments[0]);
    assert.equal(sent.length, 2);
    assert.deepEqual(sent[1], sent[0]);
    assert.deepEqual(sent[0], {
      id: services.startCalls[0].id, prompt, dir: api.dir, host: api.host,
      model: "gpt-6-sol+daybreak", harness: "codex", expectedRepositoryId: "repo-p1", exactModel: true,
    });
    assert.match(alertTexts(container).join(" "), /model unavailable/);
    assert.equal(view.confirmed.length, 0);
  }));

test("Field Starter drops the last checkout check when switching away before Start", t =>
  withServices(t.signal, async (container, services) => {
    const view = fieldFixture(container, services);
    const final = deferred<ReturnType<typeof destination>>();
    let signal: AbortSignal | undefined;
    let delaying = false;
    view.props.resolve = async (_, dir, check) => {
      if (!delaying) return destination(dir);
      signal = check;
      return final.promise;
    };
    await view.open();
    await typeInto(promptBox(container), prompt);
    delaying = true;
    await pressKey(promptBox(container), "Enter");
    await view.show();
    assert.ok(signal?.aborted);
    final.resolve(destination(origin.dir));
    await act(turn);
    assert.equal(services.startCalls.length, 0);
    assert.equal(view.starts.get("a")?.prompt, prompt);
  }));

test("Field Starter only reconciles an older native start saved with default routing", t =>
  withServices(t.signal, async (container, services) => {
    const view = fieldFixture(container, services);
    const id = "a".repeat(32);
    const pending = { ...origin, id, key: "a", prompt, harness: "", model: "sonnet",
      expectedRepositoryId: "repo-p1", exactModel: false };
    const draft = { ...origin, origin, prompt, off: true, native: true, harness: "", model: "sonnet", pending };
    window.localStorage.setItem('vada.field.starts.v2."owner".a', JSON.stringify(draft));
    await view.show("a");
    assert.match(textOf(container), /cannot be retried safely/);
    await act(() => view.starts.retry("a"));
    await act(turn);
    assert.equal(services.startCalls.length, 0);
    await act(() => view.starts.reconcile([id]));
    assert.deepEqual(view.confirmed, [[pending, false]]);
  }));

test("Field Starter keeps a legacy pending receipt for list confirmation without resending unguarded", t =>
  withServices(t.signal, async (container, services) => {
    const view = fieldFixture(container, services);
    const id = "f".repeat(32);
    const pending = { ...origin, id, key: "a", prompt, square, harness: "codex", model: "gpt-6-sol" };
    const draft = { ...origin, origin, prompt: "edited", square, off: false, native: false,
      harness: "", model: "", edited: true, pending };
    window.localStorage.setItem("vada.field.starts.v1.owner", JSON.stringify([["a", draft]]));
    await view.show("a");
    await view.reload("a");
    assert.doesNotMatch(textOf(container), /Retry original start/);
    await pressKey(promptBox(container), "Enter");
    await act(() => view.starts.reconcile([id]));
    assert.deepEqual(view.confirmed, [[pending, true]]);
    assert.equal(services.startCalls.length, 0);
    await view.reload("a");
    assert.equal(promptBox(container).value, "edited");
    assert.equal(view.starts.get("a")?.pending, undefined);
  }));
