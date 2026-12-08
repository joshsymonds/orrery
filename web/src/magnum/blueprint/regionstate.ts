import type { BlueprintRecord } from "../../gen/orrery/v1/blueprint_pb";
import type { DrawnRegion, Moment } from "./model";

// regionsAt gives each region of a sheet with the state it is in at a moment, as the record and the moment say. A stub until
// the blueprint renderer's region task fills it.
export function regionsAt(record: BlueprintRecord, sheetId: string, moment: Moment): DrawnRegion[] {
  throw new Error(`regionsAt(${record.design}, ${sheetId}, revision ${moment.revision}): not yet built`);
}
