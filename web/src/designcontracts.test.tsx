import assert from "node:assert/strict";
import { test, type TestContext } from "node:test";

import { create } from "@bufbuild/protobuf";
import { render } from "preact";
import { act } from "preact/test-utils";

import type { createClients } from "./client";
import { readContractGets, useContractGets } from "./designcontracts";
import { ContractsGetResponseSchema, type ContractsGetResponse } from "./gen/orrery/v1/contracts_pb";
import { installTestDom, removeTestDom, teardownOnce } from "./testdom";
import { turn, until } from "./testwait";

type Clients = ReturnType<typeof createClients>;

// fakeClients answer Contracts.Get from answer, and record each id asked for.
function fakeClients(answer: (id: string) => Promise<ContractsGetResponse>): { clients: Clients; asked: string[] } {
  const asked: string[] = [];
  const clients = {
    contracts: {
      get: ({ id }: { id: string }) => {
        asked.push(id);
        return answer(id);
      },
    },
  } as unknown as Clients;
  return { clients, asked };
}

// answerOf is a Contracts.Get answer for the contract id.
function answerOf(id: string): ContractsGetResponse {
  return create(ContractsGetResponseSchema, { contract: { id, version: 1n } });
}

test("DesignContracts: each contract is read, and one whose read fails is left out", async () => {
  const { clients, asked } = fakeClients((id) => (id === "tide/bad" ? Promise.reject(new Error("unavailable")) : Promise.resolve(answerOf(id))));
  const gets = await readContractGets(clients, ["tide/alpha", "tide/bad", "tide/beta"]);
  assert.deepEqual(asked, ["tide/alpha", "tide/bad", "tide/beta"]);
  assert.deepEqual([...gets.keys()], ["tide/alpha", "tide/beta"], "a failed read is kept, or a read is lost");
});

// Probe draws the hook's answers as the ids it holds, so a check reads them from the DOM.
function Probe(props: { clients: Clients; ids: string[]; changed: string }) {
  const gets = useContractGets(props.clients, props.ids, props.changed);
  return <p>{[...gets.keys()].join(",")}</p>;
}

// withProbe mounts the probe, runs check with a redraw, and unmounts it.
async function withProbe(
  t: TestContext,
  clients: Clients,
  check: (container: HTMLElement, draw: (ids: string[], changed: string) => Promise<void>) => Promise<void>,
): Promise<void> {
  const window = installTestDom();
  const container = document.createElement("div");
  document.body.append(container);
  const teardown = teardownOnce(t.signal, async () => {
    await act(() => {
      render(null, container);
    });
    container.remove();
    await removeTestDom(window);
  });
  const draw = (ids: string[], changed: string) =>
    act(() => {
      render(<Probe clients={clients} ids={ids} changed={changed} />, container);
    });
  try {
    await check(container, draw);
  } finally {
    await teardown();
  }
}

test("DesignContracts: the hook reads the held design's contracts, again when what they hang on changes, and holds none for none", (t) => {
  const { clients, asked } = fakeClients((id) => Promise.resolve(answerOf(id)));
  return withProbe(t, clients, async (container, draw) => {
    const settle = (check: () => boolean, what: string) => until(t.signal, check, what, { step: () => act(turn) });
    await draw(["tide/alpha", "tide/beta"], "v1");
    await settle(() => container.textContent === "tide/alpha,tide/beta", "the contracts are read");
    assert.equal(asked.length, 2);
    await draw(["tide/alpha", "tide/beta"], "v1");
    await act(turn);
    assert.equal(asked.length, 2, "a redraw with nothing changed reads again");
    await draw(["tide/alpha", "tide/beta"], "v2");
    await settle(() => asked.length === 4, "a change does not read again");
    await draw([], "v2");
    await settle(() => container.textContent === "", "a design with no contracts holds answers");
  });
});
