// The stories of forming (INTERACTIONS 14.8): a pin's note under its pin, and a design's head as the pins are pressed and a revision
// arrives. The sheet stories run on the browser's clock, so a revision is drawn again as the story opens, and the owner presses a pin
// in them himself. The reduced-motion story draws the same revision as a cut.

import { createClient } from "@connectrpc/connect";
import type { JSX } from "preact";
import { useEffect, useState } from "preact/hooks";

import { createFixtureTransport } from "../../fixtures/transport";
import { blueprintRecordOf } from "../../fixtures/magnum";
import type { BlueprintPin, BlueprintRecord } from "../../gen/orrery/v1/blueprint_pb";
import { Blueprints } from "../../gen/orrery/v1/blueprints_pb";
import type { Stories } from "../../catalog/story";
import { type Layout, type ShellState, startShell } from "../state";
import type { Clock } from "./arriving";
import { PinNote as NoteView } from "./forming";
import { DesignSheets } from "./sheets";

// liveClock is the clock the stories run on: the browser's time, and its own timeouts.
const liveClock: Clock = {
  now: () => performance.now(),
  after: (ms, run) => {
    const timer = setTimeout(run, ms);
    return () => clearTimeout(timer);
  },
};

// blueprints is the fixture transport's Blueprints client: Comment answers round 9's record, and Picture its fixture pictures.
const blueprints = createClient(Blueprints, createFixtureTransport().transport);

// conversation is the one round 9's words go to, and the code its Send names.
const conversation = { id: "conv-round9", code: "Sulphur" };

const round9 = blueprintRecordOf("accounts-round9");

// pinNamed is the pin of a record with number, on the head sheet, which the record must hold.
function pinNamed(record: BlueprintRecord, number: number): BlueprintPin {
  const pin = record.pins.find((listed) => listed.number === number && listed.sheet === "head");
  if (pin === undefined) {
    throw new Error(`${record.design} has no pin ${number} on its head`);
  }
  return pin;
}

// firstRevisionOnly is the design as it stood before the head's second revision: the head holds revision 1 alone.
function firstRevisionOnly(record: BlueprintRecord): BlueprintRecord {
  return {
    ...record,
    sheets: record.sheets.map((sheet) => (sheet.id === "head" ? { ...sheet, revisions: sheet.revisions.slice(0, 1) } : sheet)),
  };
}

// Harness is a design's sheets with the shell's state held as the shell holds it. It draws before, and when after is given, draws
// after once it has mounted: the record gains its later revision, which the sheet wipes in on the clock.
function Harness({
  before,
  after,
  layout,
  reduced,
}: {
  before: BlueprintRecord;
  after?: BlueprintRecord;
  layout: Layout;
  reduced: boolean;
}): JSX.Element {
  const [shell, setShell] = useState<ShellState>(startShell);
  const [record, setRecord] = useState(before);
  useEffect(() => {
    if (after !== undefined) {
      setRecord(after);
    }
  }, [after]);
  return (
    <DesignSheets
      record={record}
      looked={{}}
      roomWidth={640}
      blueprints={blueprints}
      forming={{
        layout,
        conversation,
        shell,
        onShell: (next) => setShell(next),
        blueprints,
        clock: liveClock,
        reduced,
      }}
    />
  );
}

// The note as it stands under a pin: its box empty, so its Send is dim.
export const PinNote: Stories = {
  "bp-pin": () => (
    <NoteView
      design="accounts-round9"
      number={1}
      pin={pinNamed(round9, 1)}
      code={conversation.code}
      blueprints={blueprints}
      onSent={() => undefined}
      onCancel={() => undefined}
    />
  ),
};

// The forming sheets: round 9's head as it is pressed beside the field, in work, and as its revision arrives, live and cut.
export const FormingSheets: Stories = {
  "bp-pin": () => <Harness before={round9} layout="pane" reduced={false} />,
  "work-pin": () => <Harness before={round9} layout="work" reduced={false} />,
  "bp-revise-mid": () => <Harness before={firstRevisionOnly(round9)} after={round9} layout="pane" reduced={false} />,
  "bp-revised": () => <Harness before={firstRevisionOnly(round9)} after={round9} layout="pane" reduced={true} />,
};
