import assert from "node:assert/strict";
import { test, type TestContext } from "node:test";

import { createClient, createRouterTransport } from "@connectrpc/connect";
import { h, render } from "preact";
import { act } from "preact/test-utils";

import { schedulesServe } from "./fixtures/schedules";
import { Schedules } from "./gen/orrery/v1/schedules_pb";
import { type ScheduleClient, useSchedules } from "./schedules";
import { installTestDom, removeTestDom, teardownOnce } from "./testdom";
import { until } from "./testwait";

// Probe reads every project's schedules through the hook, as the page does.
function Probe({ client }: { client: ScheduleClient }) {
  useSchedules(client, 0, true);
  return h("span", null);
}

// The page's list of every project asks the server to trim the ended schedules, and names no project. Without that
// request the server would send every ended schedule, which the page does not need.
test("the page's list of every project asks for trimmed ended schedules", async (t: TestContext) => {
  const fake = schedulesServe();
  const client = createClient(Schedules, createRouterTransport((router) => fake.register(router)));
  const window = installTestDom();
  const root = document.createElement("div");
  document.body.append(root);
  const teardown = teardownOnce(t.signal, async () => {
    act(() => render(null, root));
    await removeTestDom(window);
  });
  try {
    await act(() => render(h(Probe, { client }), root));
    await until(t.signal, () => fake.calls.length > 0, "the page to list the schedules");
    const [first] = fake.calls;
    assert.equal(first.method, "list");
    const request = first.request as { project?: unknown; trimEnded?: boolean };
    assert.equal(request.project, undefined, "the page lists every project, so it names none");
    assert.equal(request.trimEnded, true, "the page's list asks the server to trim the ended schedules");
  } finally {
    await teardown();
  }
});
