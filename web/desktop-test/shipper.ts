// First client of the shared disposable journey. Use the same transport,
// projection, outbox and history as the Electron renderer. The fixture
// supplies only the RPC origin, not a web server or a desktop profile.
import assert from "node:assert/strict";
import { markSeen, observedPrompt, send } from "../src/actions";
import { createClients, createTransport } from "../src/client";
import { applyDelta, prependOlder, shownConversation, type Conversation } from "../src/conversation";
import { seqStorageKey } from "../src/outbox";
import { rowsFrom } from "../src/rows";

function assertHold(reply: string) {
  assert.match(reply, /Wait for demo/, "missing hold reason");
  assert.match(reply, /\blift\b/i, "missing next action");
}

async function run() {
  const phase = process.argv[2];
  assert.ok(phase === "early" || phase === "ask" || phase === "lift" || phase === "detach");
  const baseUrl = process.env.ORRERY_TEST_URL ?? "";
  assert.match(baseUrl, /^http:\/\/(127\.0\.0\.1|\[::1\]):[0-9]+\/?$/);
  const repository = process.env.ORRERY_TEST_REPOSITORY_ID;
  assert.ok(repository, "Set ORRERY_TEST_REPOSITORY_ID to the fixture repository ID");
  // Use the web suite's per-test hang budget across discovery, send and
  // watch, including a connected stream that never delivers an answer.
  const deadline = AbortSignal.timeout(120_000);
  const transport = createTransport({
    baseUrl, device:{id:"web", name:"Electron fixture"},
    fetch(input, init) {
      const headers = new Headers(init?.headers);
      headers.set("Tailscale-User-Login", "owner@example.invalid");
      const signal = init?.signal ? AbortSignal.any([deadline, init.signal]) : deadline;
      return fetch(input, {...init, signal, headers, redirect:"error"});
    },
  });
  // Separate processes model a reconnect between sends by this device.
  const storage = new Map([[seqStorageKey, phase === "early" ? "0" : phase === "ask" ? "1" : "2"]]);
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
  if (phase === "detach") {
    const id = process.env.ORRERY_TEST_EARLY_ID!;
    const barrier = process.env.ORRERY_TEST_DETACH!;
    assert.match(barrier, /^http:\/\/127\.0\.0\.1:[0-9]+$/);
    async function read(held: Conversation | null) {
      const after = held?.seq ?? 0n;
      const watch = new AbortController();
      try {
        const stream = clients.sessions.watchConversation({id, after, limit:held ? 1 : 30}, {signal:watch.signal});
        for await (const delta of stream) {
          assert.equal(delta.reset, true);
          assert.equal(delta.transcript, id);
          return applyDelta(held, delta);
        }
        assert.fail("missing watch snapshot");
      } finally { watch.abort(); }
    }
    const joined = await read(null);
    assert.ok(joined.seq > 0n);
    assert.equal(joined.state?.session?.repositoryId, repository);
    assert.equal(joined.items.length, 6);
    assert.match(joined.items[5].text, /Lifted hold/);
    assert.equal((await fetch(barrier, {method:"POST", redirect:"error", signal:deadline})).status, 204);
    const detached = await read(joined);
    assert.equal(detached.state?.session?.repositoryId, process.env.ORRERY_TEST_REMOTE);
    assert.equal(detached.items.length, 1);
    const older = await clients.sessions.older({id, before:detached.oldest});
    const shown = shownConversation(prependOlder(detached, older))!;
    assert.equal(shown.more, false);
    assert.deepEqual(shown.items, joined.items.slice(0, 2));
    assert.equal(shown.items[0].promptId, process.env.ORRERY_TEST_EARLY_PROMPT);
    console.log("Electron resumed", id, "after", joined.seq, "and paged only its original exchange");
    return;
  }
  const question = "Why is publication held?";
  const text = phase === "early" ? "Can I ship yet?" : phase === "ask" ? question : "lift that one";
  const promptId = crypto.randomUUID();
  const controller = new AbortController();
  let history: Conversation | null = null;
  let baseline = 0;
  try {
    const stream = clients.sessions.watchConversation({id:row.id}, {signal:controller.signal});
    for await (const delta of stream) {
      const first = !history;
      history = applyDelta(history, delta);
      const shown = shownConversation(history)!;
      const turns = shown.items.filter(item => item.kind === "prompt" || item.kind === "reply");
      if (first) {
        assert.equal(shown.state?.session?.id, row.id);
        if (phase === "early") {
          assert.equal(turns.length, 0);
          assert.match(row.roleStatus, /Unconfigured/);
        } else if (phase === "ask" && process.env.ORRERY_TEST_EARLY_PROMPT) {
          assert.equal(row.unseen, false, "Android marked the early reply seen");
          assert.ok(row.seen > 0);
          assert.equal(turns.length, 2);
          assert.equal(turns[0].promptId, process.env.ORRERY_TEST_EARLY_PROMPT);
          assert.match(turns[1].text, /no verified mapping/);
        }
        if (phase === "lift") {
          const [prior, answer] = turns.slice(-2);
          assert.equal(prior?.kind, "prompt");
          assert.equal(prior.text, question);
          assert.ok(prior.promptId, "missing original prompt ID on reconnect");
          assert.equal(answer?.kind, "reply");
          assertHold(answer.text);
          if (process.env.ORRERY_TEST_EARLY_ID) {
            assert.equal(row.unseen, true);
            await markSeen(clients, row);
            assert.equal((await discover()).unseen, false);
          }
        }
        baseline = turns.length;
        await send(clients, row, text, promptId, undefined, observedPrompt(row, shown));
        continue;
      }
      // This isolated journey has one writer. A different or missing ID
      // is a failure immediately, even if the watch would stay connected.
      const [prompt, reply] = turns.slice(baseline);
      if (!prompt) continue;
      assert.equal(prompt.kind, "prompt");
      assert.equal(prompt.promptId, promptId, "reply cannot be correlated to this send");
      assert.equal(prompt.text, text);
      if (!reply) continue;
      assert.equal(reply.kind, "reply");
      const refreshed = await discover();
      assert.equal(refreshed.id, row.id);
      assert.ok(refreshed.roleStatus);
      if (phase === "early") {
        assert.match(reply.text, /no verified mapping/);
      } else if (phase === "ask") {
        assertHold(reply.text);
        assert.match(refreshed.roleStatus, /Wait for demo/);
      } else {
        assert.match(reply.text, /Lifted hold list\/demo/);
        assert.doesNotMatch(refreshed.roleStatus, /Wait for demo/);
      }
      console.log(JSON.stringify({threadId:row.id, promptId, reply:reply.text, status:refreshed.roleStatus}));
      return;
    }
    assert.fail("Conversation stream ended before the reply");
  } catch (error) {
    if (deadline.aborted) throw new Error(phase + " timed out waiting for Shipper " + row.id, {cause:error});
    throw error;
  } finally { controller.abort(); }
}

run().catch(error => { console.error(error); process.exitCode = 1; });
