// The stories of Sheet, SheetSmall and SheetCloseUp: round 9's head whole at two moments, its store's schema whose pins stand under
// it, the head small for a track, and the head's changes as a close-up, each drawn from the fixtures' blueprint record of the design.

import { createClient } from "@connectrpc/connect";

import type { Stories } from "../../catalog/story";
import { blueprintRecordOf } from "../../fixtures/magnum";
import { createFixtureTransport } from "../../fixtures/transport";
import type { BlueprintRecord, Sheet as SheetRecord } from "../../gen/orrery/v1/blueprint_pb";
import { Blueprints } from "../../gen/orrery/v1/blueprints_pb";
import type { Moment, SheetView } from "./model";
import { Sheet as Whole, SheetCloseUp as CloseUp, SheetSmall as Small } from "./sheet";

const blueprints = createClient(Blueprints, createFixtureTransport().transport);
const round9 = blueprintRecordOf("accounts-round9");

// roomWidth is the room a sheet is drawn in: under 80% of a page's width, so Full size shows.
const roomWidth = 640;

// sheetOf is the sheet of a record that has the id. It throws for an id the record does not hold, so a story names a sheet the
// fixtures hold.
function sheetOf(record: BlueprintRecord, id: string): SheetRecord {
  const sheet = record.sheets.find((listed) => listed.id === id);
  if (sheet === undefined) {
    throw new Error(`${record.design} has no sheet ${id} in the fixtures`);
  }
  return sheet;
}

// viewOf is the view of a sheet drawn in a room of width, with no pin picked and no part opened.
function viewOf(width: number): SheetView {
  return { proposal: false, pickedPin: null, openedPart: null, roomWidth: width };
}

// The head of round 9 at its first batch, and at the goal with all of it reached; the store's schema at the goal.
const headMid: Moment = { revision: 2, column: { kind: "capture", ordinal: 7 }, reached: 7 };
const headDone: Moment = { revision: 2, column: { kind: "goal" }, reached: 10 };
const storeDone: Moment = { revision: 1, column: { kind: "goal" }, reached: 10 };

export const Sheet: Stories = {
  // round-9-head-mid is the head at its first batch: the batch's regions are built, and the rest of it is still to come.
  "round-9-head-mid": () => (
    <Whole
      record={round9}
      sheet={sheetOf(round9, "head")}
      moment={headMid}
      view={viewOf(roomWidth)}
      blueprints={blueprints}
    />
  ),
  // round-9-head-done is the head with all of it landed, and its pins ruled on.
  "round-9-head-done": () => (
    <Whole
      record={round9}
      sheet={sheetOf(round9, "head")}
      moment={headDone}
      view={viewOf(roomWidth)}
      blueprints={blueprints}
    />
  ),
  // round-9-store-done is the store's schema, drawn from text: its pins have no place, so they are listed under it.
  "round-9-store-done": () => (
    <Whole
      record={round9}
      sheet={sheetOf(round9, "store")}
      moment={storeDone}
      view={viewOf(roomWidth)}
      blueprints={blueprints}
    />
  ),
};

export const SheetSmall: Stories = {
  // round-9-head-small is the head at a track's width: its regions and pins, with no head and no title block.
  "round-9-head-small": () => (
    <Small record={round9} sheet={sheetOf(round9, "head")} moment={headDone} roomWidth={300} view={viewOf(300)} />
  ),
};

export const SheetCloseUp: Stories = {
  // round-9-head-changed is the head's regions the first epic changed, in full, with the rest of the head faint around them.
  "round-9-head-changed": () => (
    <CloseUp
      record={round9}
      sheet={sheetOf(round9, "head")}
      moment={headDone}
      roomWidth={roomWidth}
      epics={["accounts-round9-web-head"]}
    />
  ),
};
