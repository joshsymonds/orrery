import assert from "node:assert/strict";
import { test, type TestContext } from "node:test";

import { create } from "@bufbuild/protobuf";
import { type Client, Code, ConnectError, createClient, createRouterTransport } from "@connectrpc/connect";
import { render } from "preact";
import { act } from "preact/test-utils";

import type { ContractDesign } from "./contract";
import { type ContractRecordProps, ContractRecord } from "./contractrecord";
import type { RowAbout } from "./contracts";
import { at } from "./fixtures/clock";
import {
  accepting,
  acceptedIn,
  delegation,
  feedId,
  forYou,
  inTheApp,
  inTheConversation,
  leftItem,
  officeBody,
  officeEpic,
  officeGet,
  officeId,
  officeLength,
  officeRequirements,
  q3,
  reopening,
  settingAside,
  tideDesign,
  tideSteps,
} from "./fixtures/contractdesign";
import { tideAccepted, tideProposed, tideReady, tideSetAside, tideUnshown } from "./fixtures/contractrecords";
import {
  ContractSchema,
  ContractVersionSchema,
  Contracts,
  ContractsAcceptResponseSchema,
  type ContractsGetResponse,
  ContractsGetResponseSchema,
  ContractsKeepResponseSchema,
  ContractsReopenResponseSchema,
  ContractsSetAsideResponseSchema,
  ContractsShownResponseSchema,
  ContractsStrikeResponseSchema,
} from "./gen/orrery/v1/contracts_pb";
import { DesignQuestionSchema } from "./gen/orrery/v1/designs_pb";
import { clock } from "./reader";
import { assertNone, installTestDom, removeTestDom } from "./testdom";
import { turn, until } from "./testwait";

const id = "tidepool/tide-alerts";
const irreversible = "What leaves this machine or can’t be undone";
const ended =
  "Its conversation has ended: you can accept it or set it aside, but nothing can change it until a conversation takes the design up.";
const ready = "Nothing is left to settle. Accept here, or say so in the conversation.";
const writer = (session: string) => `writer ${session}`;

// Script is what the fake server answers each call with. A call the script does not name answers from the fixture, and a
// refusal is a thrown ConnectError. get is given the number of the get, counted from 1.
interface Script {
  get?: (call: number) => ContractsGetResponse | Promise<ContractsGetResponse>;
  accept?: (words: string) => Promise<void> | void;
  setAside?: (words: string) => Promise<void> | void;
  reopen?: (words: string) => Promise<void> | void;
  shown?: () => Promise<void> | void;
}

// Calls counts the calls the record makes, and each write's words in the order the writes came. keep and strike hold
// the addition each call named, and shown each Shown's version and rows.
interface Calls {
  get: number;
  accept: string[];
  setAside: string[];
  reopen: string[];
  keep: string[];
  strike: string[];
  shown: string[];
}

// serve is a fake server that answers the Contracts calls as the script says, and counts each call it takes.
function serve(script: Script): { contracts: Client<typeof Contracts>; calls: Calls } {
  const calls: Calls = { get: 0, accept: [], setAside: [], reopen: [], keep: [], strike: [], shown: [] };
  const transport = createRouterTransport(({ service }) => {
    service(Contracts, {
      get: async () => {
        calls.get += 1;
        return (script.get ?? (() => tideReady))(calls.get);
      },
      accept: async (request) => {
        calls.accept.push(request.words);
        await script.accept?.(request.words);
        return create(ContractsAcceptResponseSchema, {});
      },
      setAside: async (request) => {
        calls.setAside.push(request.words);
        await script.setAside?.(request.words);
        return create(ContractsSetAsideResponseSchema, {});
      },
      reopen: async (request) => {
        calls.reopen.push(request.words);
        await script.reopen?.(request.words);
        return create(ContractsReopenResponseSchema, {});
      },
      keep: async (request) => {
        calls.keep.push(request.addition);
        return create(ContractsKeepResponseSchema, {});
      },
      strike: async (request) => {
        calls.strike.push(request.addition);
        return create(ContractsStrikeResponseSchema, {});
      },
      shown: async (request) => {
        calls.shown.push(`v${request.version} ${request.rows.join(" ")}`);
        await script.shown?.();
        return create(ContractsShownResponseSchema, { rows: request.rows });
      },
    });
  });
  return { contracts: createClient(Contracts, transport), calls };
}

// Setup is what a test gives the record besides the fake server.
type Setup = Partial<Omit<ContractRecordProps, "clients">> & { script?: Script };

// Rig is what a check reaches: the record's DOM, the calls the fake server took, and settle, which waits until check holds
// while each turn lets the record's calls and renders run.
interface Rig {
  container: HTMLElement;
  calls: Calls;
  settle: (check: () => boolean, what: string) => Promise<void>;
  // rerender draws the same record element again with the props given in place of the setup's.
  rerender: (next: Partial<ContractRecordProps>) => Promise<void>;
}

// withRecord draws the record with the setup given, tide-alerts unless it names another, runs the check on it, and removes
// the DOM however the check ends.
async function withRecord(t: TestContext, setup: Setup, check: (rig: Rig) => Promise<void>): Promise<void> {
  const window = installTestDom();
  const container = document.createElement("div");
  document.body.append(container);
  const { script, ...given } = setup;
  const { contracts, calls } = serve(script ?? {});
  const props: ContractRecordProps = { id, clients: { contracts }, writer, hasEpic: false, live: true, ...given };
  try {
    await act(() => {
      render(<ContractRecord {...props} />, container);
    });
    await check({
      container,
      calls,
      settle: (done, what) => until(t.signal, done, what, { step: () => act(turn) }),
      rerender: (next) =>
        act(() => {
          render(<ContractRecord {...props} {...next} />, container);
        }),
    });
  } finally {
    await act(() => {
      render(null, container);
    });
    container.remove();
    await removeTestDom(window);
  }
}

// drawn waits until the record has drawn the contract.
function drawn(rig: Rig): Promise<void> {
  return rig.settle(() => rig.container.querySelector(".dline") !== null, "the contract to be drawn");
}

// all returns the elements under root that match selector, in document order.
function all(root: ParentNode, selector: string): HTMLElement[] {
  return Array.from(root.querySelectorAll<HTMLElement>(selector));
}

// findButton returns the button under root whose text is text, or null when there is none.
function findButton(root: ParentNode, text: string): HTMLButtonElement | null {
  return Array.from(root.querySelectorAll<HTMLButtonElement>("button")).find((b) => b.textContent.trim() === text) ?? null;
}

// button returns the button under root whose text is text, which must be there.
function button(root: ParentNode, text: string): HTMLButtonElement {
  const found = findButton(root, text);
  assert.ok(found !== null, `no button reads ${text}`);
  return found;
}

// textOf returns the text of the first element under root that matches selector, which must be there.
function textOf(root: ParentNode, selector: string): string {
  const found = root.querySelector(selector);
  assert.ok(found !== null, `no element matches ${selector}`);
  return found.textContent.trim();
}

// foot is the record's bar.
function foot(root: ParentNode): HTMLElement {
  const found = root.querySelector<HTMLElement>(".cmdbar.acceptbar");
  assert.ok(found !== null, "no foot is drawn");
  return found;
}

// footNote is the text of the bar's note, or its error.
function footNote(root: ParentNode): string {
  return textOf(foot(root), ":scope > .inote");
}

// footButtons are the texts of the bar's controls, in order.
function footButtons(root: ParentNode): string[] {
  return all(foot(root), ".end button").map((b) => b.textContent.trim());
}

// hasText reports whether a note under root reads exactly text.
function hasText(root: ParentNode, text: string): boolean {
  return all(root, ".inote").some((note) => note.textContent.trim() === text);
}

// alertText is the text of the alert under root, or "" when none is shown.
function alertText(root: ParentNode): string {
  return root.querySelector('[role="alert"]')?.textContent.trim() ?? "";
}

// versionRow returns the row of the versions list whose chip reads chip.
function versionRow(root: ParentNode, chip: string): HTMLElement {
  const found = all(root, ".tbl.versions button.tr").find((row) => row.querySelector(".chip")?.textContent.trim() === chip);
  assert.ok(found !== undefined, `no version row reads ${chip}`);
  return found;
}

// rowOf returns the row of the contract's body that carries the id.
function rowOf(root: ParentNode, rowId: string): HTMLElement {
  const found = root.querySelector<HTMLElement>(`[data-row="${rowId}"]`);
  assert.ok(found !== null, `no row ${rowId}`);
  return found;
}

// talkButton returns the control of a row that talks about it.
function talkButton(row: HTMLElement): HTMLButtonElement {
  const found = row.querySelector<HTMLButtonElement>('button[aria-label="Talk about this row"]');
  assert.ok(found !== null, "the row has no talk control");
  return found;
}

// rowControls counts the controls that talk about a row: each row's control and each addition's Keep and Strike.
function rowControls(root: ParentNode): number {
  return all(root, "button").filter(
    (b) =>
      b.getAttribute("aria-label") === "Talk about this row" ||
      b.textContent.trim() === "Keep" ||
      b.textContent.trim() === "Strike",
  ).length;
}

// press clicks the element inside act, so the renders the click makes are applied.
async function press(element: HTMLElement): Promise<void> {
  await act(() => {
    element.click();
  });
}

// type writes text into the set-aside box, as a viewer's typing does.
async function type(root: ParentNode, text: string): Promise<void> {
  const field = root.querySelector<HTMLTextAreaElement>('textarea[aria-label="Why, in your words"]');
  assert.ok(field !== null, "no set-aside box is open");
  await act(() => {
    field.value = text;
    field.dispatchEvent(new Event("input"));
  });
}

// withNewerVersion is the record with a third version written after the two it holds, and the contract at version 3.
function withNewerVersion(get: ContractsGetResponse): ContractsGetResponse {
  const contract = get.contract;
  const last = get.versions.at(-1);
  assert.ok(contract !== undefined && last !== undefined, "the record has a contract and a version");
  return create(ContractsGetResponseSchema, {
    ...get,
    contract: create(ContractSchema, { ...contract, version: 3n }),
    versions: [...get.versions, create(ContractVersionSchema, { ...last, version: 3n, time: at("@14:50"), words: "A third version." })],
  });
}

// gate is a promise a test opens to let a held call answer. It is the test's own signal, never a timer.
function gate(): { wait: Promise<void>; open: () => void } {
  let open: () => void = () => undefined;
  const wait = new Promise<void>((resolve) => {
    open = () => resolve();
  });
  return { wait, open };
}

// FakeIntersectionObserver is the observer a test installs on globalThis. It keeps each instance, what it observes, and
// whether it was disconnected, and the test reports an entry to it.
class FakeIntersectionObserver {
  static made: FakeIntersectionObserver[] = [];
  readonly observed: Element[] = [];
  disconnected = false;
  constructor(readonly callback: IntersectionObserverCallback) {
    FakeIntersectionObserver.made.push(this);
  }
  observe(target: Element): void {
    this.observed.push(target);
  }
  disconnect(): void {
    this.disconnected = true;
  }
}

// withObserver installs the fake observer for the check, and removes it however the check ends.
async function withObserver(check: () => Promise<void>): Promise<void> {
  FakeIntersectionObserver.made = [];
  Object.assign(globalThis, { IntersectionObserver: FakeIntersectionObserver });
  try {
    await check();
  } finally {
    Reflect.deleteProperty(globalThis, "IntersectionObserver");
  }
}

// carried is a design that gives the record the question Q3, open or answered, with the design's steps and delegation.
function carried(answered = false): ContractDesign {
  return { questions: [q3(answered)], log: [], steps: tideSteps, delegations: [delegation], onAnswer: () => Promise.resolve() };
}

test("ContractActions: Accept is closed while the server leaves a decision, and the foot says what is left", async (t) => {
  await withRecord(t, { script: { get: () => tideProposed } }, async (rig) => {
    await drawn(rig);
    assert.equal(
      footNote(rig.container),
      "2 left: 1 decision (D1); read “can’t be undone”. Each can be said in the conversation.",
    );
    assert.equal(button(rig.container, "Accept").disabled, true);
  });
});

test("ContractActions: an added row left open keeps Accept closed, though the contract asks no decision of its own", async (t) => {
  // The bug round 8 names: Accept was offered while an added row was open, since only decisions and the read counted.
  const get = officeGet({ left: [leftItem("addition", "A1")] });
  await withRecord(t, { id: officeId, script: { get: () => get } }, async (rig) => {
    await drawn(rig);
    assert.equal(footNote(rig.container), "1 left: 1 added row (A1). Each can be said in the conversation.");
    assert.equal(button(rig.container, "Accept").disabled, true);
    assertNone(findButton(rig.container, "Accept v1"));
  });
});

test("ContractActions: a carried design question left open keeps Accept closed until the server leaves nothing", async (t) => {
  const open = officeGet({ left: [leftItem("question", "Q3")] });
  const settled = officeGet({ left: [] });
  await withRecord(t, { id: officeId, design: carried(), stamp: "a", script: { get: (call) => (call === 1 ? open : settled) } }, async (rig) => {
    await drawn(rig);
    assert.equal(footNote(rig.container), "1 left: 1 decision (Q3). Each can be said in the conversation.");
    // The question's own thread offers its Accept, which takes its recommendation; the contract's Accept is the foot's.
    assert.equal(button(foot(rig.container), "Accept").disabled, true);
    // The question is answered in its design; the page reads the contract again when its stamp moves.
    await rig.rerender({ design: carried(true), stamp: "b" });
    await rig.settle(() => findButton(foot(rig.container), "Accept v1") !== null, "Accept to open once nothing is left");
    assert.equal(button(foot(rig.container), "Accept v1").disabled, false);
    assert.equal(footNote(rig.container), ready);
    assert.ok(foot(rig.container).querySelector(":scope > .inote.ok svg") !== null, "the ready note leads with its check");
  });
});

test("ContractActions: the foot's controls are Talk, Set aside… and Accept, in that order", async (t) => {
  await withRecord(t, { script: { get: () => tideReady }, onTalk: () => undefined }, async (rig) => {
    await drawn(rig);
    assert.deepEqual(footButtons(rig.container), ["Talk about it", "Set aside…", "Accept v2"]);
  });
});

test("ContractActions: the irreversible section on screen is marked shown with the server, which then leaves nothing", async (t) => {
  await withObserver(() =>
    withRecord(t, { script: { get: (call) => (call === 1 ? tideUnshown : tideReady) } }, async (rig) => {
      await drawn(rig);
      assert.equal(footNote(rig.container), "1 left: read “can’t be undone”. Each can be said in the conversation.");
      const section = rig.container.querySelector(`section[aria-label="${irreversible}"]`);
      assert.equal(textOf(section ?? rig.container, ".sec .unread"), "read this before Accept");
      const observer = FakeIntersectionObserver.made.at(-1);
      assert.ok(observer !== undefined, "the irreversible section is observed");
      assert.equal(observer.observed[0]?.getAttribute("aria-label"), irreversible);
      observer.callback([{ isIntersecting: true } as IntersectionObserverEntry], observer as unknown as IntersectionObserver);
      await rig.settle(() => rig.calls.get === 2, "the contract to be read again");
      assert.deepEqual(rig.calls.shown, ["v2 S1 S2"]);
      assert.equal(observer.disconnected, true);
      await rig.settle(() => findButton(rig.container, "Accept v2") !== null, "Accept to open");
      const after = rig.container.querySelector(`section[aria-label="${irreversible}"]`);
      assert.equal(textOf(after ?? rig.container, ".sec .rest"), "you read this");
    }),
  );
});

test("ContractActions: a refused Shown says it was not marked read, and Accept stays closed", async (t) => {
  const refusal = () => {
    throw new ConnectError("contract tidepool/tide-alerts has version 3, not 2", Code.FailedPrecondition);
  };
  await withObserver(() =>
    withRecord(t, { script: { get: () => tideUnshown, shown: refusal } }, async (rig) => {
      await drawn(rig);
      const observer = FakeIntersectionObserver.made.at(-1);
      assert.ok(observer !== undefined);
      observer.callback([{ isIntersecting: true } as IntersectionObserverEntry], observer as unknown as IntersectionObserver);
      await rig.settle(() => alertText(rig.container) !== "", "the refusal to be shown");
      assert.equal(alertText(rig.container), "Not marked as read: contract tidepool/tide-alerts has version 3, not 2. Nothing changed.");
      assert.equal(button(rig.container, "Accept").disabled, true);
    }),
  );
});

test("ContractActions: a press re-reads the contract and sends one Accept with empty words, saying it is accepting", async (t) => {
  const accepted = gate();
  let changed = 0;
  await withRecord(
    t,
    { script: { get: () => tideReady, accept: () => accepted.wait }, onChanged: () => (changed += 1) },
    async (rig) => {
      await drawn(rig);
      await press(button(rig.container, "Accept v2"));
      await rig.settle(() => rig.calls.accept.length === 1, "the Accept to be sent");
      assert.equal(footNote(rig.container), "accepting…");
      assert.equal(button(rig.container, "Accept v2").disabled, true);
      assertNone(findButton(rig.container, "Set aside…"));
      accepted.open();
      await rig.settle(() => rig.calls.get === 3 && changed === 1, "the Accept to finish and the contract drawn again");
      assert.deepEqual(rig.calls.accept, [""]);
      assert.deepEqual(rig.calls.setAside, []);
      assert.deepEqual(rig.calls.reopen, []);
    },
  );
});

test("ContractActions: a press that finds a newer version sends nothing, says so in the bar, and Read v3 draws it", async (t) => {
  const newer = withNewerVersion(tideReady);
  await withRecord(t, { script: { get: (call) => (call === 1 ? tideReady : newer) } }, async (rig) => {
    await drawn(rig);
    await press(button(rig.container, "Accept v2"));
    await rig.settle(() => findButton(rig.container, "Read v3") !== null, "the newer version to be named");
    assert.deepEqual(rig.calls.accept, []);
    assert.equal(
      alertText(foot(rig.container)),
      "v3 arrived while you were reading v2. Nothing was accepted. Read what changed, then accept.",
    );
    assert.ok(foot(rig.container).querySelector("[role=alert] svg") !== null, "the note leads with a warn mark");
    assert.ok(button(rig.container, "Read v3").classList.contains("primary"));
    assert.equal(textOf(rig.container, ".banner span"), "v2 of 3 · not the newest");
    await press(button(rig.container, "Read v3"));
    assertNone(rig.container.querySelector(".banner"));
    assertNone(findButton(rig.container, "Read v3"));
    assert.equal(textOf(rig.container, ".dline .record"), `v3 · proposed ${clock(at("@14:50"))} · no steelman pass read v3`);
  });
});

test("ContractActions: Set aside opens a form in the bar that needs words, then sends one SetAside with them", async (t) => {
  let changed = 0;
  const design = tideDesign();
  await withRecord(
    t,
    { id: feedId, listed: design, script: { get: () => tideReady }, onChanged: () => (changed += 1) },
    async (rig) => {
      await drawn(rig);
      await press(button(rig.container, "Set aside…"));
      const form = foot(rig.container);
      assert.ok(form.classList.contains("asking"));
      assert.equal(textOf(form, ".askq > b"), "Set change-feed aside?");
      assert.equal(
        textOf(form, ".askq .sentence"),
        "Nothing is built from it. It keeps its versions and your words, and Reopen proposes it again. office-alerts and pilot-push start after it, and cannot start while it is set aside.",
      );
      assert.equal(textOf(form, ".form-row .t-label"), "Why, in your words");
      assert.deepEqual(footButtons(rig.container), ["Keep it proposed", "Set aside"]);
      assert.ok(button(rig.container, "Set aside").classList.contains("danger"));
      assert.equal(button(rig.container, "Set aside").disabled, true);
      await type(rig.container, "Not this season.");
      assert.equal(button(rig.container, "Set aside").disabled, false);
      await press(button(rig.container, "Set aside"));
      await rig.settle(() => rig.calls.get === 2 && changed === 1, "the set aside to be sent and the contract drawn again");
      assert.deepEqual(rig.calls.setAside, ["Not this season."]);
      assert.deepEqual(rig.calls.accept, []);
    },
  );
});

test("ContractActions: Keep it proposed closes the form and sends nothing", async (t) => {
  await withRecord(t, { script: { get: () => tideReady } }, async (rig) => {
    await drawn(rig);
    await press(button(rig.container, "Set aside…"));
    await type(rig.container, "Not yet");
    await press(button(rig.container, "Keep it proposed"));
    assertNone(rig.container.querySelector("textarea"));
    assert.deepEqual(rig.calls.setAside, []);
    assert.ok(findButton(rig.container, "Accept v2") !== null);
  });
});

test("ContractActions: on the phone the set-aside form is a sheet over the page, with the same words and buttons", async (t) => {
  await withRecord(t, { narrow: true, script: { get: () => tideReady } }, async (rig) => {
    await drawn(rig);
    await press(button(rig.container, "Set aside…"));
    const sheet = rig.container.querySelector<HTMLElement>('.sheet[role="dialog"]');
    assert.ok(sheet !== null, "the form is a sheet");
    assert.equal(sheet.getAttribute("aria-label"), "Set tide-alerts aside?");
    assert.ok(sheet.querySelector('textarea[aria-label="Why, in your words"]') !== null);
    assert.deepEqual(all(sheet, ".foot button").map((b) => b.textContent.trim()), ["Keep it proposed", "Set aside"]);
    assert.equal(footNote(rig.container), "Set aside: nothing is built from it, and it keeps its versions.");
    await type(sheet, "Later.");
    await press(button(sheet, "Set aside"));
    await rig.settle(() => rig.calls.setAside.length === 1, "the set aside to be sent");
    assert.deepEqual(rig.calls.setAside, ["Later."]);
  });
});

test("ContractActions: a set-aside contract's foot says when, by whom, that nothing was built, and offers Reopen", async (t) => {
  let changed = 0;
  await withRecord(t, { script: { get: () => tideSetAside }, onChanged: () => (changed += 1) }, async (rig) => {
    await drawn(rig);
    assert.equal(footNote(rig.container), `Set aside ${clock(at("@14:40"))}. Nothing was built.`);
    assert.equal(textOf(foot(rig.container), ".by"), "Set aside by you");
    assert.equal(textOf(foot(rig.container), ".why"), "“Not until the pilots’ season ends.”");
    const reopen = button(rig.container, "Reopen");
    assert.ok(reopen.querySelector("svg") !== null, "Reopen carries its retry mark");
    await press(reopen);
    await rig.settle(() => rig.calls.get === 2 && changed === 1, "the reopen to be sent and the contract drawn again");
    assert.deepEqual(rig.calls.reopen, [""]);
    assert.deepEqual(rig.calls.accept, []);
  });
});

test("ContractActions: a refused Accept shows its reason in the bar, and nothing changed", async (t) => {
  let changed = 0;
  const refusal = () => {
    throw new ConnectError("the decision is still open", Code.FailedPrecondition);
  };
  await withRecord(t, { script: { get: () => tideReady, accept: refusal }, onChanged: () => (changed += 1) }, async (rig) => {
    await drawn(rig);
    await press(button(rig.container, "Accept v2"));
    await rig.settle(() => alertText(rig.container) !== "", "the refusal to be shown");
    assert.equal(alertText(foot(rig.container)), "Not accepted: the decision is still open. Nothing changed.");
    assert.equal(changed, 0);
    assert.equal(button(rig.container, "Accept v2").disabled, false);
  });
});

test("ContractActions: a failed re-read at the press sends no Accept and shows its reason", async (t) => {
  const reread = (call: number) => {
    if (call === 1) {
      return tideReady;
    }
    throw new ConnectError("orreryd is not answering", Code.Unavailable);
  };
  await withRecord(t, { script: { get: reread } }, async (rig) => {
    await drawn(rig);
    await press(button(rig.container, "Accept v2"));
    await rig.settle(() => alertText(rig.container) !== "", "the re-read's failure to be shown");
    assert.equal(alertText(rig.container), "Not accepted: orreryd is not answering. Nothing changed.");
    assert.deepEqual(rig.calls.accept, []);
    assert.equal(button(rig.container, "Accept v2").disabled, false);
  });
});

test("ContractActions: a record given another contract drops the one it drew until the other is read", async (t) => {
  const held = new Promise<never>(() => undefined);
  const gets = (call: number) => (call === 1 ? tideReady : held);
  await withRecord(t, { script: { get: gets } }, async (rig) => {
    await drawn(rig);
    await rig.rerender({ id: "harbour/shift-export" });
    await rig.settle(() => rig.calls.get === 2, "the other contract to be asked for");
    assertNone(rig.container.querySelector(".dline"));
    assertNone(findButton(rig.container, "Accept v2"));
    assert.equal(hasText(rig.container, "Reading the contract…"), true);
  });
});

test("ContractActions: a refused Set aside shows its reason in the form, and its words stay for a retry", async (t) => {
  let changed = 0;
  const refusal = () => {
    throw new ConnectError("the contract changed", Code.Aborted);
  };
  await withRecord(t, { script: { get: () => tideReady, setAside: refusal }, onChanged: () => (changed += 1) }, async (rig) => {
    await drawn(rig);
    await press(button(rig.container, "Set aside…"));
    await type(rig.container, "Not this season.");
    await press(button(rig.container, "Set aside"));
    await rig.settle(() => alertText(rig.container) !== "", "the refusal to be shown");
    assert.equal(alertText(foot(rig.container)), "Not set aside: the contract changed. Nothing changed.");
    assert.equal(changed, 0);
    assert.equal(button(rig.container, "Set aside").disabled, false);
    assert.equal(rig.container.querySelector<HTMLTextAreaElement>("textarea")?.value, "Not this season.");
  });
});

test("ContractActions: a refused Reopen shows its reason and the contract stays set aside", async (t) => {
  let changed = 0;
  const refusal = () => {
    throw new ConnectError("the contract was accepted", Code.FailedPrecondition);
  };
  await withRecord(t, { script: { get: () => tideSetAside, reopen: refusal }, onChanged: () => (changed += 1) }, async (rig) => {
    await drawn(rig);
    await press(button(rig.container, "Reopen"));
    await rig.settle(() => alertText(rig.container) !== "", "the refusal to be shown");
    assert.equal(alertText(rig.container), "Not reopened: the contract was accepted. Nothing changed.");
    assert.equal(changed, 0);
    assert.equal(button(rig.container, "Reopen").disabled, false);
    assert.equal(textOf(rig.container, ".dline .record"), `v2 · set aside ${clock(at("@14:40"))}`);
  });
});

test("ContractActions: a read the server refuses shows contract unavailable with the reason", async (t) => {
  const refusal = () => {
    throw new ConnectError("the store is locked", Code.Unavailable);
  };
  await withRecord(t, { script: { get: refusal } }, async (rig) => {
    await rig.settle(() => alertText(rig.container) !== "", "the refusal to be shown");
    assert.equal(alertText(rig.container), "contract unavailable the store is locked");
    assertNone(rig.container.querySelector(".dline"));
  });
});

test("ContractRefused: a contract the server holds no version of yet is being drafted, never unavailable", async (t) => {
  const refusal = () => {
    throw new ConnectError("contract not found", Code.NotFound);
  };
  await withRecord(t, { script: { get: refusal } }, async (rig) => {
    await rig.settle(() => rig.container.querySelector(".cmdbar") !== null, "the record to draw");
    assert.equal(alertText(rig.container), "");
    assert.equal(rig.container.textContent?.includes("contract unavailable"), false);
    assert.equal(footNote(rig.container), "Still being drafted. It can be accepted once it is proposed.");
    assert.equal(button(rig.container, "Accept").disabled, true);
  });
});

test("ContractRefused: a first proposal the checks refused draws its draft, the refused row and its reason", async (t) => {
  const refused = officeGet({
    versions: [],
    working: { version: 1n, contract: officeBody(), requirements: officeRequirements(), writer: "sess-tide-alerts", updated: at("@15:03") },
    refusals: [{ seq: 1n, version: 1n, field: "R4", text: "it names no evidence. Every requirement names the test that proves it.", time: at("@15:03") }],
    left: [leftItem("refused", "R4"), leftItem("revising", officeId)],
  });
  await withRecord(t, { id: officeId, script: { get: () => refused } }, async (rig) => {
    await drawn(rig);
    assert.equal(rig.container.textContent?.includes("contract unavailable"), false);
    assert.equal(textOf(rig.container, ".dline .record"), `not proposed · refused ${clock(at("@15:03"))}`);
    const row = rowOf(rig.container, "R4");
    assert.ok(row.classList.contains("refused"));
    assert.equal(
      textOf(rig.container, ".inote.refused"),
      "Refused by the checks: it names no evidence. Every requirement names the test that proves it.",
    );
    assert.equal(footNote(rig.container), "Still being drafted. It can be accepted once it is proposed.");
    assert.equal(button(rig.container, "Accept").disabled, true);
  });
});

test("ContractRevise: while the Director writes the next version the page draws it, its rows marked, and Accept waits", async (t) => {
  const body = officeBody();
  const revised = officeRequirements(true).filter((requirement) => requirement.id !== "R4");
  const get = officeGet({
    working: { version: 2n, contract: body, requirements: revised, writer: "sess-tide-alerts", updated: at("@15:06"), changedRows: ["R1"] },
    left: [leftItem("revising", officeId)],
  });
  await withRecord(t, { id: officeId, script: { get: () => get } }, async (rig) => {
    await drawn(rig);
    assert.equal(textOf(rowOf(rig.container, "R1"), ".strong"), "A changed table for the next two days alerts the office within a minute.being revised");
    assert.ok(rowOf(rig.container, "R1").classList.contains("pending"));
    assert.equal(textOf(rowOf(rig.container, "R4"), ".chip.live"), "being removed");
    assert.equal(footNote(rig.container), "The Director is revising v1. Accept opens again when v2 is proposed.");
    assert.equal(button(rig.container, "Accept").disabled, true);
    assert.equal(rowControls(rig.container), 0, "nothing is kept or struck while the Director writes");
  });
});

test("ContractActions: Talk about it is drawn only when the page gives onTalk, and presses it", async (t) => {
  let talked = 0;
  await withRecord(t, { script: { get: () => tideReady } }, async (rig) => {
    await drawn(rig);
    assertNone(findButton(rig.container, "Talk about it"));
  });
  await withRecord(t, { script: { get: () => tideReady }, onTalk: () => (talked += 1) }, async (rig) => {
    await drawn(rig);
    await press(button(rig.container, "Talk about it"));
    assert.equal(talked, 1);
  });
});

test("ContractActions: an accepted contract's foot says it is frozen, where, by whom, and opens its epic", async (t) => {
  const opened: string[] = [];
  await withRecord(t, { script: { get: () => tideAccepted }, hasEpic: true, onOpenEpic: (epic) => opened.push(epic) }, async (rig) => {
    await drawn(rig);
    assert.equal(footNote(rig.container), "Accepted, and frozen at v2, in the app.");
    assert.equal(textOf(foot(rig.container), ".by"), `Accepted by you · ${clock(at("@14:40"))}`);
    assert.equal(textOf(foot(rig.container), ".why"), "“Accept, with the next two days only.”");
    assertNone(findButton(rig.container, "Accept"));
    await press(button(rig.container, "Open its epic"));
    assert.deepEqual(opened, [id]);
  });
});

test("ContractActions: an accepted contract with no epic offers Set aside, and one with an epic does not", async (t) => {
  await withRecord(t, { script: { get: () => tideAccepted }, hasEpic: false }, async (rig) => {
    await drawn(rig);
    assert.ok(findButton(rig.container, "Set aside…") !== null);
    assertNone(findButton(rig.container, "Open its epic"));
  });
  await withRecord(t, { script: { get: () => tideAccepted }, hasEpic: true, onOpenEpic: () => undefined }, async (rig) => {
    await drawn(rig);
    assertNone(findButton(rig.container, "Set aside…"));
  });
});

test("ContractBy: a contract accepted in the conversation reads so with his words, and one accepted for him reads the Director", async (t) => {
  const said = officeGet({ state: "accepted", states: [accepting(1n, "@15:12", inTheConversation("Accept office-alerts and pilot-push."))] });
  await withRecord(t, { id: officeId, script: { get: () => said } }, async (rig) => {
    await drawn(rig);
    assert.equal(textOf(rig.container, ".dline .by"), `Accepted by you · ${clock(at("@15:12"))} · in the conversation`);
    assert.equal(textOf(rig.container, ".dline .why"), "“Accept office-alerts and pilot-push.”");
    assert.equal(footNote(rig.container), "Accepted, and frozen at v1, in the conversation.");
    assert.equal(rig.container.textContent?.includes("the session"), false);
  });
  const delegated = officeGet({ state: "accepted", states: [accepting(1n, "@15:08", forYou())] });
  await withRecord(t, { id: officeId, design: carried(true), script: { get: () => delegated } }, async (rig) => {
    await drawn(rig);
    const mark = rig.container.querySelector<HTMLElement>(".dline .by");
    assert.ok(mark !== null && mark.classList.contains("convo"), "the Director's mark is in the engine's colour");
    assert.equal(mark.textContent, `Accepted by the Director · ${clock(at("@15:08"))}`);
    assert.equal(
      textOf(rig.container, ".dline .why"),
      `for you, under your words of ${clock(at("@13:58"))}: “Accept the contracts and start the epics.” Closure was ready; its one decision and its added row are settled.`,
    );
    assert.equal(footNote(rig.container), "Accepted, and frozen at v1.");
  });
});

test("ContractActions: a proposed contract whose conversation has ended says so, and Accept still opens when nothing is left", async (t) => {
  await withRecord(t, { script: { get: () => tideReady }, live: false }, async (rig) => {
    await drawn(rig);
    assert.equal(footNote(rig.container), ended);
    assert.deepEqual(footButtons(rig.container), ["Set aside…", "Accept v2"]);
  });
  await withRecord(t, { script: { get: () => tideProposed }, live: false }, async (rig) => {
    await drawn(rig);
    assert.equal(button(rig.container, "Accept").disabled, true);
  });
  await withRecord(t, { script: { get: () => tideSetAside }, live: false }, async (rig) => {
    await drawn(rig);
    assert.equal(hasText(rig.container, ended), false);
    assert.ok(findButton(rig.container, "Reopen") !== null);
  });
});

test("ContractActions: a reopened contract says when it was set aside and reopened, at its top and in its record words", async (t) => {
  const reopened = officeGet({ states: [settingAside(1n, "@15:10", "Not now. The office can ask us."), reopening(1n, "@15:40")] });
  await withRecord(t, { id: officeId, script: { get: () => reopened } }, async (rig) => {
    await drawn(rig);
    assert.equal(
      textOf(rig.container, ".contract-record > .inote.reopened"),
      `Reopened ${clock(at("@15:40"))}. It was set aside at ${clock(at("@15:10"))}: “Not now. The office can ask us.”`,
    );
    assert.equal(
      textOf(rig.container, ".dline .record"),
      `v1 · set aside ${clock(at("@15:10"))} · reopened ${clock(at("@15:40"))}`,
    );
  });
});

test("ContractVersions: the decision line says the care and who set it, the decisions open, and the length as a meter", async (t) => {
  await withRecord(t, { id: officeId, design: carried(), script: { get: () => officeGet() } }, async (rig) => {
    await drawn(rig);
    assert.equal(textOf(rig.container, ".dline .care"), "Level of care severe set by F2");
    assert.equal(textOf(rig.container, ".dline .facts .is-attention"), "1", "the carried question counts");
    const meter = rig.container.querySelector<HTMLElement>(".dline .meter");
    assert.ok(meter !== null);
    assert.equal(textOf(meter, ".name"), "length");
    assert.equal(textOf(meter, ".value"), "31 lines");
    assert.ok(meter.classList.contains("level-ok"));
    assert.equal(meter.getAttribute("title"), "31 lines of rows and prose above the checks. Long from 41, very long from 61; never refused.");
  });
  await withRecord(t, { id: officeId, script: { get: () => officeGet({ length: officeLength(47n) }) } }, async (rig) => {
    await drawn(rig);
    assert.equal(textOf(rig.container, ".dline .meter .value"), "47 lines · long");
    assert.ok(rig.container.querySelector(".dline .meter.level-warn") !== null);
  });
  await withRecord(t, { id: officeId, script: { get: () => officeGet({ length: null }) } }, async (rig) => {
    await drawn(rig);
    assertNone(rig.container.querySelector(".dline .meter"), "an uncounted contract draws no meter");
  });
});

test("ContractVersions: the record words say the steelman pass that read the version, from the design's steps", async (t) => {
  await withRecord(t, { id: officeId, design: carried(), script: { get: () => officeGet() } }, async (rig) => {
    await drawn(rig);
    assert.equal(textOf(rig.container, ".dline .record"), `v1 · proposed ${clock(at("@15:03"))}, after the steelman’s closure`);
  });
});

test("ContractVersions: the line names the conversation that wrote it, which a press opens", async (t) => {
  let opened = 0;
  await withRecord(t, { script: { get: () => tideReady }, onOpenWriter: () => (opened += 1) }, async (rig) => {
    await drawn(rig);
    const line = rig.container.querySelector<HTMLElement>(".dline .by-line");
    assert.ok(line !== null);
    assert.ok(line.querySelector("svg") !== null, "the line leads with the chat mark");
    assert.equal(line.textContent, "written by the Director in writer sess-tide-16");
    await press(button(line, "writer sess-tide-16"));
    assert.equal(opened, 1);
  });
});

test("ContractStart: the line says what the contract starts after in its design, or that it starts first", async (t) => {
  const design = tideDesign({ feed: acceptedIn("released", feedId) });
  await withRecord(t, { id: officeId, listed: design, script: { get: () => officeGet() } }, async (rig) => {
    await drawn(rig);
    assert.equal(textOf(rig.container, ".dline .afters"), "afterchange-feed");
    assert.ok(rig.container.querySelector('.dline .chip.after.ok[data-after="tidepool-4f1c2aa/change-feed"]') !== null);
  });
  await withRecord(t, { id: feedId, listed: design, script: { get: () => tideReady } }, async (rig) => {
    await drawn(rig);
    assert.equal(textOf(rig.container, ".dline .afters"), "starts first");
  });
});

test("ContractVersions: an accepted contract links its epic with where it stands, and a press opens the epic", async (t) => {
  const opened: string[] = [];
  const design = tideDesign({ feed: acceptedIn("released", feedId), office: acceptedIn("built", officeId) });
  const accepted = officeGet({ state: "accepted", states: [accepting(1n, "@15:04", inTheApp())] });
  await withRecord(
    t,
    {
      id: officeId,
      listed: design,
      hasEpic: true,
      epic: { words: "building · 16 min", detail: officeEpic() },
      onOpenEpic: (epic) => opened.push(epic),
      script: { get: () => accepted },
    },
    async (rig) => {
      await drawn(rig);
      const link = button(rig.container, "its epic · building · 1 of 4 proven");
      assert.ok(link.querySelector("svg") !== null, "the link leads with the pools mark");
      await press(link);
      assert.deepEqual(opened, [officeId]);
    },
  );
});

test("ContractVersions: no epic link when the contract has no epic, or is not accepted", async (t) => {
  await withRecord(t, { script: { get: () => tideAccepted }, hasEpic: false, onOpenEpic: () => undefined }, async (rig) => {
    await drawn(rig);
    assertNone(rig.container.querySelector(".dline .epic-link"));
  });
  await withRecord(t, { script: { get: () => tideProposed }, hasEpic: true, onOpenEpic: () => undefined }, async (rig) => {
    await drawn(rig);
    assertNone(rig.container.querySelector(".dline .epic-link"));
  });
});

test("ContractVersions: the versions toggle carries a chevron, and its table names five columns, steelman last", async (t) => {
  await withRecord(t, { script: { get: () => tideProposed } }, async (rig) => {
    await drawn(rig);
    const toggle = button(rig.container, "2 versions");
    assert.equal(toggle.getAttribute("aria-expanded"), "false");
    assert.ok(toggle.querySelector("svg") !== null);
    await press(toggle);
    assert.equal(button(rig.container, "2 versions").getAttribute("aria-expanded"), "true");
    const head = rig.container.querySelector(".tbl.versions .tr.head");
    assert.deepEqual(
      [...(head?.querySelectorAll("span") ?? [])].map((cell) => cell.textContent),
      ["", "when", "by", "what changed", "steelman"],
    );
  });
});

test("ContractVersions: the versions list shows the newest first, each with its time, the Director, what changed and its pass", async (t) => {
  await withRecord(t, { id: officeId, design: carried(), script: { get: () => officeGet({ versions: [1, 2] }) } }, async (rig) => {
    await drawn(rig);
    await press(button(rig.container, "2 versions"));
    const rows = all(rig.container, ".tbl.versions button.tr");
    assert.deepEqual(rows.map((row) => textOf(row, ".chip")), ["v2", "v1"]);
    assert.ok(rows[0].querySelector(".chip.new") !== null, "the newest is marked new");
    assert.deepEqual(rows.map((row) => textOf(row, ".id")), [clock(at("@15:07")), clock(at("@15:03"))]);
    assert.ok(rows[0].textContent.includes("the Director"));
    assert.deepEqual(all(rows[0], ".idc").map((chip) => chip.textContent.trim()), ["R1"]);
    assert.ok(rows[0].textContent.includes("Q3 settled by you: the next two days only."));
    assert.deepEqual(rows.map((row) => textOf(row, ".chip.pass")), ["no pass read it", "read by closure"]);
    assert.ok(rows[0].classList.contains("cur"), "the version drawn is marked");
  });
});

test("ContractVersions: an older version is read-only, says it is not the newest, and reads the newest back", async (t) => {
  await withRecord(t, { script: { get: () => tideProposed } }, async (rig) => {
    await drawn(rig);
    await press(button(rig.container, "2 versions"));
    await press(versionRow(rig.container, "v1"));
    assert.equal(textOf(rig.container, ".banner span"), "v1 of 2 · not the newest");
    assert.ok(rowOf(rig.container, "F2").textContent.includes("reduce: one alert per table and day."));
    assertNone(findButton(rig.container, "Set aside…"));
    assert.equal(footNote(rig.container), "This is not the newest version. Read the newest to accept it.");
    await press(button(rig.container, "Read the newest"));
    assertNone(rig.container.querySelector(".banner"));
    assert.ok(rowOf(rig.container, "F2").textContent.includes("reduce: one alert per table; repeats are dropped."));
  });
});

test("ContractVersions: an older version is not Accept-able, though the server leaves nothing", async (t) => {
  await withRecord(t, { script: { get: () => tideReady } }, async (rig) => {
    await drawn(rig);
    await press(button(rig.container, "2 versions"));
    await press(versionRow(rig.container, "v1"));
    assert.equal(button(rig.container, "Accept").disabled, true);
    await press(button(rig.container, "Read the newest"));
    assert.equal(button(rig.container, "Accept v2").disabled, false);
  });
});

test("ContractVersions: an older version of a set-aside contract draws no Reopen, and the newest still does", async (t) => {
  await withRecord(t, { script: { get: () => tideSetAside } }, async (rig) => {
    await drawn(rig);
    await press(button(rig.container, "2 versions"));
    await press(versionRow(rig.container, "v1"));
    assert.equal(textOf(rig.container, ".banner span"), "v1 of 2 · not the newest");
    assertNone(findButton(rig.container, "Reopen"));
    await press(button(rig.container, "Read the newest"));
    assert.equal(button(rig.container, "Reopen").disabled, false);
  });
});

test("ContractVersions: a contract with one version reads 1 version and lists only that one", async (t) => {
  const single = create(ContractsGetResponseSchema, { ...tideProposed, versions: tideProposed.versions.slice(0, 1) });
  await withRecord(t, { script: { get: () => single } }, async (rig) => {
    await drawn(rig);
    await press(button(rig.container, "1 version"));
    assert.equal(all(rig.container, ".tbl.versions button.tr").length, 1);
  });
});

test("ContractMine: row controls are drawn while live on the newest proposed version, each naming its row with its contract", async (t) => {
  const abouts: RowAbout[] = [];
  await withRecord(t, { script: { get: () => tideProposed }, onAbout: (about) => abouts.push(about) }, async (rig) => {
    await drawn(rig);
    await press(talkButton(rowOf(rig.container, "F2")));
    assert.deepEqual(abouts, [{ id: "tide-alerts F2", text: "The office received the same alert many times." }]);
    await press(button(rig.container, "Keep"));
    await rig.settle(() => rig.calls.keep.length === 1 && rig.calls.get === 2, "the Keep to be sent and the record drawn again");
    assert.deepEqual(rig.calls.keep, ["A1"]);
  });
});

test("ContractMine: the rows an open decision concerns are marked as mine", async (t) => {
  await withRecord(t, { script: { get: () => tideProposed } }, async (rig) => {
    await drawn(rig);
    assert.equal(rowOf(rig.container, "R1").classList.contains("attention"), true);
    assert.equal(rowOf(rig.container, "R2").classList.contains("attention"), false);
  });
});

test("ContractMine: a question of the whole design is carried by each contract, as the server leaves it", async (t) => {
  const design: ContractDesign = {
    ...carried(true),
    questions: [create(DesignQuestionSchema, { id: 1n, contract: "", text: "What would you mind going wrong?", options: ["As guessed"], recommendation: "As guessed" })],
  };
  await withRecord(t, { id: officeId, design, script: { get: () => officeGet({ left: [leftItem("question", "Q1")] }) } }, async (rig) => {
    await drawn(rig);
    assert.ok(rig.container.querySelector('.ask.qthread[aria-label="question Q1"]') !== null);
    assert.equal(textOf(rig.container, ".dline .facts .is-attention"), "1");
  });
});

test("ContractMine: a question of the whole design once answered is the design's, and is not drawn on the contract", async (t) => {
  const design: ContractDesign = {
    ...carried(true),
    questions: [
      create(DesignQuestionSchema, { id: 1n, contract: "", text: "What would you mind going wrong?", answer: "As guessed", answered: at("@13:19") }),
      q3(true),
    ],
  };
  await withRecord(t, { id: officeId, design, script: { get: () => officeGet({ left: [] }) } }, async (rig) => {
    await drawn(rig);
    assertNone(rig.container.querySelector('[aria-label="question Q1"]'));
    assert.ok(rig.container.querySelector('[aria-label="question Q3"]') !== null, "the contract's own question is drawn settled");
  });
});

test("ContractMine: no row control is drawn once the conversation has ended, on an older version, or accepted", async (t) => {
  const onAbout = () => undefined;
  await withRecord(t, { script: { get: () => tideProposed }, live: false, onAbout }, async (rig) => {
    await drawn(rig);
    assert.equal(rowControls(rig.container), 0);
  });
  await withRecord(t, { script: { get: () => tideProposed }, live: true, onAbout }, async (rig) => {
    await drawn(rig);
    await press(button(rig.container, "2 versions"));
    await press(versionRow(rig.container, "v1"));
    assert.equal(rowControls(rig.container), 0);
  });
  await withRecord(t, { script: { get: () => tideAccepted }, live: true, onAbout }, async (rig) => {
    await drawn(rig);
    assert.equal(rowControls(rig.container), 0);
  });
});

test("ContractMine: a set-aside contract with a decision open draws no attention and says Decisions needed: none", async (t) => {
  await withRecord(t, { script: { get: () => tideSetAside } }, async (rig) => {
    await drawn(rig);
    assert.equal(rig.container.querySelectorAll(".attention").length, 0);
    assert.equal(rig.container.querySelectorAll(".unread").length, 0);
    assert.equal(textOf(rig.container, ".dline .facts > span:nth-child(2)"), "Decisions needed: none");
  });
});

test("ContractMine: an older version of a proposed contract draws no attention and says Decisions needed: none", async (t) => {
  const withOpen = create(ContractsGetResponseSchema, {
    ...tideProposed,
    versions: [{ ...tideProposed.versions[0], decisions: tideProposed.versions[1].decisions }, tideProposed.versions[1]],
  });
  await withRecord(t, { script: { get: () => withOpen } }, async (rig) => {
    await drawn(rig);
    await press(button(rig.container, "2 versions"));
    await press(versionRow(rig.container, "v1"));
    assert.equal(rig.container.querySelectorAll(".attention").length, 0);
    assert.equal(textOf(rig.container, ".dline .facts > span:nth-child(2)"), "Decisions needed: none");
  });
});

test("ContractMine: the row control of the About is lit in the record, and no other", async (t) => {
  await withRecord(t, { script: { get: () => tideProposed }, onAbout: () => undefined, aboutId: "tide-alerts F2" }, async (rig) => {
    await drawn(rig);
    assert.deepEqual(
      all(rig.container, ".say.on").map((say) => say.closest(".tr")?.getAttribute("data-row")),
      ["F2"],
    );
  });
});
