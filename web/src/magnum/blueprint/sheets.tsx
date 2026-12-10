import type { JSX } from "preact";
import { useState } from "preact/hooks";

import type { BlueprintRecord, Sheet as SheetRecord } from "../../gen/orrery/v1/blueprint_pb";
import type { SheetHeadClient } from "./head";
import type { Moment } from "./model";
import { type FormingProps, Sheet } from "./sheet";

// SheetLook is what the viewer last saw of a sheet: its latest revision's number and how many pins it had then. A sheet that has
// gained a revision or a pin since is new to him.
export interface SheetLook {
  revision: number;
  pins: number;
}

// DesignSheetsProps are a design's sheets to draw: the record, what he last looked at of each sheet by its id, the room a sheet
// is drawn in, the client Picture is fetched through, and, when the sheets form, what they form with. The page itself marks a
// sheet whose revision arrives, so the forming props carry no onArrived.
export interface DesignSheetsProps {
  record: BlueprintRecord;
  looked: Readonly<Record<string, SheetLook>>;
  roomWidth: number;
  blueprints: SheetHeadClient;
  forming?: Omit<FormingProps, "onArrived">;
}

// DesignSheets draws a design's sheets: a tab for each, and the sheet of the chosen tab drawn whole at its goal. The first sheet
// is chosen first. A tab says new on a sheet that gained a pin or a revision since he last looked at it, and on a sheet whose
// revision has arrived on this page; a sheet he has not looked at yet, and that has gained nothing here, says nothing.
export function DesignSheets({ record, looked, roomWidth, blueprints, forming }: DesignSheetsProps): JSX.Element {
  const [chosen, setChosen] = useState(record.sheets[0]?.id);
  const [gained, setGained] = useState<ReadonlySet<string>>(new Set());
  const sheet = record.sheets.find((listed) => listed.id === chosen) ?? record.sheets[0];
  if (sheet === undefined) {
    throw new Error(`DesignSheets(${record.design}): the design has no sheets to draw`);
  }
  return (
    <section class="design-sheets" data-design-sheets data-design={record.design}>
      <div class="sheets-tabs" role="tablist">
        {record.sheets.map((listed) => {
          const fresh = isNew(record, listed, looked, gained);
          return (
            <button
              key={listed.id}
              type="button"
              role="tab"
              class="sheets-tab"
              data-tab={listed.id}
              data-new={fresh ? "true" : "false"}
              aria-selected={listed.id === sheet.id ? "true" : "false"}
              onClick={() => setChosen(listed.id)}
            >
              {listed.name}
              {fresh && <span class="sheets-new">new</span>}
            </button>
          );
        })}
      </div>
      <Sheet
        key={sheet.id}
        record={record}
        sheet={sheet}
        moment={goalOf(record, sheet)}
        view={{ proposal: false, pickedPin: null, openedPart: null, roomWidth }}
        blueprints={blueprints}
        forming={
          forming === undefined
            ? undefined
            : {
                ...forming,
                onArrived: () => setGained((ids) => (ids.has(sheet.id) ? ids : new Set(ids).add(sheet.id))),
              }
        }
      />
    </section>
  );
}

// isNew says whether a sheet has gained a revision or a pin since he last looked at it, or has had a revision arrive on this page.
function isNew(
  record: BlueprintRecord,
  sheet: SheetRecord,
  looked: Readonly<Record<string, SheetLook>>,
  gained: ReadonlySet<string>,
): boolean {
  if (gained.has(sheet.id)) {
    return true;
  }
  const seen = looked[sheet.id];
  if (seen === undefined) {
    return false;
  }
  const latest = sheet.revisions.at(-1)?.number ?? 0;
  const pins = record.pins.filter((pin) => pin.sheet === sheet.id).length;
  return latest > seen.revision || pins > seen.pins;
}

// goalOf is a sheet at its latest revision with the design's work all reached: the goal, which is how a sheet is drawn when
// nothing is left to build.
function goalOf(record: BlueprintRecord, sheet: SheetRecord): Moment {
  const latest = sheet.revisions.at(-1);
  if (latest === undefined) {
    throw new Error(`DesignSheets(${record.design}): sheet ${sheet.id} has no revision to draw`);
  }
  return {
    revision: latest.number,
    column: { kind: "goal" },
    reached: Math.max(0, ...record.captures.map((capture) => capture.ordinal)),
  };
}
