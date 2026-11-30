import assert from "node:assert/strict";
import { type TestContext, test } from "node:test";

import { createRouterTransport } from "@connectrpc/connect";
import { render } from "preact";
import { act } from "preact/test-utils";

import { createClients } from "./client";
import { type AccountsServe, accountsServe, accounts as seedAccounts, registry as seedRegistry } from "./fixtures/accounts";
import { iconPath } from "./glyphs";
import { RouteContexts } from "./routecontexts";
import { assertNone, installTestDom, removeTestDom, teardownOnce } from "./testdom";

// Section is a check's view of the contexts section: the fake of the accounts and routes it writes through, and the DOM it
// draws into.
interface Section {
  fake: AccountsServe;
  container: HTMLElement;
}

// withSection draws the contexts section over the fixture's registry, in a fresh DOM, and runs check. The section is unmounted and
// the DOM removed when check returns or throws.
async function withSection(t: TestContext, check: (section: Section) => Promise<void>): Promise<void> {
  const window = installTestDom();
  const fake = accountsServe({ accounts: seedAccounts, registry: seedRegistry });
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
  try {
    await act(() => {
      render(
        <RouteContexts
          registry={seedRegistry}
          clients={clients}
          changeRegistry={() => undefined}
          reread={() => Promise.resolve(null)}
        />,
        container,
      );
    });
    await check({ fake, container });
  } finally {
    await teardown();
  }
}

// cardOf is the context card the section draws for the context with id, which must be drawn.
function cardOf(container: HTMLElement, id: string): HTMLElement {
  const card = container.querySelector<HTMLElement>(`article[data-context="${id}"]`);
  assert.ok(card !== null, `the section draws no card for ${id}`);
  return card;
}

// factsOf is the text of each fact the card draws, in order.
function factsOf(card: HTMLElement): string[] {
  return [...card.querySelectorAll(".ctx-facts > span")].map((fact) => fact.textContent ?? "");
}

test("RoutesContexts: a context row has no account select and no chevron", async (t) => {
  await withSection(t, async ({ container }) => {
    const rows = [...container.querySelectorAll<HTMLElement>("article[data-context]")];
    assert.deepEqual(
      rows.map((row) => row.dataset.context),
      ["personal", "work"],
      "the section does not draw a row for each context",
    );
    for (const row of rows) {
      const id = row.dataset.context;
      assertNone(row.querySelector("select"), `the ${id} row draws a select`);
      assertNone(row.querySelector(".ctx-account"), `the ${id} row draws an account`);
      assertNone(row.querySelector(`path[d="${iconPath("chevronRight")}"]`), `the ${id} row draws a chevron`);
    }
  });
});

test("RoutesContexts: a card draws its id, a default tag on the default context only, its default seat, its model count, and its subagents' seats when set", async (t) => {
  await withSection(t, async ({ container }) => {
    const personal = cardOf(container, "personal");
    const work = cardOf(container, "work");
    assert.equal(personal.querySelector(".ctx-name")?.textContent, "personal");
    assert.deepEqual([...personal.querySelectorAll(".chip")].map((tag) => tag.textContent), ["default"]);
    assert.deepEqual(factsOf(personal), [
      "default seat anthropic",
      "models 2",
      "subagents anthropic, Explore anthropic-haiku",
    ]);
    assert.equal(work.querySelector(".ctx-name")?.textContent, "work");
    assertNone(work.querySelector(".chip"), "work draws a default tag");
    assert.deepEqual(factsOf(work), ["default seat work-bedrock", "models 0"]);
  });
});
