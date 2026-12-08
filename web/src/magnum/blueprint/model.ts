import type { JSX } from "preact";

import type { BlueprintPart, BlueprintPin, BlueprintRecord, Capture, Region, Sheet } from "../../gen/orrery/v1/blueprint_pb";

// The blueprint renderer's types. A design's blueprints are its BlueprintRecord as Blueprints.Get gives it; everything here
// is a reading of that record at a moment, and the moment is the only thing that varies.

// Column is where a moment stands along the road: the start, a capture by its ordinal, a part still to come by its epic,
// or the goal.
export type Column = { kind: "start" } | { kind: "capture"; ordinal: number } | { kind: "part"; epic: string } | { kind: "goal" };

// Moment is one point a sheet is drawn at: the revision of the sheet, the column the road is at, and reached, the ordinal
// of the last capture the work has reached. A region's state and a pin's standing are read at a moment.
export interface Moment {
  revision: number;
  column: Column;
  reached: number;
}

// RegionState is the state a region of a sheet is in at a moment, the twelve states of INTERACTIONS.md 14.4. A part is the
// BlueprintPart that changes the region, and its number is the one its colour and tab show.
export type RegionState =
  | { kind: "stays" }
  | { kind: "atStart" }
  | { kind: "goes"; tag: string }
  | { kind: "goal" }
  | { kind: "toCome"; part: BlueprintPart }
  | { kind: "skeleton"; part: BlueprintPart }
  | { kind: "building"; part: BlueprintPart }
  | { kind: "landed"; part: BlueprintPart }
  | { kind: "twoParts"; parts: [BlueprintPart, BlueprintPart] }
  | { kind: "varies" }
  | { kind: "wontBuild"; why: string; check: string }
  | { kind: "unchecked"; why: string };

// DrawnRegion is one region of a sheet as drawn at a moment: its key, its state, the region itself, and the numbers of the
// parts that change it, in the order the record names them.
export interface DrawnRegion {
  key: string;
  state: RegionState;
  region: Region;
  parts: number[];
}

// PinStanding is how a pin stands at a moment. A judge rules only on what is built, so a ruling rests on the capture it was
// made at; a pin with no ruling yet, and one that cannot be judged at all, rest on no capture.
export type PinStanding =
  | { kind: "none" }
  | { kind: "holds"; capture: Capture }
  | { kind: "fails"; capture: Capture }
  | { kind: "undetermined"; capture: Capture }
  | { kind: "cannotJudge" };

// DrawnPin is one pin of a sheet with how it stands at a moment.
export interface DrawnPin {
  pin: BlueprintPin;
  standing: PinStanding;
}

// TitleLine is one line of the title block at a moment: the pins it is said of, and the words it says of them. A line that
// two or more pins share is said once, over them.
export interface TitleLine {
  pins: number[];
  text: string;
}

// Pigment is an index into the six pigments of the blueprints, in start order: azurite, malachite, tyrian, madder,
// chartreuse, turquoise.
export type Pigment = 0 | 1 | 2 | 3 | 4 | 5;

// PartInk is a part's ink: its pigment and whether it is stippled. Parts take the pigments in start order, and from the
// seventh part they come round again, stippled.
export interface PartInk {
  number: number;
  pigment: Pigment;
  stippled: boolean;
}

// SheetView is what the viewer has chosen for a sheet: whether it is shown as a proposal, with its revisions to step through,
// the pin picked, the part opened, and the width of the room the sheet is drawn in.
export interface SheetView {
  proposal: boolean;
  pickedPin: number | null;
  openedPart: string | null;
  roomWidth: number;
}

// Drawing draws one sheet's regions at a moment: the drawing of its kind.
export type Drawing = (sheet: Sheet, regions: DrawnRegion[], moment: Moment) => JSX.Element;

// partInk gives a part's ink in the record. A stub until the blueprint renderer's ink task fills it.
export function partInk(record: BlueprintRecord, epic: string): PartInk {
  throw new Error(`partInk(${record.design}, ${epic}): not yet built`);
}

// scaleFor gives the scale a sheet is drawn at in a room of roomWidth: 1.0 at two thirds of 1440. A stub until the
// blueprint renderer's scale task fills it.
export function scaleFor(sheet: Sheet, roomWidth: number): number {
  throw new Error(`scaleFor(${sheet.id}, ${roomWidth}): not yet built`);
}
