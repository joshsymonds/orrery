import type { JSX } from "preact";

import type { Sheet } from "../../gen/orrery/v1/blueprint_pb";
import type { DrawnRegion, Moment } from "./model";

// beats draws a fault, step by step: each region is one beat in its lane, in steps and not seconds. A stub until the
// blueprint renderer's drawing task fills it.
export function beats(sheet: Sheet, regions: DrawnRegion[], moment: Moment): JSX.Element {
  throw new Error(`beats(${sheet.id}, ${regions.length} regions, revision ${moment.revision}): not yet built`);
}
