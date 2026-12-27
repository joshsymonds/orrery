// First client of the shared disposable journey. Use the same transport,
// projection, outbox and history as the Electron renderer. The fixture
// supplies only the RPC origin, not a web server or a desktop profile.
import assert from "node:assert/strict";
import { send } from "../src/actions";
import { createClients, createTransport } from "../src/client";
import { applyDelta, shownItems, type Conversation } from "../src/conversation";
import { seqStorageKey } from "../src/outbox";
import { rowsFrom } from "../src/rows";

async function run() {
  const phase = process.argv[2];
  assert.ok(phase === "ask" || phase === "lift");
  const baseUrl = process.env.ORRERY_TEST_URL ?? "";
  assert.match(baseUrl, /^http:\/\/(127\.0\.0\.1|\[::1\]):[0-9]+\/?$/);
  const repository = process.env.ORRERY_TEST_REPOSITORY_ID;
  assert.ok(repository, "Set ORRERY_TEST_REPOSITORY_ID to the fixture repository ID");
  const transport = createTransport({
    baseUrl, device:{id:"web", name:"Electron fixture"},
    fetch(input, init) {
      const headers = new Headers(init?.headers);
      headers.set("Tailscale-User-Login", "owner@example.invalid");
      return fetch(input, {...init, headers, redirect:"error"});
    },
  });
  // Separate processes model a reconnect between the two sends by this device.
  const storage = new Map([[seqStorageKey, phase === "ask" ? "0" : "1"]]);
  const clients = createClients(transport, {storage:{
    getItem:key => storage.get(key) ?? null,
    setItem:(key,value) => storage.set(key,value),
  }});
  async function discover() {
    const {sessions} = await clients.sessions.listHeadless({});
    const rows = rowsFrom([], [], sessions).filter(row =>
      row.serviceRole === "shipper" && row.repositoryId === repository);
    assert.equal(rows.length, 1, "Expected one Shipper for this repository");
    return rows[0];
  }

  const row = await discover();
  const question = "Why is publication held?";
  const text = phase === "ask" ? question : "lift that one";
  const promptId = crypto.randomUUID();
  const controller = new AbortController();
  let history: Conversation | null = null;
  try {
    const stream = clients.sessions.watchConversation({id:row.id}, {signal:controller.signal})[Symbol.asyncIterator]();
    for (;;) {
      const next = await stream.next();
      if (next.done) assert.fail("Conversation stream ended before the reply");
      const first = !history;
      history = applyDelta(history, next.value);
      const items = shownItems(history);
      if (first) {
        if (phase === "lift") {
          const prior = items.findLastIndex(item => item.kind === "prompt" && item.text === question);
          assert.ok(prior >= 0 && items.slice(prior+1).some(item => item.kind === "reply"),
            "Reconnected Shipper has no answer to the hold question");
        }
        await send(clients, row, text, promptId);
        continue;
      }
      const prompt = items.findIndex(item => item.kind === "prompt" && item.promptId === promptId);
      if (prompt < 0) continue;
      const reply = items.slice(prompt+1).find(item => item.kind === "reply");
      if (!reply) continue;
      const refreshed = await discover();
      assert.equal(refreshed.id, row.id);
      console.log(JSON.stringify({threadId:row.id, promptId, reply:reply.text, status:refreshed.roleStatus}));
      return;
    }
  } finally { controller.abort(); }
}

run().catch(error => { console.error(error); process.exitCode = 1; });
