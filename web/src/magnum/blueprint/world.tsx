import type { JSX } from "preact";

import type { Sheet } from "../../gen/orrery/v1/blueprint_pb";
import type { DrawnRegion, Moment } from "./model";

// world draws a world: each region is one shape on a figure, an orbit, a disc, a belt or a basin. A stub until the
// blueprint renderer's drawing task fills it.
export function world(sheet: Sheet, regions: DrawnRegion[], moment: Moment): JSX.Element {
  throw new Error(`world(${sheet.id}, ${regions.length} regions, revision ${moment.revision}): not yet built`);
}
