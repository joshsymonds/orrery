// The stories of the four sheet kinds that are drawn from regions in words and figures: a conversation, who calls whom, a fault
// step by step, and a world. Each is one sheet of a design's record in the fixtures, drawn at a moment and in its pins' room.

import type { BlueprintRecord, Sheet } from "../../gen/orrery/v1/blueprint_pb";
import type { Stories, Story } from "../../catalog/story";
import { blueprintRecordOf } from "../../fixtures/magnum";
import type { DrawnPin, Moment, TitleLine } from "./model";
import { Regions as RegionsView, type RegionsProps } from "./regions";

// roomWidth is the room the sheets are drawn in: two thirds of 1440 at 60%, as the regions' stories draw them.
const roomWidth = 864;

// The moments the stories draw at: a moment's column and the work reached. at is a capture's moment; goal the goal's.
const at = (ordinal: number, reached: number, revision = 1): Moment => ({ revision, column: { kind: "capture", ordinal }, reached });
const goal = (reached: number, revision = 1): Moment => ({ revision, column: { kind: "goal" }, reached });

// sheetOf is the sheet of a record with id, which the record must hold.
function sheetOf(record: BlueprintRecord, id: string): Sheet {
  const sheet = record.sheets.find((s) => s.id === id);
  if (sheet === undefined) {
    throw new Error(`Diagrams story: ${record.design} has no sheet ${id}`);
  }
  return sheet;
}

// viewOf is a story of one sheet of a design drawn at a moment, with each of its pins drawn with no ruling yet and its words
// under the drawing.
function viewOf(design: string, sheetId: string, moment: Moment): Story {
  return () => {
    const record = blueprintRecordOf(design);
    const sheet = sheetOf(record, sheetId);
    const pins: DrawnPin[] = record.pins
      .filter((pin) => pin.sheet === sheetId)
      .map((pin): DrawnPin => ({ pin, standing: { kind: "none" } }));
    const title: TitleLine[] = pins.map(({ pin }) => ({ pins: [pin.number], text: pin.words }));
    const props: RegionsProps = { record, sheet, moment, roomWidth, pins, title };
    return <RegionsView {...props} />;
  };
}

// Talk is a conversation: the planet's talk with Bosun, at the moment its answers are coming and at the goal, when they have landed.
export const Talk: Stories = {
  "planet-ask-mid": viewOf("cf-planet", "ask", at(8, 7)),
  "planet-ask-done": viewOf("cf-planet", "ask", goal(10)),
};

// Calls is who calls whom: host capacity's grant while its batches are built, hosts push's calls at the goal, and sc-link's link
// while its confirmation is built.
export const Calls: Stories = {
  "host-grant-mid": viewOf("host-capacity", "grant", at(4, 3)),
  "hosts-calls-done": viewOf("hosts-push", "calls", goal(10)),
  "sc-link-mid": viewOf("sc-link", "link", at(4, 4)),
};

// Fault is a fault step by step: host capacity's burst with its admission to come, and hosts push's quiet host at the goal.
export const Fault: Stories = {
  "host-burst-mid": viewOf("host-capacity", "burst", at(4, 3)),
  "hosts-quiet-done": viewOf("hosts-push", "quiet", goal(10)),
};

// World is a world: the planet as surveyed while its orbit is built, and at the goal with every part landed.
export const World: Stories = {
  "planet-mid": viewOf("cf-planet", "world", at(3, 3, 2)),
  "planet-done": viewOf("cf-planet", "world", goal(10, 2)),
};
