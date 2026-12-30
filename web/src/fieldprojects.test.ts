import assert from "node:assert/strict";
import { test } from "node:test";
import { startedSession } from "./started";
import { checkout, fieldInventory } from "./fieldprojects";

const first = {host:"one", dir:"/repo/app", repositoryId:"a"};
const second = {host:"two", dir:"/other/app", repositoryId:"a"};
const empty = {...first, repositoryId:"b", dir:"/other/app"};
const row = { ...startedSession("session-1", 1), ...first, project:first.dir, label:"Test" };

test("repository groups checkouts but a starter uses the active host and exact directory", () => {
  const all = fieldInventory([first, second, empty], [row], new Map());
  const a = all.projects.get(checkout(first).id)!;
  assert.equal(all.projects.size, 2);
  assert.deepEqual(a.targets.map(x => [x.host, x.dir]), [["one","/repo/app"],["two","/other/app"]]);
  assert.notEqual(a.name, all.projects.get(checkout(empty).id)?.name);
  assert.equal(all.projects.get(checkout(empty).id)?.chats.length, 0);
  const after = fieldInventory([], [{ ...row, archived:true }], new Map());
  assert.deepEqual(after.projects.get(a.id)?.chats, []);
  assert.equal(after.sessions.size, 0);
});

test("a moved conversation keeps its Field and a reused pane cannot claim it", () => {
  const original = checkout({ ...first, repositoryId:"" });
  const homes = new Map([[row.id, original]]);
  const moved = { ...row, host:"two", repositoryId:"", project:"/tmp/session" };
  const after = fieldInventory([], [moved], homes);
  assert.equal(after.sessions.get(row.id)?.home.id, original.id);
  assert.equal(after.sessions.get(row.id)?.row.host, "two");
  const pane = { ...row, key:"pane:one:%2", kind:"pane" as const, id:"%2", archiveId:"" };
  const reused = fieldInventory([], [pane], homes);
  assert.equal(reused.sessions.size, 0);
  assert.match(reused.projects.get(checkout(first).id)!.chats[0].unavailable!, /live/i);
  assert.equal(fieldInventory([], [row, {...pane, archiveId:row.id}], homes).sessions.size, 0);
});

test("Director identity comes from the authorized row, ambiguous designs have no recipient", () => {
  const director = {...row, directorDesigns:["A", "B"], summary:"x".repeat(50000)};
  const other = {...row, id:"session-2", archiveId:"session-2", directorDesigns:["B"]};
  const all = fieldInventory([], [director,other], new Map());
  const entries = all.projects.get(checkout(first).id)!.chats;
  const a = entries.find(c => c.title === "A");
  assert.equal(a?.sessionId, row.id);
  assert.equal(a?.unavailable, undefined);
  assert.equal(all.sessions.get(row.id)?.row, director);
  const claimants = entries.filter(c => c.title === "B");
  assert.equal(claimants.length, 2);
  for (const claimant of claimants) {
    assert.equal(claimant.sessionId, undefined);
    assert.ok(claimant.unavailable);
  }
  assert.ok(entries.every(c => c.preview.length < 50000));
  assert.equal(fieldInventory([], [director], new Map()).projects.get(checkout(first).id)?.chats.length, 2);
});

test("a checkout reused by another project cannot execute for a saved home", () => {
  const reused = {...first,repositoryId:"b"};
  const inventory = fieldInventory([reused,second],[{...row,host:second.host,project:second.dir}],
    new Map([[row.id,checkout(first)]]));
  const original = inventory.projects.get(checkout(first).id)!;
  assert.deepEqual(original.targets,[checkout(second)]);
  assert.equal(original.chats[0].sessionId,row.id);
});
