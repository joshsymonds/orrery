import type { JSX } from "preact";

import type { Sheet } from "../../gen/orrery/v1/blueprint_pb";
import type { DrawnRegion, Moment } from "./model";

// measure draws a number to measure: a histogram and a band on one axis, with a step for each part that moved it. A stub
// until the blueprint renderer's drawing task fills it.
export function measure(sheet: Sheet, regions: DrawnRegion[], moment: Moment): JSX.Element {
  throw new Error(`measure(${sheet.id}, ${regions.length} regions, revision ${moment.revision}): not yet built`);
}
