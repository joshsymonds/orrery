import assert from "node:assert/strict";
import { test } from "node:test";

import { createClients, createTransport } from "./client";

test("Panes.List identifies the web client and reads the linked Vada session", async () => {
  const seen: { url?: string; header?: string | null } = {};
  const fakeFetch = async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
    const request = new Request(input, init);
    seen.url = request.url;
    seen.header = request.headers.get("X-Vada-Client");
    const body = JSON.stringify({ panes: [{ id: "%1", vada_id: "session-1" }] });
    return new Response(body, { headers: { "content-type": "application/json" } });
  };

  const transport = createTransport({ baseUrl: "https://vada.test", fetch: fakeFetch });
  const { panes } = createClients(transport);
  const reply = await panes.list({});

  assert.equal(seen.url, "https://vada.test/vada.v1.Panes/List");
  assert.equal(seen.header, "vada web");
  assert.equal(reply.panes[0].vadaId, "session-1");
});
