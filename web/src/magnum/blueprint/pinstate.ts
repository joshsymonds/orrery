import type { BlueprintRecord } from "../../gen/orrery/v1/blueprint_pb";
import type { DrawnPin, Moment, TitleLine } from "./model";

// pinsAt gives each pin of a sheet with how it stands at a moment: the verdicts the record holds up to the capture the work
// has reached. A stub until the blueprint renderer's pin task fills it.
export function pinsAt(record: BlueprintRecord, sheetId: string, moment: Moment): DrawnPin[] {
  throw new Error(`pinsAt(${record.design}, ${sheetId}, revision ${moment.revision}): not yet built`);
}

// titleBlock gives the lines of the title block under a sheet at a moment, in number order. A stub until the blueprint
// renderer's title block task fills it.
export function titleBlock(record: BlueprintRecord, sheetId: string, moment: Moment): TitleLine[] {
  throw new Error(`titleBlock(${record.design}, ${sheetId}, revision ${moment.revision}): not yet built`);
}
