import assert from "node:assert/strict";
import { mkdtempSync, rmSync, statSync, readdirSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test } from "node:test";
import { createPreferenceStore } from "./state";

test("completed desktop preferences survive an immediate reopen in this profile only", t => {
  const root = mkdtempSync(join(tmpdir(), "vada-preferences-"));
  t.after(() => rmSync(root, {recursive:true, force:true}));
  const store = createPreferenceStore(root);
  const location = JSON.stringify(["vada.desktop.field","owner","pane"]);
  const camera = JSON.stringify(["vada.field.camera",location,"/work/project"]);
  const entries = [
    [location, '{"project":"p"}'],
    [camera, '{"x":-2.5,"y":300}'],
    ["vada.desktop.background", '{"source":"solid","opacity":0.2,"tint":"#abcdef"}'],
    ["vada.desktop.background.pane", "#abcdef"],
    ['vada.field.home.["owner","session"]', '{"dir":"/work","host":"h","repositoryId":""}'],
  ];
  for (const [key,value] of entries) {
    assert.equal(store.read(key), null);
    assert.equal(store.write(key,value), true);
    assert.equal(createPreferenceStore(root).read(key), value);
  }
  assert.equal(store.write(camera,'{"x":0,"y":0}'), true);
  assert.equal(createPreferenceStore(root).read(camera), '{"x":0,"y":0}');
  assert.equal(createPreferenceStore(join(root,"other")).read(location), null);
  const dir = join(root,"preferences");
  for (const name of ["", ...readdirSync(dir)]) assert.equal(statSync(join(dir,name)).mode & 0o077, 0);
  for (const key of ["../service", "vada.desktop.background.", '["vada.field.camera","x"]',
    '["vada.desktop.field","owner",42]', "vada.field.home.bad", "vada.device", null]) {
    assert.equal(store.write(key,"{}"), false);
    assert.equal(store.read(key), null);
  }
  assert.equal(store.write(camera, 1), false);
  assert.equal(store.write(camera, "x".repeat(100000)), false);
});
