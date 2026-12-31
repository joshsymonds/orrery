import assert from "node:assert/strict";
import { test } from "node:test";
import { h, render } from "preact";
import { useContext } from "preact/hooks";
import { App } from "../app";
import { createClients, createTransport } from "../client";
import { renderWorkspace } from "./workspace";
import { installTestDom, removeTestDom } from "../testdom";

import { appId, durableSession, rowTarget, validCommand, validEvent, validWorkspace, type Workspace } from "./contracts";
import { DesktopContext } from "./context";

const profile = { service: "https://service.test", profile: "test" };
const envelope = { version: 1, appId, ...profile, window: "w", request: "r" };
const sender = { ...profile, window: "w", topLevel: true, authorized: true, origin: profile.service };
const live = rowTarget({ kind: "pane", id: "%2", host: "one", archiveId: "session-a" });
const saved = rowTarget({ kind: "session", id: "session-a", host: "", archiveId: "session-a" });
const state: Workspace = {
  // Pin the saved workspace identity independently of the renderer constant.
  ...profile, version: 1, appId: "io.github.joshsymonds.Vada", revision: 3,
  windows: [{
    id: "w", selected: "t", pins: ["t"], recent: [],
    tabs: [{
      id: "t", copy: "c", label: "Notes", accent: "#112233", selectedPane: "right", divider: 0.4,
      panes: [
        { id: "left", target: live, availability: "ready", source: "desktop", opacity: 0.3,
          draft: "one", anchor: { entry: "m", offset: -5 } },
        { id: "right", target: saved, availability: "missing", source: "solid", opacity: 1,
          draft: "two", anchor: null },
      ],
    }],
  }],
};

test("DesktopContract identity round trip", () => {
  assert.deepEqual(live, { kind: "pane", pane: "%2", host: "one", session: "session-a" });
  assert.deepEqual(saved, { kind: "session", session: "session-a" });
  assert.equal(durableSession(live), "session-a");
  assert.equal(durableSession(saved), "session-a");
  assert.equal(durableSession(rowTarget({ kind: "pane", id: "%2", host: "two", archiveId: "" })), null);
  const restored: unknown = JSON.parse(JSON.stringify(state));
  assert.ok(validWorkspace(restored, profile));
  assert.deepEqual(restored, state);
  const [left, right] = restored.windows[0].tabs[0].panes;
  left.opacity = 0.7;
  left.draft = "";
  assert.equal(right.opacity, 1);
  assert.equal(right.draft, "two");
  assert.ok(validEvent({ ...envelope, kind: "snapshot", state: restored }, sender));
});

test("DesktopContract invalid boundary", () => {
  const update = { ...envelope, kind: "update", revision: 3, next: state.windows[0] };
  assert.ok(validCommand(update, sender));
  for (const patch of [{ version: 2 }, { appId: "other" }, { window: "other" }, { profile: "other" }, { service: "other" },
    { revision: -1 }, { kind: "exec" }, { extra: true }, { next: { ...update.next, selected: "lost" } }]) {
    assert.equal(validCommand({ ...update, ...patch }, sender), false);
  }
  for (const patch of [{ authorized: false }, { topLevel: false }, { origin: "https://untrusted.test" }]) {
    assert.equal(validCommand(update, { ...sender, ...patch }), false);
  }
  assert.equal(validWorkspace({ ...state, version: 0 }, profile), false);
  assert.equal(validWorkspace({ ...state, appId: "other" }, profile), false);
  assert.equal(validEvent({ ...envelope, appId: "other", kind: "snapshot", state }, sender), false);
  const invalid = structuredClone(state);
  invalid.windows[0].tabs[0].panes[1].opacity = 2;
  assert.equal(validEvent({ ...envelope, kind: "snapshot", state: invalid }, sender), false);
});

test("DesktopContract browser defaults", t => {
  const win = installTestDom();
  t.after(() => removeTestDom(win));
  const root = document.createElement("div");
  function Probe() {
    assert.equal(useContext(DesktopContext), null);
    return "browser";
  }
  render(h(Probe, {}), root);
  assert.equal(root.textContent, "browser");
  render(null, root);
  const app = { rows: [], now: 0, clients: createClients(createTransport({ baseUrl: profile.service })) };
  const page = renderWorkspace(app);
  assert.equal(page.type, App);
  assert.deepEqual(page.props, app);
});

test("pending retry identity is optional, closed and independent of the observed prompt", () => {
  const next = structuredClone(state);
  const [left,right] = next.windows[0].tabs[0].panes;
  left.draftPendingId = "retry";
  right.draftPromptId = "";
  right.draftPendingId = "another";
  assert.ok(validWorkspace(next,profile));
  left.draftPendingId = "";
  assert.ok(!validWorkspace(next,profile));
  Object.assign(left,{draftPendingId:"id",extra:true});
  assert.ok(!validWorkspace(next,profile));
});
