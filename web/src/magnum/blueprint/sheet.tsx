import type { JSX } from "preact";
import { useState } from "preact/hooks";

import type { BlueprintRecord, Sheet as SheetRecord } from "../../gen/orrery/v1/blueprint_pb";
import { SheetHead, type SheetHeadClient } from "./head";
import { type Moment, roomAtOne, scaleFor, type SheetView } from "./model";
import { Pins } from "./pins";
import { pinsAt } from "./pinstate";
import { Regions } from "./regions";
import { regionsAt } from "./regionstate";
import { TitleBlock } from "./titleblock";

// fullRoomOf is the room a sheet is drawn in at its full size: the room at scale 1.0, which is roomAtOne or the sheet's own
// width where that is wider.
function fullRoomOf(sheet: SheetRecord): number {
  return Math.max(roomAtOne, sheet.width);
}

// stage draws a sheet's drawing and its pins at a moment, in a room of roomWidth. The pins lie over the drawing, and the pins
// no region places are listed under it. The regions are drawn by Regions, the one region code.
function stage(record: BlueprintRecord, sheet: SheetRecord, moment: Moment, roomWidth: number, view: SheetView): JSX.Element {
  return (
    <div class="sheet-stage">
      <Regions record={record} sheet={sheet} moment={moment} roomWidth={roomWidth} pins={[]} title={[]} />
      <Pins
        record={record}
        sheet={sheet}
        moment={moment}
        pins={pinsAt(record, sheet.id, moment)}
        scale={scaleFor(sheet, roomWidth)}
        openedPart={view.openedPart}
        picked={view.pickedPin}
      />
    </div>
  );
}

// SheetProps are what a sheet is drawn from: its record and sheet, the moment it stands at, the view the viewer has chosen,
// and the client Picture is fetched through.
export interface SheetProps {
  record: BlueprintRecord;
  sheet: SheetRecord;
  moment: Moment;
  view: SheetView;
  blueprints: SheetHeadClient;
}

// Sheet draws a sheet whole at a revision and a column: its head, then its drawing with its pins and its title block. The head
// starts at the moment's revision and chooses the revision, the full size and the picture of the sheet whole; the column is the
// moment's, and the room is the view's, or the full size the head asks for.
export function Sheet({ record, sheet, moment, view, blueprints }: SheetProps): JSX.Element {
  const [revision, setRevision] = useState(moment.revision);
  const [fullSize, setFullSize] = useState(false);
  const [pictureOpen, setPictureOpen] = useState(false);
  const shown: Moment = { ...moment, revision };
  const roomWidth = fullSize ? fullRoomOf(sheet) : view.roomWidth;
  const body = (
    <div class="sheet-body">
      {stage(record, sheet, shown, roomWidth, view)}
      <TitleBlock record={record} sheet={sheet} regions={regionsAt(record, sheet.id, shown)} moment={shown} />
    </div>
  );
  return (
    <div class="sheet">
      <SheetHead
        record={record}
        sheet={sheet}
        view={view}
        revision={revision}
        onRevision={setRevision}
        fullSize={fullSize}
        onFullSize={setFullSize}
        pictureOpen={pictureOpen}
        onPicture={setPictureOpen}
        whole={body}
        blueprints={blueprints}
      />
      {body}
    </div>
  );
}

// SheetSmallProps are what a small sheet is drawn from: as Sheet's, with the width of the room it is drawn in.
export interface SheetSmallProps {
  record: BlueprintRecord;
  sheet: SheetRecord;
  moment: Moment;
  roomWidth: number;
  view: SheetView;
}

// SheetSmall draws a sheet small, for a track or a transcript card: its regions and its pins in the room it is given, with no
// head and no title block.
export function SheetSmall({ record, sheet, moment, roomWidth, view }: SheetSmallProps): JSX.Element {
  return <div class="sheet-small">{stage(record, sheet, moment, roomWidth, view)}</div>;
}

// SheetCloseUpProps are what a close-up is drawn from: as SheetSmall's, with the epics whose changes it draws.
export interface SheetCloseUpProps {
  record: BlueprintRecord;
  sheet: SheetRecord;
  moment: Moment;
  roomWidth: number;
  epics: string[];
}

// SheetCloseUp draws the regions the named epics changed, at half size or more, with the rest of the sheet faint around them.
// The changed regions and the rest are drawn by Regions, each layer in its own room, the rest faint under them.
export function SheetCloseUp({ record, sheet, moment, roomWidth, epics }: SheetCloseUpProps): JSX.Element {
  const room = Math.max(roomWidth, fullRoomOf(sheet) / 2);
  const scale = scaleFor(sheet, room);
  const changed = new Set(sheet.regions.filter((r) => r.epics.some((e) => epics.includes(e))).map((r) => r.key));
  const rest = new Set(sheet.regions.map((r) => r.key).filter((key) => !changed.has(key)));
  return (
    <div class="sheet-close-up" style={`width:${sheet.width * scale}px;height:${sheet.height * scale}px`}>
      <div class="bp-faint">
        <Regions record={record} sheet={sheet} moment={moment} roomWidth={room} pins={[]} title={[]} only={rest} />
      </div>
      <div class="bp-changed">
        <Regions record={record} sheet={sheet} moment={moment} roomWidth={room} pins={[]} title={[]} only={changed} />
      </div>
    </div>
  );
}
