import assert from "node:assert/strict";
import { type TestContext, test } from "node:test";

import { create } from "@bufbuild/protobuf";
import { Code, createRouterTransport } from "@connectrpc/connect";
import { render } from "preact";
import { act } from "preact/test-utils";

import { nothingChanged } from "./accountswrite";
import { App } from "./app";
import { createClients } from "./client";
import { type AccountsServe, accountsServe } from "./fixtures/accounts";
import { type Account, AccountSchema, RouteRegistrySchema } from "./gen/orrery/v1/accounts_pb";
import type { SeenClock } from "./seen";
import { mockTimers } from "./testclock";
import { assertNone, installTestDom, removeTestDom, teardownOnce } from "./testdom";
import { turn, until } from "./testwait";
import { noUsage, type UsageData } from "./usagedata";

// now is the fake clock, in unix seconds. Every time the checks draw is set from it, and no check reads the wall clock.
const now = 1_800_000_000;

// narrowQuery is the query the App's wide flag reads: the window is wide at 760px and wider, and narrow below it.
const narrowQuery = "(min-width: 760px)";

// narrowWidth is the window width the checks draw at, under 760px.
const narrowWidth = 390;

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

// Query is the query list a window's matchMedia returns.
type Query = ReturnType<ReturnType<typeof installTestDom>["matchMedia"]>;

// notMatching is the query list the window gives the wide query under 760px: it matches nothing, and never changes.
function notMatching(media: string): Query {
  return {
    media,
    matches: false,
    addEventListener: () => undefined,
    removeEventListener: () => undefined,
  } as unknown as Query;
}

// narrowMedia makes the window's wide query match nothing, as a window under 760px does, and leaves every other query to the
// window.
function narrowMedia(window: ReturnType<typeof installTestDom>): void {
  const matchMedia = window.matchMedia.bind(window);
  window.matchMedia = (query: string) => (query === narrowQuery ? notMatching(query) : matchMedia(query));
}

// Drawn is a check's view of what it drew: the fake of the accounts and routes, the DOM the page draws into, and settle, which
// waits until ready holds, letting the page draw between checks.
interface Drawn {
  fake: AccountsServe;
  container: HTMLElement;
  settle(ready: () => boolean, what: string): Promise<void>;
}

// withNarrowApp draws the App under 760px, over a fake whose default account is defaultAccount, on a fake clock, and runs check.
// The App is unmounted and the DOM removed when check returns or throws.
async function withNarrowApp(
  t: TestContext,
  defaultAccount: string,
  check: (drawn: Drawn) => Promise<void>,
): Promise<void> {
  mockTimers(t, ["setTimeout", "setInterval"]);
  const window = installTestDom();
  window.innerWidth = narrowWidth;
  narrowMedia(window);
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

// sheetTitled is the sheet under root whose title is title, which must be drawn.
function sheetTitled(root: ParentNode, title: string): HTMLElement {
  return one(root, `[role="dialog"][aria-label="${title}"]`);
}

// rowOf is the accounts' row of the account with id.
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

test("UsageNarrow: a tap on the band opens the accounts as a Sheet, not as a popover beside the band", async (t: TestContext) => {
  await withNarrowApp(t, "max-1", async ({ container }) => {
    assertNone(
      container.querySelector('[role="dialog"][aria-label="Claude accounts"]'),
      "the accounts are open before the band is pressed",
    );
    await press(one(container, ".uband"));
    const sheet = sheetTitled(container, "Claude accounts");
    assert.ok(sheet.classList.contains("sheet"), "the accounts are not drawn in a Sheet");
    assert.equal(
      sheet.querySelectorAll(".up-row").length,
      accounts.length,
      "the Sheet does not draw a row for each account",
    );
    assertNone(container.querySelector(".upop"), "the popover is drawn beside the band under 760px");
  });
});

test("UsageNarrow: Use asks in a Sheet of its own, naming the account, and its Make default makes the one call", async (t: TestContext) => {
  await withNarrowApp(t, "max-1", async ({ container, fake, settle }) => {
    await press(one(container, ".uband"));
    await press(buttonIn(rowOf(container, "max-2"), "Use"));
    assertNone(
      container.querySelector('[role="dialog"][aria-label="Claude accounts"]'),
      "the accounts Sheet is still drawn under the Use Sheet",
    );
    assertNone(container.querySelector(".up-ask"), "Use asks in its row as well as in the Sheet");
    const ask = sheetTitled(container, "Make max-2 the default?");
    assert.equal(
      one(ask, ".sure").textContent,
      "Directories with no pin send their requests to it.",
      "the Use Sheet does not say what Make default does",
    );
    assert.deepEqual(setDefaultCalls(fake), [], "asking made a call");
    await press(buttonIn(ask, "Make default"));
    await settle(() => container.querySelector(".toast") !== null, "the done toast");
    assert.deepEqual(setDefaultCalls(fake), ["max-2"], "Make default did not send one Accounts.SetDefault naming max-2");
    assert.equal(one(container, ".toast .grow").textContent, "max-2 is the default account.", "the done toast does not name the default");
    assertNone(
      container.querySelector('[role="dialog"][aria-label="Make max-2 the default?"]'),
      "the Use Sheet is still drawn after its call is done",
    );
  });
});

test("UsageNarrow: a refused Make default shows its words in the Use Sheet, and not in the accounts", async (t: TestContext) => {
  await withNarrowApp(t, "max-1", async ({ container, fake, settle }) => {
    fake.refuseNext("Accounts.SetDefault", Code.NotFound, "account: unknown id");
    await press(one(container, ".uband"));
    await press(buttonIn(rowOf(container, "max-2"), "Use"));
    await press(buttonIn(sheetTitled(container, "Make max-2 the default?"), "Make default"));
    await settle(
      () => container.querySelector('[role="dialog"][aria-label="Make max-2 the default?"] [role="status"]') !== null,
      "the refused call's words",
    );
    assert.equal(
      one(sheetTitled(container, "Make max-2 the default?"), '[role="status"]').textContent,
      `Not made the default: account: unknown id ${nothingChanged}`,
      "the refusal's words in the Use Sheet do not give its reason and that nothing changed",
    );
    assertNone(
      container.querySelector('[role="dialog"][aria-label="Claude accounts"]'),
      "the refusal left the accounts Sheet drawn",
    );
    assert.deepEqual(setDefaultCalls(fake), ["max-2"], "the refused call was not the only call");
    assertNone(container.querySelector(".toast"), "a refused call offered a done toast");
  });
});
