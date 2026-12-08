import type { JSX } from "preact";

import type { Sheet } from "../../gen/orrery/v1/blueprint_pb";
import type { DrawnRegion, Moment } from "./model";

// lines draws the six text kinds: a terminal screen, command output, a request and answer, config, a schema and a code
// shape. Each region is a line of text. A stub until the blueprint renderer's drawing task fills it.
export function lines(sheet: Sheet, regions: DrawnRegion[], moment: Moment): JSX.Element {
  throw new Error(`lines(${sheet.id}, ${regions.length} regions, revision ${moment.revision}): not yet built`);
}
