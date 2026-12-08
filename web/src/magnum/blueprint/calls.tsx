import type { JSX } from "preact";

import type { Sheet } from "../../gen/orrery/v1/blueprint_pb";
import type { DrawnRegion, Moment } from "./model";

// calls draws who calls whom: each region is one call, an arrow between lanes. A stub until the blueprint renderer's
// drawing task fills it.
export function calls(sheet: Sheet, regions: DrawnRegion[], moment: Moment): JSX.Element {
  throw new Error(`calls(${sheet.id}, ${regions.length} regions, revision ${moment.revision}): not yet built`);
}
