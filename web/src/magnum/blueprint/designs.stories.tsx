// The stories of the seven designs with blueprints, each drawn from its record in the fixtures through the fixture transport. Each
// design's export holds every sheet of it at the start, at each capture of its record's series and at its goal, named for the
// design, the sheet and the moment: accounts-round9/head-capture-7 is round 9's head at its seventh capture. Scenes holds the
// design's sheets together at a moment the contract cites, and Frames the one frame no earlier story holds.

import { createClient } from "@connectrpc/connect";

import type { Stories, Story } from "../../catalog/story";
import { blueprintRecordOf } from "../../fixtures/magnum";
import { createFixtureTransport } from "../../fixtures/transport";
import type { BlueprintRecord, Sheet as SheetRecord } from "../../gen/orrery/v1/blueprint_pb";
import { Blueprints } from "../../gen/orrery/v1/blueprints_pb";
import type { Moment, SheetView } from "./model";
import { Sheet } from "./sheet";
import { DesignSheets } from "./sheets";

const blueprints = createClient(Blueprints, createFixtureTransport().transport);

// roomWidth is the room a sheet is drawn in: under 80% of a page's width, so Full size shows.
const roomWidth = 640;

// Place is where a moment stands along a design's series: the start, the goal, or the capture with the ordinal.
type Place = "start" | "goal" | number;

// lastOrdinal is the ordinal of the design's last capture, which is the last the work reaches before the goal.
function lastOrdinal(record: BlueprintRecord): number {
  return Math.max(0, ...record.captures.map((capture) => capture.ordinal));
}

// momentAt is a sheet's moment at a place in its design's series: the sheet's latest revision, the column the place names, and the
// ordinal of the last capture the work has reached there.
function momentAt(record: BlueprintRecord, sheet: SheetRecord, place: Place): Moment {
  const latest = sheet.revisions.at(-1);
  if (latest === undefined) {
    throw new Error(`${record.design} sheet ${sheet.id} has no revision to draw`);
  }
  const revision = latest.number;
  if (place === "start") {
    return { revision, column: { kind: "start" }, reached: 0 };
  }
  if (place === "goal") {
    return { revision, column: { kind: "goal" }, reached: lastOrdinal(record) };
  }
  return { revision, column: { kind: "capture", ordinal: place }, reached: place };
}

// sheetOf is the sheet of a record that has the id. It throws for an id the record does not hold, so a story names a sheet the
// fixtures hold.
function sheetOf(record: BlueprintRecord, id: string): SheetRecord {
  const sheet = record.sheets.find((listed) => listed.id === id);
  if (sheet === undefined) {
    throw new Error(`${record.design} has no sheet ${id} in the fixtures`);
  }
  return sheet;
}

// viewOf is the view of a sheet drawn in the room, with no pin picked and no part opened.
function viewOf(proposal: boolean): SheetView {
  return { proposal, pickedPin: null, openedPart: null, roomWidth };
}

// sheetStory draws one sheet of a design at a place in its series, from the design's record in the fixtures.
function sheetStory(design: string, sheetId: string, place: Place): Story {
  return () => {
    const record = blueprintRecordOf(design);
    const sheet = sheetOf(record, sheetId);
    return (
      <Sheet
        record={record}
        sheet={sheet}
        moment={momentAt(record, sheet, place)}
        view={viewOf(false)}
        blueprints={blueprints}
      />
    );
  };
}

// sceneStory draws every sheet of a design at a place in its series, one under another, as the design's sheets stand at that
// moment. A proposal is drawn as proposed, with its revisions to step through.
function sceneStory(design: string, place: Place, proposal = false): Story {
  return () => {
    const record = blueprintRecordOf(design);
    return (
      <div class="design-scene" data-design={design}>
        {record.sheets.map((sheet) => (
          <Sheet
            key={sheet.id}
            record={record}
            sheet={sheet}
            moment={momentAt(record, sheet, place)}
            view={viewOf(proposal)}
            blueprints={blueprints}
          />
        ))}
      </div>
    );
  };
}

// stateOf names a place's state in a sheet's story name: start, goal, or capture-ordinal.
function stateOf(place: Place): string {
  if (place === "start" || place === "goal") {
    return place;
  }
  return `capture-${place}`;
}

// sheetStories gives a design's sheet stories: each sheet at its start, at each capture of its record's series, and at its goal.
function sheetStories(design: string): Stories {
  const record = blueprintRecordOf(design);
  const places: Place[] = [
    "start",
    ...[...record.captures].sort((a, b) => a.ordinal - b.ordinal).map((capture) => capture.ordinal),
    "goal",
  ];
  const stories: Record<string, Story> = {};
  for (const sheet of record.sheets) {
    for (const place of places) {
      stories[`${sheet.id}-${stateOf(place)}`] = sheetStory(design, sheet.id, place);
    }
  }
  return stories;
}

// The design's sheet stories, one export a design, so each design's sheets are named for it.
export const AccountsRound9: Stories = sheetStories("accounts-round9");
export const HostsPush: Stories = sheetStories("hosts-push");
export const HostCapacity: Stories = sheetStories("host-capacity");
export const CfPlanet: Stories = sheetStories("cf-planet");
export const CfFlight: Stories = sheetStories("cf-flight");
export const CfMoons: Stories = sheetStories("cf-moons");
export const ScLink: Stories = sheetStories("sc-link");

export const Scenes: Stories = {
  // accounts-round9-part-built is round 9 as the contract cites it at #mid: the head's first two batches have passed, and Android
  // and the inbox band have landed.
  "accounts-round9-part-built": sceneStory("accounts-round9", 9),
  // accounts-round9-batch-passes is round 9 at #pour: a batch of the head passes, and the regions it changed fill.
  "accounts-round9-batch-passes": sceneStory("accounts-round9", 7),
  // accounts-round9-all-landed is round 9 at #done: all of it landed.
  "accounts-round9-all-landed": sceneStory("accounts-round9", "goal"),
  // hosts-push-before-engine-work is hosts push at #hmid: its state as it stood before engine work began.
  "hosts-push-before-engine-work": sceneStory("hosts-push", 7),
  // host-capacity-as-proposed is host capacity at #backend: as proposed, with nothing built.
  "host-capacity-as-proposed": sceneStory("host-capacity", "start", true),
  // host-capacity-admission-being-built is host capacity at #backend-mid: admission's first batch has passed and is being built.
  "host-capacity-admission-being-built": sceneStory("host-capacity", 4),
  // cf-planet-as-proposed is Common Frame's planet at #planet: as proposed, with nothing built.
  "cf-planet-as-proposed": sceneStory("cf-planet", "start", true),
  // cf-planet-part-built is Common Frame's planet at #planet-mid: its orbit part has landed.
  "cf-planet-part-built": sceneStory("cf-planet", 4),
  // cf-flight-as-proposed is Common Frame's flight at #flight: as proposed, with nothing built.
  "cf-flight-as-proposed": sceneStory("cf-flight", "start", true),
  // cf-flight-part-built is Common Frame's flight at #flight-mid: its stars part has landed.
  "cf-flight-part-built": sceneStory("cf-flight", 3),
  // sc-link-as-proposed is Savecraft's link code at #ato: as proposed, with nothing built.
  "sc-link-as-proposed": sceneStory("sc-link", "start", true),
  // sc-link-part-built is Savecraft's link code at #ato-mid: its limit part has landed.
  "sc-link-part-built": sceneStory("sc-link", 3),
  // sc-link-sealed is Savecraft's link code at #sealed: every part has landed, and each path is sealed by its probe.
  "sc-link-sealed": sceneStory("sc-link", "goal"),
};

// planetAccepted is Common Frame's planet once the owner accepts the goal's offer: the goal's sheet is gone, and the pin the offer
// adds stays on the sheet it lands on, as the fixture's accepted answer leaves it.
const planet = blueprintRecordOf("cf-planet");
const planetAccepted: BlueprintRecord = { ...planet, sheets: planet.sheets.filter((sheet) => sheet.goal === undefined) };
// askPins is the pins of the ask sheet he had seen before the offer, so the offer's pin makes that sheet new.
const askPins = planet.pins.filter((pin) => pin.sheet === "ask" && !pin.offered).length;

export const Frames: Stories = {
  // cf-planet-offered is Common Frame's planet at planet-offered: the offer is accepted, its pin is on the conversation with Bosun,
  // the goal's sheet has gone, and the ask sheet says new on its tab.
  "cf-planet-offered": () => (
    <DesignSheets
      record={planetAccepted}
      looked={{ ask: { revision: 1, pins: askPins } }}
      roomWidth={roomWidth}
      blueprints={blueprints}
    />
  ),
};
