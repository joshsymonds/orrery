// The stories of Pins: the balloons of round 9's head and the planet's world, drawn over the sheet's regions at a moment, from the
// design fixtures. The sheet's regions are outlined behind them, so each balloon has its region in view.

import type { JSX } from "preact";

import type { Stories } from "../../catalog/story";
import { blueprintRecordOf } from "../../fixtures/magnum";
import type { BlueprintRecord, Sheet } from "../../gen/orrery/v1/blueprint_pb";
import { Pins as PinsOnSheet } from "./pins";
import type { Moment } from "./model";
import { pinsAt } from "./pinstate";

const round9 = blueprintRecordOf("accounts-round9");
const planet = blueprintRecordOf("cf-planet");

// sheetOf gives a sheet of a design's record by its id.
function sheetOf(record: BlueprintRecord, id: string): Sheet {
  const found = record.sheets.find((s) => s.id === id);
  if (!found) throw new Error(`the record holds no sheet ${id}`);
  return found;
}

// frame draws a sheet at its scale with its pins at the moment: its placed regions outlined, and the pins over them.
function frame(record: BlueprintRecord, sheet: Sheet, moment: Moment, scale: number, openedPart: string | null): JSX.Element {
  return (
    <div style={{ position: "relative", width: `${sheet.width * scale}px`, height: `${sheet.height * scale}px` }}>
      {sheet.regions
        .filter((r) => r.place !== undefined)
        .map((r) => (
          <div
            style={{
              position: "absolute",
              left: `${(r.place?.x ?? 0) * scale}px`,
              top: `${(r.place?.y ?? 0) * scale}px`,
              width: `${(r.place?.width ?? 0) * scale}px`,
              height: `${(r.place?.height ?? 0) * scale}px`,
              outline: "var(--o-size-hairline) solid var(--o-blueprint-edge)",
            }}
          />
        ))}
      <PinsOnSheet
        record={record}
        sheet={sheet}
        moment={moment}
        pins={pinsAt(record, sheet.id, moment)}
        scale={scale}
        openedPart={openedPart}
        picked={null}
      />
    </div>
  );
}

// The head of round 9 when all of it has landed, and before the head's batches; the balloons carry their words in their tips.
const headDone: Moment = { revision: 2, column: { kind: "goal" }, reached: 10 };
const headFirstBatch: Moment = { revision: 2, column: { kind: "capture", ordinal: 7 }, reached: 7 };
const planetPart: Moment = { revision: 2, column: { kind: "part", epic: "cf-planet-surface" }, reached: 5 };

export const Pins: Stories = {
  // done is the head with all of it landed: a gold tick on the pins that hold, one pin that failed at its first batch.
  done: () => frame(round9, sheetOf(round9, "head"), headDone, 1, null),
  // small is the same head drawn under 0.8 of its size: every large balloon is 22 px.
  small: () => frame(round9, sheetOf(round9, "head"), headDone, 0.6, null),
  // firstBatch is the head at its first batch: the failure is pewter and crossed, and nothing it has not reached is judged.
  "first-batch": () => frame(round9, sheetOf(round9, "head"), headFirstBatch, 1, null),
  // uncaptured is the phone screen, which nothing captures: its balloon has no verdict.
  uncaptured: () => frame(round9, sheetOf(round9, "phone"), headDone, 1, null),
  // planetPart is the planet's world with its surface part being built, and its orbit opened: the surface's pins are dim.
  "planet-part": () => frame(planet, sheetOf(planet, "world"), planetPart, 1, "cf-planet-orbit"),
};
