import assert from "node:assert/strict";
import { mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test } from "node:test";
import { createPreferenceStore } from "../../../desktop/state";
import { readPreference, writePreference } from "./preferences";
import { readCamera, saveCamera } from "../field/places";
import { installTestDom, removeTestDom } from "../testdom";
import { defaultBackground, paneTint, saveBackground, saveTint } from "./appearance";

test("immediate restart retains the last camera, default background and pane tint", t => {
  const dom = installTestDom();
  t.after(() => removeTestDom(dom));
  const root = mkdtempSync(join(tmpdir(), "vada-renderer-"));
  t.after(() => rmSync(root, {recursive:true, force:true}));
  function connect() {
    const store = createPreferenceStore(root);
    Object.assign(window, {vadaDesktop:{readPreference:store.read, writePreference:store.write}});
  }
  connect();
  const location = JSON.stringify(["vada.desktop.field","owner","pane"]);
  const selected = JSON.stringify({project:"project"});
  assert.ok(writePreference(location, selected));
  window.localStorage.setItem("vada.desktop.background.pane","#123456");
  assert.equal(paneTint("pane"), "#123456");
  const camera = {x:4.5,y:-29};
  const background = {source:"solid",opacity:0.4} as const;
  saveCamera(location,"project",camera);
  assert.ok(saveBackground(background,"#abcdef"));
  assert.ok(saveTint("pane","#fedcba"));
  window.localStorage.clear();
  connect();
  assert.equal(readPreference(location), selected);
  assert.deepEqual(readCamera(location,"project"),camera);
  assert.deepEqual(defaultBackground(),{...background,tint:"#abcdef"});
  assert.equal(paneTint("pane"),"#fedcba");
  assert.ok(saveTint("pane",""));
  window.localStorage.setItem("vada.desktop.background.pane","#fedcba");
  assert.equal(paneTint("pane"),"");
});

test("older hosts flush local edits and failed host writes never claim success", t => {
  const dom = installTestDom();
  t.after(() => removeTestDom(dom));
  let flushed = false;
  Object.assign(window, {vadaDesktop:{flushStorage() { flushed = true; }}});
  assert.ok(saveTint("pane","#abcdef"));
  assert.ok(flushed);
  Object.assign(window, {vadaDesktop:{writePreference: () => false}});
  assert.equal(saveTint("pane","#ffffff"), false);
  assert.equal(paneTint("pane"), "#abcdef");
});
