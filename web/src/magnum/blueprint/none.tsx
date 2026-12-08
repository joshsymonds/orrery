import type { JSX } from "preact";

import type { Sheet } from "../../gen/orrery/v1/blueprint_pb";
import type { DrawnRegion, Moment } from "./model";

// none draws a goal with nothing yet to show it is done: the goal in the owner's words, and what the conversation offers.
// A stub until the blueprint renderer's drawing task fills it.
export function none(sheet: Sheet, regions: DrawnRegion[], moment: Moment): JSX.Element {
  throw new Error(`none(${sheet.id}, ${regions.length} regions, revision ${moment.revision}): not yet built`);
}
