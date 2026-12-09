// The stories of TitleBlock: the title block under round 9's head and phone screen, and hosts push's take sheet, at moments read
// from the design fixtures. Its regions are the ones the title block says: a region that won't be built, and one two parts changed.

import type { Stories } from "../../catalog/story";
import { blueprintRecordOf } from "../../fixtures/magnum";
import type { BlueprintRecord, Sheet } from "../../gen/orrery/v1/blueprint_pb";
import type { DrawnRegion, Moment, RegionState } from "./model";
import { TitleBlock as TitleBlockOf } from "./titleblock";

const round9 = blueprintRecordOf("accounts-round9");
const hostsPush = blueprintRecordOf("hosts-push");

// sheetOf gives a sheet of a design's record by its id.
function sheetOf(record: BlueprintRecord, id: string): Sheet {
  const found = record.sheets.find((s) => s.id === id);
  if (!found) throw new Error(`the record holds no sheet ${id}`);
  return found;
}

// regionOf draws a region of a sheet in a state, with the record's own region.
function regionOf(sheet: Sheet, key: string, state: RegionState): DrawnRegion {
  const region = sheet.regions.find((r) => r.key === key);
  if (!region) throw new Error(`the sheet holds no region ${key}`);
  return { key, state, region, parts: state.kind === "twoParts" ? state.parts.map((p) => p.number) : [] };
}

const headDone: Moment = { revision: 2, column: { kind: "goal" }, reached: 10 };
const headFirstBatch: Moment = { revision: 2, column: { kind: "capture", ordinal: 7 }, reached: 7 };
const phone: Moment = { revision: 1, column: { kind: "goal" }, reached: 10 };

export const TitleBlock: Stories = {
  // done is the head with all of it landed: its pins say since the landing, one shared line, and the failed pin its own line.
  done: () => <TitleBlockOf record={round9} sheet={sheetOf(round9, "head")} regions={[]} moment={headDone} />,
  // firstBatch is the head at its first batch: every pin is to be judged at the next batch, said once over them.
  "first-batch": () => <TitleBlockOf record={round9} sheet={sheetOf(round9, "head")} regions={[]} moment={headFirstBatch} />,
  // uncaptured is the phone screen: its pin says what stops it being judged, and its region says it is unchecked.
  uncaptured: () => {
    const sheet = sheetOf(round9, "phone");
    const machine = regionOf(sheet, "machine", {
      kind: "unchecked",
      why: "the machine’s meters. The phone keeps them hidden, as today.",
      check: "unchecked: nothing captures a phone screen yet",
    });
    return <TitleBlockOf record={round9} sheet={sheet} regions={[machine]} moment={phone} />;
  },
  // changed is hosts push's take sheet: a region two epics changed in turn, and the release merged them.
  changed: () => {
    const sheet = sheetOf(hostsPush, "take");
    const protocol = regionOf(sheet, "protocol", {
      kind: "twoParts",
      parts: [hostsPush.parts[2], hostsPush.parts[3]],
    });
    return <TitleBlockOf record={hostsPush} sheet={sheet} regions={[protocol]} moment={headDone} />;
  },
  // wontBuild is the head with a region that won't be built, under a red hatch, and how it is checked.
  "wont-build": () => {
    const sheet = sheetOf(round9, "head");
    const price = regionOf(sheet, "account.price", {
      kind: "wontBuild",
      why: "list price, anywhere",
      check: "checked: the words are in no captured state",
    });
    return <TitleBlockOf record={round9} sheet={sheet} regions={[price]} moment={headDone} />;
  },
};
