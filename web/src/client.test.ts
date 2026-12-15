import assert from "node:assert/strict";
import { test } from "node:test";

import { Code, ConnectError } from "@connectrpc/connect";

import { createClients, createTransport } from "./client";

test("Panes.List goes to the base URL with the orrery client header", async () => {
  const seen: { url?: string; header?: string | null } = {};
  const fakeFetch = async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
    const request = new Request(input, init);
    seen.url = request.url;
    seen.header = request.headers.get("X-Orrery-Client");
    return new Response("{}", { headers: { "content-type": "application/json" } });
  };

  const transport = createTransport({ baseUrl: "https://orrery.test", fetch: fakeFetch });
  const { panes } = createClients(transport);
  await panes.list({});

  assert.equal(seen.url, "https://orrery.test/orrery.v1.Panes/List");
  assert.ok(seen.header?.trim(), `X-Orrery-Client header was ${JSON.stringify(seen.header)}`);
});

test("Epics.List and Steps.Nudge go to the base URL with the orrery client header", async () => {
  const seen: { url?: string; header?: string | null }[] = [];
  const fakeFetch = async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
    const request = new Request(input, init);
    seen.push({ url: request.url, header: request.headers.get("X-Orrery-Client") });
    return new Response("{}", { headers: { "content-type": "application/json" } });
  };

  const transport = createTransport({ baseUrl: "https://orrery.test", fetch: fakeFetch });
  const { epics, steps } = createClients(transport);
  await epics.list({});
  await steps.nudge({ id: "step-1", text: "keep going" });

  assert.equal(seen.length, 2);
  assert.equal(seen[0].url, "https://orrery.test/orrery.v1.Epics/List");
  assert.equal(seen[1].url, "https://orrery.test/orrery.v1.Steps/Nudge");
  for (const call of seen) {
    assert.ok(call.header?.trim(), `X-Orrery-Client header on ${call.url} was ${JSON.stringify(call.header)}`);
  }
});

test("Proofs.Get sends scoped pages and the client header", async () => {
  const requests: Request[] = [];
  const transport = createTransport({
    baseUrl: "https://orrery.test",
    device: { id: "reader", name: "browser" },
    fetch: async (input, init) => {
      requests.push(new Request(input, init));
      return requests.length === 1
        ? Response.json({ version: 1, snapshot: "s", continuation: "next", records: [{ id: "obs" }] })
        : Response.json({ code: "permission_denied", message: "private" }, { status: 403 });
    },
  });
  const { proofs } = createClients(transport);
  const scope = {
    version: 1,
    root: { case: "contract", value: { contract: "a", version: 3n, plan: 4n } },
    requirement: "R1", snapshot: "s", pageSize: 2,
  } as const;
  const page = await proofs.get({ ...scope, continuation: "cursor" });
  assert.equal(page.snapshot, "s");
  assert.equal(page.continuation, "next");
  assert.equal(page.records[0].id, "obs");
  await assert.rejects(proofs.get({ ...scope, selector: { case: "recordId", value: page.records[0].id } }),
    (err) => err instanceof ConnectError && err.code === Code.PermissionDenied && err.rawMessage === "private");
  assert.equal(requests.length, 2);
  for (const [index, request] of requests.entries()) {
    assert.equal(request.url, "https://orrery.test/orrery.v1.Proofs/Get");
    assert.equal(request.headers.get("X-Orrery-Client"), "orrery web");
    assert.equal(request.headers.get("X-Orrery-Device"), "reader");
    assert.deepEqual(await request.json(), {
      version: 1, contract: { contract: "a", version: "3", plan: "4" }, requirement: "R1", snapshot: "s", pageSize: 2,
      ...(index === 0 ? { continuation: "cursor" } : { recordId: "obs" }),
    });
  }
});
