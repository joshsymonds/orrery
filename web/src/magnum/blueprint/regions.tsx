import type { JSX } from "preact";

import type { BlueprintRecord, Sheet } from "../../gen/orrery/v1/blueprint_pb";
import { drawings, type SheetKind } from "./kinds";
import type { DrawnPin, DrawnRegion, Moment, TitleLine } from "./model";
import { scaleFor } from "./model";
import { regionsAt } from "./regionstate";

// RegionsProps are what a sheet is drawn from at a moment: its record and sheet, the moment, the width of its room, its pins
// and the title block's lines under it. regions, when given, are the regions drawn instead of the moment's, each in the state
// it is drawn in; without it the regions are the moment's own.
export interface RegionsProps {
  record: BlueprintRecord;
  sheet: Sheet;
  moment: Moment;
  roomWidth: number;
  pins: DrawnPin[];
  title: TitleLine[];
  // only, when given, is the keys of the regions to draw: the others are left out of the drawing and of its pins' places.
  only?: ReadonlySet<string>;
  regions?: DrawnRegion[];
}

// Regions is a sheet's drawing surface at a moment. The drawing of the sheet's kind is scaled to its room. The pins and the
// title block's words are not: a pin keeps its size, and stands on its region's place at the scale the drawing has, and a pin
// whose region has no place is listed under the drawing.
export function Regions({ record, sheet, moment, roomWidth, pins, title, only, regions: given }: RegionsProps): JSX.Element {
  if (!Object.hasOwn(drawings, sheet.kind)) {
    throw new Error(`Regions: a ${sheet.kind} sheet has no drawing`);
  }
  const regions = (given ?? regionsAt(record, sheet.id, moment)).filter((region) => only === undefined || only.has(region.key));
  const scale = scaleFor(sheet, roomWidth);
  const draw = drawings[sheet.kind as SheetKind];
  const placed = pins.filter((pin) => placeOf(regions, pin) !== undefined);
  const unplaced = pins.filter((pin) => placeOf(regions, pin) === undefined);
  return (
    <figure class="bp-sheet" data-sheet={sheet.id} data-kind={sheet.kind}>
      <div class="bp-room" style={`width:${sheet.width * scale}px;height:${sheet.height * scale}px`}>
        <div
          class="bp-drawing"
          style={`width:${sheet.width}px;height:${sheet.height}px;transform:scale(${scale})`}
        >
          {draw(sheet, regions, moment)}
        </div>
        {placed.map((pin) => pinMark(pin, placeOf(regions, pin), scale))}
      </div>
      <div class="bp-unplaced">{unplaced.map((pin) => pinMark(pin, undefined, scale))}</div>
      <div class="bp-title">{title.map((line) => titleLine(line))}</div>
    </figure>
  );
}

// placeOf gives the place of the region a pin stands on, where that region is drawn with one.
function placeOf(regions: DrawnRegion[], pin: DrawnPin): { x: number; y: number } | undefined {
  return regions.find((region) => region.key === pin.pin.region)?.region.place;
}

// pinMark draws one pin, its balloon at its size whatever the scale. Placed, it stands on its region's place, scaled.
function pinMark(pin: DrawnPin, place: { x: number; y: number } | undefined, scale: number): JSX.Element {
  const style = place === undefined ? undefined : `left:${place.x * scale}px;top:${place.y * scale}px`;
  return (
    <span class={`bp-pin bp-pin-${pin.standing.kind}`} data-pin={pin.pin.number} style={style}>
      {pin.pin.number}
    </span>
  );
}

// titleLine draws one line of the title block, at full size.
function titleLine(line: TitleLine): JSX.Element {
  return (
    <p class="bp-title-line" data-pins={line.pins.join(" ")}>
      <b>
        {line.pins.length === 1 ? "Pin" : "Pins"} {line.pins.join(", ")}
      </b>{" "}
      {line.text}
    </p>
  );
}
