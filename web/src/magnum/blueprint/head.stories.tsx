// The stories of SheetHead: a sheet's head over the fixtures' blueprint records. Each state is one frame of INTERACTIONS.md
// 14.2, drawn from the record the fixtures hold. Blueprints.Picture is the fixture transport's client, which answers only
// the one picture the fixtures hold, so a check's or a restyle's pictures show that they could not be fetched.

import { createClient } from "@connectrpc/connect";
import type { JSX } from "preact";
import { useEffect, useState } from "preact/hooks";

import type { Stories } from "../../catalog/story";
import { blueprintRecordOf } from "../../fixtures/magnum";
import { createFixtureTransport } from "../../fixtures/transport";
import type { BlueprintRecord, Sheet } from "../../gen/orrery/v1/blueprint_pb";
import { Blueprints } from "../../gen/orrery/v1/blueprints_pb";
import { escape, open, type ShellState, shut, startShell } from "../state";
import { SheetHead as Head } from "./head";
import type { SheetView } from "./model";

const blueprints = createClient(Blueprints, createFixtureTransport().transport);

// roomWidth is the room the sheet is drawn in: under 80% of a page's width, so Full size shows.
const roomWidth = 640;

// sheetOf is the sheet of a record that has the id. It throws for an id the record does not hold, so a story names a sheet
// the fixtures hold.
function sheetOf(record: BlueprintRecord, id: string): Sheet {
  const sheet = record.sheets.find((listed) => listed.id === id);
  if (sheet === undefined) {
    throw new Error(`${record.design} has no sheet ${id} in the fixtures`);
  }
  return sheet;
}

// Shelled is the page's part the head needs: the shell's openings, with the Esc key the shell hands to escape, and the
// revision the page keeps. Picture is the shell's opening, so it is put away the way the shell puts things away.
function Shelled({
  record,
  sheet,
  view,
  revision: first,
  shell: start,
}: {
  record: BlueprintRecord;
  sheet: Sheet;
  view: SheetView;
  revision: number;
  shell: ShellState;
}): JSX.Element {
  const [shell, setShell] = useState<ShellState>(start);
  const [revision, setRevision] = useState(first);
  const [fullSize, setFullSize] = useState(false);
  useEffect(() => {
    const onKey = (event: KeyboardEvent) => {
      if (event.key !== "Escape") {
        return;
      }
      const closed = escape(shell);
      if (closed !== null) {
        setShell(closed.shell);
      }
    };
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, [shell]);
  return (
    <Head
      record={record}
      sheet={sheet}
      view={view}
      revision={revision}
      onRevision={setRevision}
      fullSize={fullSize}
      onFullSize={setFullSize}
      pictureOpen={shell.openings.includes("picture")}
      onPicture={(on) => setShell(on ? open(shell, "picture") : shut(shell, "picture"))}
      whole={<div class="sheet-whole" data-whole>{sheet.name}</div>}
      blueprints={blueprints}
    />
  );
}

// shelled draws the head of sheet id in design's record, at revision, as a proposal or not.
function shelled(
  design: string,
  id: string,
  proposal: boolean,
  revision: number,
  shell: ShellState = startShell,
): JSX.Element {
  const record = blueprintRecordOf(design);
  const view: SheetView = { proposal, pickedPin: null, openedPart: null, roomWidth };
  return <Shelled record={record} sheet={sheetOf(record, id)} view={view} revision={revision} shell={shell} />;
}

export const SheetHead: Stories = {
  // check is the world of Epsilon Eridani f, drafted twice: its last draft carries the drafter's check, so How it was
  // checked shows over the drawing.
  check: () => shelled("cf-planet", "world", true, 2),
  // picture is the whole head sheet over the window, opened from the shell's stack.
  picture: () => shelled("accounts-round9", "head", false, 2, open(startShell, "picture")),
  // picture-text is a text sheet, the schema, over the window the same way.
  "picture-text": () => shelled("accounts-round9", "store", false, 1, open(startShell, "picture")),
  // bp-restyled is a sheet an epic restyled and left its outline alone: the line and its two pictures.
  "bp-restyled": () => shelled("accounts-round9", "accounts", false, 1),
  // bp-revised is a proposal's sheet at its second revision: the stepper, the end button dim, and REVISED with its sentence.
  "bp-revised": () => shelled("sc-link", "paths", true, 2),
  // flight-mid is a measure: its line says what it measures, in its scene, machine and runs.
  "flight-mid": () => shelled("cf-flight", "ms", false, 1),
};
