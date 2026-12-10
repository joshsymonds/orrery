// The stories of Regions: round 9's head at two moments, host capacity's cost sheet at its moment, and the phone screen that
// nothing captures, each drawn from its blueprint record in the fixtures. Each pin is drawn with no ruling yet, and its words
// are the record's own.

import type { BlueprintRecord } from "../../gen/orrery/v1/blueprint_pb";
import type { Story, Stories } from "../../catalog/story";
import { blueprintRecordOf } from "../../fixtures/magnum";
import type { DrawnPin, Moment, TitleLine } from "./model";
import { Regions as RegionsView, type RegionsProps } from "./regions";

// propsOf draws a sheet of a design's record at a moment, in a room of roomWidth, with its pins.
function propsOf(record: BlueprintRecord, sheetId: string, moment: Moment, roomWidth: number): RegionsProps {
  const sheet = record.sheets.find((s) => s.id === sheetId);
  if (sheet === undefined) {
    throw new Error(`Regions story: ${record.design} has no sheet ${sheetId}`);
  }
  const pins: DrawnPin[] = record.pins
    .filter((pin) => pin.sheet === sheetId)
    .map((pin): DrawnPin => ({ pin, standing: { kind: "none" } }));
  const title: TitleLine[] = pins.map(({ pin }) => ({ pins: [pin.number], text: pin.words }));
  return { record, sheet, moment, roomWidth, pins, title };
}

// viewOf is a story of one sheet drawn at a moment.
function viewOf(design: string, sheetId: string, moment: Moment, roomWidth: number): Story {
  return () => <RegionsView {...propsOf(blueprintRecordOf(design), sheetId, moment, roomWidth)} />;
}

export const Regions: Stories = {
  "round-9-head-mid": viewOf("accounts-round9", "head", { revision: 2, column: { kind: "capture", ordinal: 7 }, reached: 7 }, 864),
  "round-9-head-done": viewOf("accounts-round9", "head", { revision: 2, column: { kind: "goal" }, reached: 10 }, 864),
  "host-capacity-cost-at-mid": viewOf(
    "host-capacity",
    "cost",
    { revision: 1, column: { kind: "capture", ordinal: 6 }, reached: 5 },
    864,
  ),
  "phone-nothing-captures": viewOf("accounts-round9", "phone", { revision: 1, column: { kind: "goal" }, reached: 10 }, 864),
};
