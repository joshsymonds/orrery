import assert from "node:assert/strict";
import { type TestContext, test } from "node:test";

import { create } from "@bufbuild/protobuf";
import { Code, createRouterTransport } from "@connectrpc/connect";
import { render } from "preact";
import { act } from "preact/test-utils";

import { App } from "./app";
import { couldNotTell, nothingChanged } from "./accountswrite";
import { createClients } from "./client";
import { type AccountsServe, accountsServe } from "./fixtures/accounts";
import { type Account, AccountSchema, RouteRegistrySchema } from "./gen/orrery/v1/accounts_pb";
import type { SeenClock } from "./seen";
import { mockTimers } from "./testclock";
import { assertNone, installTestDom, removeTestDom, teardownOnce } from "./testdom";
import { turn, until } from "./testwait";
import { noUsage, type UsageData } from "./usagedata";
import { bandRows } from "./usagemodel";
import { UsagePopover } from "./usagepopover";

// now is the fake clock, in unix seconds. Every time the checks draw is set from it, and no check reads the wall clock.
const now = 1_800_000_000;

// wideWidth is the window width the App is drawn at, past the 760px query the inbox's stacked layout follows.
const wideWidth = 1024;

const noop = () => undefined;

// stillClock is a seen clock whose timers never fire, so the App's toast stays until a check takes it away.
const stillClock: SeenClock = {
  now: () => now * 1000,
  setTimeout: () => 0,
  clearTimeout: () => {},
};

// accounts are the invented accounts the checks use: three Claude Max accounts, each named as its id.
const accounts: Account[] = ["max-1", "max-2", "max-3"].map((id) =>
  create(AccountSchema, { id, name: id, provider: "claude", plan: "Claude Max" }),
);

// usageOf is the usage the checks draw: the accounts, with defaultAccount as the default, and no limit reading.
function usageOf(defaultAccount: string): UsageData {
  return { ...noUsage, accounts, defaultAccount, answered: true };
}

// Drawn is a check's view of what it drew: the fake of the accounts and routes, the DOM the page draws into, and settle, which
// waits until ready holds, letting the page draw between checks.
interface Drawn {
  fake: AccountsServe;
  container: HTMLElement;
  settle(ready: () => boolean, what: string): Promise<void>;
}

// Page is a check's view of the popover: what it drew, the account of each call that set the default, in order, and how many
// times a call ended and the accounts were to be read again.
interface Page extends Drawn {
  dones: string[];
  reads: { count: number };
}

// withPopover draws the popover over a fake whose default account is defaultAccount, on a fake clock, and runs check. The popover
// is unmounted and the DOM removed when check returns or throws.
async function withPopover(t: TestContext, defaultAccount: string, check: (page: Page) => Promise<void>): Promise<void> {
  mockTimers(t, ["setTimeout", "setInterval"]);
  const window = installTestDom();
  const fake = accountsServe({ accounts, registry: create(RouteRegistrySchema), defaultAccount });
  const clients = createClients(createRouterTransport((router) => fake.register(router)));
  const container = document.createElement("div");
  document.body.append(container);
  const dones: string[] = [];
  const reads = { count: 0 };
  const teardown = teardownOnce(t.signal, async () => {
    await act(() => {
      render(null, container);
    });
    container.remove();
    await removeTestDom(window);
  });
  const settle = (ready: () => boolean, what: string) => until(t.signal, ready, what, { step: () => act(turn) });
  try {
    await act(() => {
      render(
        <UsagePopover
          rows={bandRows(usageOf(defaultAccount), now)}
          now={now}
          use={{
            accounts: clients.accounts,
            onDone: (account) => {
              dones.push(account);
            },
            onRead: () => {
              reads.count += 1;
            },
          }}
          onAccounts={noop}
          onClose={noop}
        />,
        container,
      );
    });
    await check({ fake, container, dones, reads, settle });
  } finally {
    await teardown();
  }
}

// withApp draws the App, wide, over a fake whose default account is defaultAccount, on a fake clock, and runs check. The App is
// unmounted and the DOM removed when check returns or throws.
async function withApp(t: TestContext, defaultAccount: string, check: (drawn: Drawn) => Promise<void>): Promise<void> {
  mockTimers(t, ["setTimeout", "setInterval"]);
  const window = installTestDom();
  window.innerWidth = wideWidth;
  const fake = accountsServe({ accounts, registry: create(RouteRegistrySchema), defaultAccount });
  const clients = createClients(createRouterTransport((router) => fake.register(router)));
  const container = document.createElement("div");
  document.body.append(container);
  const teardown = teardownOnce(t.signal, async () => {
    await act(() => {
      render(null, container);
    });
    container.remove();
    await removeTestDom(window);
  });
  const settle = (ready: () => boolean, what: string) => until(t.signal, ready, what, { step: () => act(turn) });
  try {
    await act(() => {
      render(
        <App
          rows={[]}
          now={now}
          clients={clients}
          seenClock={stillClock}
          usage={usageOf(defaultAccount)}
          onAddress={noop}
        />,
        container,
      );
    });
    await check({ fake, container, settle });
  } finally {
    await teardown();
  }
}

// one returns the first element under root that matches selector, which must be there.
function one(root: ParentNode, selector: string): HTMLElement {
  const found = root.querySelector<HTMLElement>(selector);
  assert.ok(found !== null, `no element matches ${selector}`);
  return found;
}

// rowOf is the popover's row of the account with id.
function rowOf(root: ParentNode, id: string): HTMLElement {
  return one(root, `.up-row[data-account="${id}"]`);
}

// buttonIn is the button under root whose text is label, which must be there.
function buttonIn(root: ParentNode, label: string): HTMLButtonElement {
  const found = [...root.querySelectorAll<HTMLButtonElement>("button")].find((button) => button.textContent === label);
  assert.ok(found !== undefined, `no ${label} button`);
  return found;
}

// setDefaultCalls are the accounts the Accounts.SetDefault calls the fake received name, in order.
function setDefaultCalls(fake: AccountsServe): string[] {
  return fake.calls.flatMap((call) => (call.method === "Accounts.SetDefault" ? [call.request.account] : []));
}

// press clicks the element, and lets Preact draw what the click changed.
async function press(element: Element): Promise<void> {
  await act(() => {
    element.dispatchEvent(new Event("click", { bubbles: true, cancelable: true }));
  });
}

// ask presses Use in the row of account, which asks the question in that row.
async function ask(container: HTMLElement, account: string): Promise<void> {
  await press(buttonIn(rowOf(container, account), "Use"));
}

// make presses Make default in the question the popover asks, which makes the account the default.
async function make(container: HTMLElement): Promise<void> {
  await press(buttonIn(one(container, ".up-ask"), "Make default"));
}

test("UsageUse: Use on an account other than the default sends one Accounts.SetDefault naming it", async (t: TestContext) => {
  await withPopover(t, "max-1", async ({ container, fake, dones, settle }) => {
    await ask(container, "max-2");
    assert.equal(
      one(rowOf(container, "max-2"), ".up-q").textContent,
      "Make max-2 the default? Directories with no pin send their requests to it.",
      "the question does not name the account and what it does",
    );
    await make(container);
    await settle(() => dones.length === 1, "the call's done report");
    assert.deepEqual(
      fake.calls.map((call) => call.method),
      ["Accounts.SetDefault"],
      "Make default did not send one Accounts.SetDefault and no other call",
    );
    assert.deepEqual(setDefaultCalls(fake), ["max-2"], "the call does not name max-2");
    assert.deepEqual(dones, ["max-2"], "the done report names the wrong account");
  });
});

test("UsageUse: the default account reads in use and offers no Use", async (t: TestContext) => {
  await withPopover(t, "max-1", async ({ container }) => {
    assert.equal(one(rowOf(container, "max-1"), ".up-inuse").textContent, "in use", "the default account does not read in use");
    assertNone(rowOf(container, "max-1").querySelector(".up-use"), "the default account reads in use and still offers Use");
    one(rowOf(container, "max-2"), ".up-use");
    one(rowOf(container, "max-3"), ".up-use");
  });
});

test("UsageUse: with no default account, every row offers Use and none reads in use", async (t: TestContext) => {
  await withPopover(t, "", async ({ container }) => {
    assert.equal(container.querySelectorAll(".up-row").length, accounts.length, "the popover does not draw a row for each account");
    for (const account of accounts) {
      one(rowOf(container, account.id), ".up-use");
    }
    assertNone(container.querySelector(".up-inuse"), "a row reads in use with no default account");
  });
});

test("UsageUse: Cancel takes the question away and makes no call", async (t: TestContext) => {
  await withPopover(t, "max-1", async ({ container, fake }) => {
    await ask(container, "max-2");
    await press(buttonIn(one(container, ".up-ask"), "Cancel"));
    assertNone(container.querySelector(".up-ask"), "Cancel leaves the question drawn");
    assert.equal(fake.calls.length, 0, "Cancel made a call");
  });
});

test("UsageUse: a refused Make default says in its row why nothing changed, and the default stands", async (t: TestContext) => {
  await withPopover(t, "max-1", async ({ container, fake, dones, reads, settle }) => {
    fake.refuseNext("Accounts.SetDefault", Code.NotFound, "account: unknown id");
    await ask(container, "max-2");
    await make(container);
    await settle(() => container.querySelector(".up-note") !== null, "the refused call's words");
    assert.equal(
      one(rowOf(container, "max-2"), ".up-note").textContent,
      `Not made the default: account: unknown id ${nothingChanged}`,
      "the refusal's words do not give its reason and that nothing changed",
    );
    assert.deepEqual(dones, [], "a refused call reported done");
    assert.equal(reads.count, 1, "the call did not read the accounts once after it ended");
    assert.equal(one(rowOf(container, "max-1"), ".up-inuse").textContent, "in use", "the refusal moved the default");
  });
});

test("UsageUse: a Make default with no answer says in its row that it could not tell", async (t: TestContext) => {
  await withPopover(t, "max-1", async ({ container, fake, dones, settle }) => {
    fake.dropNext("Accounts.SetDefault");
    await ask(container, "max-3");
    await make(container);
    await settle(() => container.querySelector(".up-note") !== null, "the call's words");
    assert.equal(one(rowOf(container, "max-3"), ".up-note").textContent, couldNotTell, "the row does not say it could not tell");
    assert.deepEqual(dones, [], "a call with no answer reported done");
  });
});

test("UsageUse: a Use that sets the default shows a toast naming it and shuts the popover, and the popover then reads that account in use", async (t: TestContext) => {
  await withApp(t, "max-1", async ({ fake, container, settle }) => {
    await press(one(container, ".uband"));
    await ask(container, "max-2");
    await make(container);
    await settle(() => container.querySelector(".toast") !== null, "the done toast");
    assert.equal(one(container, ".toast .grow").textContent, "max-2 is the default account.", "the toast does not name the default");
    assertNone(container.querySelector(".toast button"), "the toast offers an action");
    assertNone(container.querySelector(".upop"), "the popover stays open after its call is done");
    assert.deepEqual(setDefaultCalls(fake), ["max-2"], "the call does not name max-2");
    await press(one(container, ".uband"));
    await settle(() => container.querySelector('.up-row[data-account="max-2"] .up-inuse') !== null, "max-2 reads in use");
    assertNone(container.querySelector('.up-row[data-account="max-1"] .up-inuse'), "max-1 still reads in use");
  });
});
