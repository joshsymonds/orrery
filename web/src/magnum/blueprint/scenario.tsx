import type { JSX } from "preact";

import type { Sheet } from "../../gen/orrery/v1/blueprint_pb";
import type { DrawnRegion, Moment } from "./model";

// scenario draws a scenario to run: one path on a small map of what talks to what, inside its lines of trust. A stub until
// the blueprint renderer's drawing task fills it.
export function scenario(sheet: Sheet, regions: DrawnRegion[], moment: Moment): JSX.Element {
  throw new Error(`scenario(${sheet.id}, ${regions.length} regions, revision ${moment.revision}): not yet built`);
}
