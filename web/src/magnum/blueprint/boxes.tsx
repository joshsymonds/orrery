import type { JSX } from "preact";

import type { Sheet } from "../../gen/orrery/v1/blueprint_pb";
import type { DrawnRegion, Moment } from "./model";

// boxes draws a web page or a phone screen: each placed region as a box at its place, with the page's own words. A stub
// until the blueprint renderer's drawing task fills it.
export function boxes(sheet: Sheet, regions: DrawnRegion[], moment: Moment): JSX.Element {
  throw new Error(`boxes(${sheet.id}, ${regions.length} regions, revision ${moment.revision}): not yet built`);
}
