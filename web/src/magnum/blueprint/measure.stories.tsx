// The stories of Measure: cf-flight's frame-time sheet at the start, when its second part has landed and its third is to come,
// and at the goal, and its drift sheet at the goal. Each is drawn from the blueprint record in the fixtures, in a room of the
// width the other sheets are drawn in. Each pin is drawn with no ruling yet, and its words are the record's own.

import type { Stories, Story } from "../../catalog/story";
import { blueprintRecordOf } from "../../fixtures/magnum";
import type { DrawnPin, Moment, TitleLine } from "./model";
import { Regions as RegionsView, type RegionsProps } from "./regions";

// roomWidth is the room the sheets are drawn in: two thirds of 1440 at 60%, as the other sheets' stories draw them.
const roomWidth = 864;

// viewOf is a story of one sheet of cf-flight drawn at a moment, with each of its pins drawn with no ruling yet.
function viewOf(sheetId: string, moment: Moment): Story {
  return () => {
    const record = blueprintRecordOf("cf-flight");
    const sheet = record.sheets.find((s) => s.id === sheetId);
    if (sheet === undefined) {
      throw new Error(`Measure story: cf-flight has no sheet ${sheetId}`);
    }
    const pins: DrawnPin[] = record.pins
      .filter((pin) => pin.sheet === sheetId)
      .map((pin): DrawnPin => ({ pin, standing: { kind: "none" } }));
    const title: TitleLine[] = pins.map(({ pin }) => ({ pins: [pin.number], text: pin.words }));
    const props: RegionsProps = { record, sheet, moment, roomWidth, pins, title };
    return <RegionsView {...props} />;
  };
}

export const Measure: Stories = {
  "cf-flight-start": viewOf("ms", { revision: 1, column: { kind: "start" }, reached: 0 }),
  "cf-flight-mid": viewOf("ms", { revision: 1, column: { kind: "capture", ordinal: 3 }, reached: 3 }),
  "cf-flight-still-to-come": viewOf("ms", { revision: 1, column: { kind: "capture", ordinal: 4 }, reached: 3 }),
  "cf-flight-goal": viewOf("ms", { revision: 1, column: { kind: "goal" }, reached: 6 }),
  "cf-flight-drift-goal": viewOf("drift", { revision: 1, column: { kind: "goal" }, reached: 6 }),
};
