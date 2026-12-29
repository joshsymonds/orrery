import { test } from "node:test";
import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { mkdirSync, mkdtempSync, readFileSync, readdirSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { appId } from "../../../web/src/desktop/contracts.ts";
import { convert } from "./workspace.mjs";

test("preserves the profile, draft, opacity and revision, and refuses collisions", t => {
  const root = mkdtempSync(join(tmpdir(), "vada-profile-"));
  t.after(() => rmSync(root, {recursive:true, force:true}));
  const service = "https://example.invalid", profile = "default";
  const hash = value => createHash("sha256").update(JSON.stringify(value)).digest("hex");
  const key = hash({service, profile}), name = hash([service, profile]) + ".json";
  const old = "io.github.joshsymonds.Orrery";
  const dir = join(root, old, key, "workspaces");
  mkdirSync(dir, {recursive:true, mode:0o700});
  const pane = {id:"p", target:{kind:"inbox"}, availability:"ready", source:"desktop",
    opacity:0.67, draft:"Orrery draft", draftPromptId:"prompt", anchor:{entry:"e", offset:17}};
  const tab = {id:"t", copy:"c", label:null, accent:null, panes:[pane], selectedPane:"p", divider:0.5};
  const data = {version:1, appId:old, service, profile, revision:9,
    windows:[{id:"w", tabs:[tab], selected:"t", recent:[], pins:["t"]}]};
  const input = join(dir, name);
  writeFileSync(input, JSON.stringify({...data, profile:"mismatch"}), {mode:0o600});
  assert.throws(() => convert(root, service, profile, true), /Invalid workspace/);
  writeFileSync(input, JSON.stringify(data));
  assert.equal(convert(root, service, profile, false).windows, 1);
  assert.deepEqual(readdirSync(root), [old]);
  convert(root, service, profile, true);
  assert.deepEqual(JSON.parse(readFileSync(join(root, appId, key, "workspaces", name))), {...data, appId});
  assert.deepEqual(JSON.parse(readFileSync(input)), data);
  assert.throws(() => convert(root, service, profile, true), /occupied/);
});
