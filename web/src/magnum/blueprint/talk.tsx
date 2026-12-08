import type { JSX } from "preact";

import type { Sheet } from "../../gen/orrery/v1/blueprint_pb";
import type { DrawnRegion, Moment } from "./model";

// talk draws a conversation: each region is one turn, who speaks and what is said. A stub until the blueprint renderer's
// drawing task fills it.
export function talk(sheet: Sheet, regions: DrawnRegion[], moment: Moment): JSX.Element {
  throw new Error(`talk(${sheet.id}, ${regions.length} regions, revision ${moment.revision}): not yet built`);
}
