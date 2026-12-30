import assert from "node:assert/strict";
import { test } from "node:test";
import { create } from "@bufbuild/protobuf";
import { createRouterTransport } from "@connectrpc/connect";
import { render } from "preact";
import { act } from "preact/test-utils";

import { createClients } from "../client";
import { HeadlessSessionSchema, Host } from "../gen/vada/v1/vada_pb";
import { installTestDom, removeTestDom } from "../testdom";
import { turn, until } from "../testwait";
import { directorDesigns, resolveProject, useConversationModels } from "./index";

test("only the listed ordinary session supplies Director bindings", () => {
  const session = create(HeadlessSessionSchema, { id: "a", label: "Director", directorDesignIds: ["first", "second"] });
  assert.deepEqual(directorDesigns(session), ["first", "second"]);
  assert.deepEqual(directorDesigns(create(HeadlessSessionSchema, { id: "b", label: session.label })), []);
  session.serviceRole = "shipper";
  assert.deepEqual(directorDesigns(session), []);
});

test("directory validation keeps machine and canonical path and fails closed on missing identity", async () => {
  const clients = createClients(createRouterTransport(router => router.service(Host, {
    resolveProject: ({host, dir}) => {
      assert.equal(host, "second");
      return { dir: "/real", repositoryId: dir === "/link" ? "opaque" : "" };
    },
  })));
  assert.deepEqual(await resolveProject(clients, "second", "/link"), {dir: "/real", repositoryId: "opaque"});
  await assert.rejects(resolveProject(clients, "second", "/unknown"));
});

test("superseding a directory lookup cancels the RPC and rejects a late identity", async () => {
  const cancel = new AbortController();
  let aborted = false;
  const clients = createClients(createRouterTransport(router => router.service(Host, {
    resolveProject: (_, context) => {
      cancel.abort();
      aborted = context.signal.aborted;
      return { dir: "/old", repositoryId: "old" };
    },
  })));
  await assert.rejects(resolveProject(clients, "first", "/old", cancel.signal));
  assert.equal(aborted, true);
});

test("a slow host cannot overwrite a partial catalog, failed host or offline choice", async t => {
  const window = installTestDom();
  const container = document.createElement("div");
  t.after(async () => {
    await act(() => render(null, container));
    await removeTestDom(window);
  });
  const calls: string[] = [];
  let release!: () => void;
  const slow = new Promise<void>(resolve => { release = resolve; });
  const clients = createClients(createRouterTransport(router => router.service(Host, {
    conversationModels: async ({host}) => {
      calls.push(host);
      if (host === "first") await slow;
      if (host === "lost") throw new Error("unavailable");
      return {groups: [
        {harness: "codex", models: [{id: "gpt-6-sol+daybreak", preset: true}]},
        {harness: "muse", unavailable: true},
        {harness: "antigravity", models: [{id: host}]},
      ]};
    },
  })));
  let state!: ReturnType<typeof useConversationModels>;
  function Probe({host}: {host: string}) {
    state = useConversationModels(clients, host);
    return null;
  }
  const choose = async (host: string) => act(() => render(<Probe host={host} />, container));
  await choose("first");
  await until(t.signal, () => calls.length === 1, "first host request");
  assert.ok(state.loading);
  await choose("second");
  await until(t.signal, () => !state.loading, "second host response", {step: () => act(turn)});
  await act(async () => { release(); await turn(); });
  assert.equal(state.host, "second");
  assert.equal(state.failed, false);
  assert.equal(state.groups[0].models[0].preset, true);
  assert.equal(state.groups[1].unavailable, true);
  assert.equal(state.groups[2].models[0].id, "second");
  await choose("lost");
  await until(t.signal, () => state.failed, "failed host", {step: () => act(turn)});
  assert.deepEqual(state.groups, []);
  await choose("");
  assert.deepEqual(state, {host: "", loading: false, failed: false, groups: []});
  assert.deepEqual(calls, ["first", "second", "lost"]);
});
