import assert from "node:assert/strict";
import { test } from "node:test";

import { createClient } from "@connectrpc/connect";

import { catalogStories } from "../../catalog/catalog";
import { storyModules } from "../../catalog/registry.gen";
import { storyName } from "../../catalog/story";
import { blueprintRecordOf } from "../../fixtures/magnum";
import { createFixtureTransport } from "../../fixtures/transport";
import { Blueprints } from "../../gen/orrery/v1/blueprints_pb";

// designs are the seven designs with blueprints. Each one's record is the fixtures' answer to Blueprints.Get for it.
const designs = ["accounts-round9", "hosts-push", "host-capacity", "cf-planet", "cf-flight", "cf-moons", "sc-link"];

// Frame is a frame or a scene the contract's requirements cite, and the story of the catalog that draws it.
interface Frame {
  cite: string;
  story: string;
}

// frames lists each scene and frame the requirements cite, each with the story that draws it. A frame an earlier story holds is
// drawn by that story. A scene, and a frame no earlier story holds, is drawn by the stories of designs.stories.tsx.
const frames: readonly Frame[] = [
  { cite: "R1 and R2 scene #mid", story: "scenes/accounts-round9-part-built" },
  { cite: "R1 and R2 scene #pour", story: "scenes/accounts-round9-batch-passes" },
  { cite: "R1 and R2 scene #done", story: "scenes/accounts-round9-all-landed" },
  { cite: "R1 and R2 scene #hmid", story: "scenes/hosts-push-before-engine-work" },
  { cite: "R1 and R2 scene #sealed", story: "scenes/sc-link-sealed" },
  { cite: "R1 and R2 scene #planet", story: "scenes/cf-planet-as-proposed" },
  { cite: "R1 and R2 scene #flight", story: "scenes/cf-flight-as-proposed" },
  { cite: "R1 and R2 scene #ato", story: "scenes/sc-link-as-proposed" },
  { cite: "R1 and R2 scene #backend", story: "scenes/host-capacity-as-proposed" },
  { cite: "R2 scene planet-mid", story: "scenes/cf-planet-part-built" },
  { cite: "R2 scene flight-mid", story: "scenes/cf-flight-part-built" },
  { cite: "R2 scene ato-mid", story: "scenes/sc-link-part-built" },
  { cite: "R2 scene backend-mid", story: "scenes/host-capacity-admission-being-built" },
  { cite: "R1 frame bp-web", story: "accounts-round9/accounts-goal" },
  { cite: "R1 frame bp-cli", story: "accounts-round9/log-goal" },
  { cite: "R1 frame bp-wont-phone", story: "regions/phone-nothing-captures" },
  { cite: "R2 frame bp-tui", story: "hosts-push/tree-goal" },
  { cite: "R2 frame bp-seq", story: "calls/hosts-calls-done" },
  { cite: "R2 frame bp-fault", story: "fault/hosts-quiet-done" },
  { cite: "R2 frame planet-mid", story: "world/planet-mid" },
  { cite: "R2 frame flight-drift", story: "measure/cf-flight-drift-goal" },
  { cite: "R2 frame ato-mid", story: "sc-link/paths-capture-3" },
  { cite: "R3 frame bp-done", story: "sheet/round-9-head-done" },
  { cite: "R3 frame ov-open", story: "design-sheets/round-9" },
  { cite: "R3 frame bp-phone", story: "pins/uncaptured" },
  { cite: "R3 and R7 frame bp-pour-done", story: "arriving/accounts-round9-head-pour" },
  { cite: "R4 frame check", story: "sheet-head/check" },
  { cite: "R4 frame picture", story: "sheet-head/picture" },
  { cite: "R4 frame picture-text", story: "sheet-head/picture-text" },
  { cite: "R4 frame bp-restyled", story: "sheet-head/bp-restyled" },
  { cite: "R4 frame bp-revised", story: "sheet-head/bp-revised" },
  { cite: "R4 frame flight-mid", story: "sheet-head/flight-mid" },
  { cite: "R5 frame planet-blocked", story: "cf-planet/lonely-goal" },
  { cite: "R5 frame planet-offered", story: "frames/cf-planet-offered" },
  { cite: "R6 frame bp-pin", story: "forming-sheets/bp-pin" },
  { cite: "R6 frame work-pin", story: "forming-sheets/work-pin" },
  { cite: "R6 frame bp-revise-mid", story: "forming-sheets/bp-revise-mid" },
  { cite: "R6 frame bp-revised", story: "forming-sheets/bp-revised" },
  { cite: "R7 frame bp-pour-mid", story: "arriving/accounts-round9-head-pour" },
  { cite: "R7 frame bp-land-mid", story: "arriving/accounts-round9-head-landing" },
  { cite: "R7 frame bp-land-done", story: "arriving/accounts-round9-head-landing" },
];

// moduleOf gives the registry module that holds each story, by the story's name.
const moduleOf = new Map<string, string>();
for (const [file, exports] of Object.entries(storyModules)) {
  for (const [exportName, stories] of Object.entries(exports)) {
    for (const state of Object.keys(stories as Record<string, unknown>)) {
      moduleOf.set(storyName(exportName, state), file);
    }
  }
}

// catalog holds the name of each story the catalog lists, the list the catalog's StoryRenders test renders and settles one by one.
// catalogStories throws when the registry is malformed.
const catalog = new Map(catalogStories(storyModules).map((entry) => [entry.name, entry.story] as const));

// underMagnum says whether the catalog holds the story under name in a module under web/src/magnum.
function underMagnum(name: string): boolean {
  return moduleOf.get(name)?.startsWith("magnum/") === true;
}

// sheetNamesOf gives the story names of every sheet of a design: each sheet at its start, at each capture of the design's series, and
// at its goal, as designs.stories.tsx names them.
function sheetNamesOf(design: string): string[] {
  const record = blueprintRecordOf(design);
  const states = ["start", ...record.captures.map((capture) => `capture-${capture.ordinal}`), "goal"];
  return record.sheets.flatMap((sheet) => states.map((state) => `${design}/${sheet.id}-${state}`));
}

test("MagnumSheetStories: the registry holds under web/src/magnum, among the stories the catalog's StoryRenders test renders and settles, a story for each sheet of the seven designs at its start, at each capture of its series and at its goal", () => {
  const missing = designs.flatMap(sheetNamesOf).filter((name) => !catalog.has(name) || !underMagnum(name));
  assert.deepEqual(missing, []);
});

test("MagnumSheetStories: the registry holds under web/src/magnum, among the stories the catalog's StoryRenders test renders and settles, a story for each scene and frame the requirements cite", () => {
  const missing = frames
    .filter(({ story }) => !catalog.has(story) || !underMagnum(story))
    .map(({ cite, story }) => `${cite}: ${story}`);
  assert.deepEqual(missing, []);
});

test("MagnumSheetStories: each design's record is the one the fixture transport answers Blueprints.Get with, the record its stories draw", async () => {
  const blueprints = createClient(Blueprints, createFixtureTransport().transport);
  for (const design of designs) {
    const answer = await blueprints.get({ design });
    assert.deepEqual(answer.record, blueprintRecordOf(design), `${design}: the fixture transport answers another record`);
  }
});
