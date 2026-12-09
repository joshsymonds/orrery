import type { JSX } from "preact";

import type { BlueprintRecord, Sheet } from "../../gen/orrery/v1/blueprint_pb";
import type { DrawnPin, Moment, PinStanding } from "./model";
import { type Anchor, anchorOf, pinTip, regionNamed } from "./pinstate";

// A large pin is 34 px, and 22 px where its sheet is drawn under this fraction of its size; a small pin is 22 px. The sizes are
// the pin-large and pin-small classes' in blueprint.css. A balloon's centre stands no further from the sheet's right edge than
// half a large balloon, so that the balloon never runs past it.
const LARGE_SCALE = 0.8;
const HALF_LARGE_PX = 17;

// The marks a verdict puts on a balloon: a tick for holds, a cross for fails, and a question mark where the judge could not tell.
const MARKS = {
  holds: "M-4 0l3 3 5-6",
  fails: "M-3.5 -3.5l7 7M3.5 -3.5l-7 7",
  undetermined: "M-2.4 -2.2a2.5 2.5 0 1 1 3.6 2.2c-.8.5-1.2.9-1.2 1.8M0 4.6v.2",
};

export interface PinsProps {
  record: BlueprintRecord;
  sheet: Sheet;
  moment: Moment;
  // The pins drawn at the moment, in reading order, as pinsAt gives them: each is numbered from 1 by its place.
  pins: DrawnPin[];
  // The sheet's scale in its room: 1.0 is the sheet drawn at its own size.
  scale: number;
  // The epic whose part is opened, or null. A pin of another epic is a quarter as bright.
  openedPart: string | null;
  // The number of the pin picked on the sheet, or null.
  picked: number | null;
  // Where a region drawn from text stands on the sheet, by region key. A region with a place or a figure's label stands there,
  // and the drawing that draws a region from text gives its anchor here.
  anchors?: ReadonlyMap<string, Anchor>;
}

// Pins draws the pins of a sheet, each a numbered balloon on its region. A balloon is drawn at its own size, not the sheet's
// scale, and so are the words under the sheet. A pin whose region has no anchor, as every pin on a region drawn from text has,
// is listed under the drawing, after the placed pins, with its number in reading order.
export function Pins({ record, sheet, moment, pins, scale, openedPart, picked, anchors }: PinsProps): JSX.Element {
  const numbered = pins.map((drawn, i) => ({ drawn, number: i + 1, at: anchorFor(sheet, drawn, anchors) }));
  const balloon = ({ drawn, number, at }: (typeof numbered)[number]) => {
    const size = drawn.pin.large && scale >= LARGE_SCALE ? "pin-large" : "pin-small";
    const { look, mark } = lookOf(drawn.standing);
    const classes = [
      "pin",
      size,
      `pin-${look}`,
      number === picked ? "pin-picked" : "",
      openedPart !== null && drawn.pin.epic !== openedPart ? "pin-dim" : "",
    ]
      .filter((c) => c !== "")
      .join(" ");
    // A balloon with no anchor is listed in the flow under the drawing, so it takes no place of its own.
    const style =
      at === undefined
        ? undefined
        : { left: `${Math.min(at.x * scale, sheet.width * scale - HALF_LARGE_PX)}px`, top: `${at.y * scale}px` };
    return (
      <span
        key={number}
        class={classes}
        data-pin={number}
        data-standing={drawn.standing.kind}
        title={pinTip(record, sheet.id, moment, drawn)}
        style={style}
      >
        <b>{number}</b>
        {mark === null ? null : (
          <svg viewBox="-8 -8 16 16" aria-hidden="true">
            <path d={mark} />
          </svg>
        )}
      </span>
    );
  };
  return (
    <>
      <div class="pins" data-sheet={sheet.id}>
        {numbered.filter((n) => n.at !== undefined).map(balloon)}
      </div>
      {numbered.some((n) => n.at === undefined) && (
        <div class="pins-unplaced" data-sheet={sheet.id}>
          {numbered.filter((n) => n.at === undefined).map(balloon)}
        </div>
      )}
    </>
  );
}

// anchorFor gives where a pin stands: its anchor from the drawing when it has one, else its region's place or label. A region
// with neither has no anchor, and its pin is listed under the drawing.
function anchorFor(sheet: Sheet, drawn: DrawnPin, anchors: ReadonlyMap<string, Anchor> | undefined): Anchor | undefined {
  const region = regionNamed(sheet, drawn.pin.region);
  return anchors?.get(region.key) ?? anchorOf(region);
}

// lookOf gives a pin's look from its standing: no ruling and a sheet nothing captures are the brass outline, holds is gold with
// a tick, fails is pewter and dashed with a cross, and undetermined is dotted with a question mark.
function lookOf(standing: PinStanding): { look: string; mark: string | null } {
  switch (standing.kind) {
    case "holds":
      return { look: "holds", mark: MARKS.holds };
    case "fails":
      return { look: "fails", mark: MARKS.fails };
    case "undetermined":
      return { look: "undetermined", mark: MARKS.undetermined };
    case "none":
    case "cannotJudge":
      return { look: "none", mark: null };
  }
}
