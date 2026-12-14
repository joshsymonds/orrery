import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { readdirSync, readFileSync } from "node:fs";
import { test } from "node:test";
import { h, render } from "preact";
import { useContext } from "preact/hooks";
import { App } from "../app";
import { createClients, createTransport } from "../client";
import { renderWorkspace } from "./workspace";
import { installTestDom, removeTestDom } from "../testdom";

import { appId, durableSession, rowTarget, validCommand, validEvent, validWorkspace, type Workspace } from "./contracts";
import { DesktopContext } from "./context";
import { sources } from "./panes";

const profile = { service: "https://service.test", profile: "test" };
const envelope = { version: 1, appId, ...profile, window: "w", request: "r" };
const sender = { ...profile, window: "w", topLevel: true, authorized: true, origin: profile.service };
const live = rowTarget({ kind: "pane", id: "%2", host: "one", archiveId: "session-a" });
const saved = rowTarget({ kind: "session", id: "session-a", host: "", archiveId: "session-a" });
const state: Workspace = {
  ...profile, version: 1, appId, revision: 3,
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
  for (const patch of [{ version: 2 }, { window: "other" }, { profile: "other" }, { service: "other" },
    { revision: -1 }, { kind: "exec" }, { extra: true }, { next: { ...update.next, selected: "lost" } }]) {
    assert.equal(validCommand({ ...update, ...patch }, sender), false);
  }
  for (const patch of [{ authorized: false }, { topLevel: false }, { origin: "https://untrusted.test" }]) {
    assert.equal(validCommand(update, { ...sender, ...patch }), false);
  }
  assert.equal(validWorkspace({ ...state, version: 0 }, profile), false);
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
  assert.deepEqual(sources(undefined, true), ["solid"]);
  const app = { rows: [], now: 0, clients: createClients(createTransport({ baseUrl: profile.service })) };
  const page = renderWorkspace(app);
  assert.equal(page.type, App);
  assert.deepEqual(page.props, app);
  const unexpected = (): never => { throw new Error("source enumeration called the host"); };
  const bridge = { scope: sender, invoke: unexpected, subscribe: unexpected };
  assert.deepEqual(sources({ bridge }, true), ["solid", "desktop"]);
});

test("DesktopContract approved source digests", () => {
  const directory = "web/visual/wireframe/desktop";
  const approved = {
    "README.md": "9c4e8b5d4359adee8e9c48862c0cffe8bde4b0e7016ba405d1501854df0b9526",
    "appearance.js": "486820fb418fbab593d0d819785ef7dfaa3ce90b1d1be0965ea28a68f46a5e32",
    "desktop.css": "c6583ddd90e889509472e3703997ba9bfd5c84d48bada13e45ee7d63dfbbb6be",
    "desktop.js": "a8c00e1abb9519d47a486aaa75ddf323e48f46af97bf291dbfd8f1e483f1640f",
    "examples.js": "7632a417ed29420a41a44fa85939a4551790154ecaa24e2b4a93b0ea79f12661",
    "index.html": "2445fb83783b9184f9699d38115aa86af3263adcc1f7d4eb348d65a999d54e22",
    "review.html": "ec2c29a854d2030c7ee3900a5bc8f00310493310a1e7b3fc421db55bccefeb70",
    "review.js": "9cbcb3a23cb74901f1235747e66c518d7ea46539fe90a27253125e36135aec31",
  };
  assert.deepEqual(readdirSync(directory).sort(), Object.keys(approved).sort());
  for (const [name, digest] of Object.entries(approved)) {
    assert.equal(createHash("sha256").update(readFileSync(directory + "/" + name)).digest("hex"), digest, name);
  }
});
