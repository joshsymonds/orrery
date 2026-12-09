// The stories of Scenario: sc-link's paths sheet at the start, as proposed, with its first part built, and at the goal, each
// drawn from its blueprint record in the fixtures. Each pin is drawn with no ruling yet, and its words are the record's own.

import type { Story, Stories } from "../../catalog/story";
import { blueprintRecordOf } from "../../fixtures/magnum";
import type { DrawnPin, Moment, TitleLine } from "./model";
import { Regions as RegionsView, type RegionsProps } from "./regions";

// propsOf draws the paths sheet of sc-link at a moment, in a room of roomWidth, with its pins.
function propsOf(moment: Moment, roomWidth: number): RegionsProps {
  const record = blueprintRecordOf("sc-link");
  const sheet = record.sheets.find((s) => s.id === "paths");
  if (sheet === undefined) {
    throw new Error("Scenario story: sc-link has no sheet paths");
  }
  const pins: DrawnPin[] = record.pins
    .filter((pin) => pin.sheet === "paths")
    .map((pin): DrawnPin => ({ pin, standing: { kind: "none" } }));
  const title: TitleLine[] = pins.map(({ pin }) => ({ pins: [pin.number], text: pin.words }));
  return { record, sheet, moment, roomWidth, pins, title };
}

// viewOf is a story of the paths sheet drawn at a moment.
function viewOf(moment: Moment): Story {
  return () => <RegionsView {...propsOf(moment, 864)} />;
}

export const Scenario: Stories = {
  "sc-link-start": viewOf({ revision: 2, column: { kind: "start" }, reached: 0 }),
  "sc-link-as-proposed": viewOf({ revision: 2, column: { kind: "goal" }, reached: 0 }),
  "sc-link-part-built": viewOf({ revision: 2, column: { kind: "capture", ordinal: 4 }, reached: 3 }),
  "sc-link-goal": viewOf({ revision: 2, column: { kind: "goal" }, reached: 6 }),
};
