import type { JSX } from "preact";

import type { BlueprintPart, BlueprintRecord, Sheet } from "../../gen/orrery/v1/blueprint_pb";
import type { DrawnRegion, Moment } from "./model";
import { pinsAt, regionTip, releaseMerged, titleBlock } from "./pinstate";

export interface TitleBlockProps {
  record: BlueprintRecord;
  sheet: Sheet;
  // The sheet's regions as regionsAt draws them at the moment. The title block says the ones that won't be built and the ones
  // two parts changed.
  regions: DrawnRegion[];
  moment: Moment;
}

// TitleBlock draws the title block under a sheet, at full size at every scale: the lines the sheet's pins share, then each
// pin's words and its line, then each region that won't be built and each region two parts changed.
export function TitleBlock({ record, sheet, regions, moment }: TitleBlockProps): JSX.Element {
  const pins = pinsAt(record, sheet.id, moment);
  const lines = titleBlock(record, sheet.id, moment);
  return (
    <div class="titleblock" data-sheet={sheet.id}>
      {lines
        .filter((line) => line.pins.length > 1)
        .map((line) => (
          <p class="tb-shared">{line.text}</p>
        ))}
      {pins.map((drawn, i) => {
        const number = i + 1;
        const large = drawn.pin.large;
        const own = lines.find((line) => line.pins.length === 1 && line.pins[0] === number);
        return (
          <div class="tb-pin" data-pin={number}>
            <span class="tb-no">{number}</span>
            <strong class={large ? "tb-large" : "tb-small"}>{drawn.pin.words}</strong>
            {own === undefined ? null : <em>{own.text}</em>}
          </div>
        );
      })}
      {regions.map((drawn) => regionNote(record, sheet, drawn, moment))}
    </div>
  );
}

// regionNote draws the title block's line for a region that won't be built, or that two parts changed, and nothing for any other.
function regionNote(record: BlueprintRecord, sheet: Sheet, drawn: DrawnRegion, moment: Moment): JSX.Element | null {
  const { state } = drawn;
  switch (state.kind) {
    case "wontBuild":
      return (
        <p class="tb-wont" data-region={drawn.key}>
          <i class="tb-swatch tb-hatch" />
          <strong>Won't be built</strong>
          <em>
            {state.why}
            <i>{state.check}</i>
          </em>
        </p>
      );
    case "unchecked":
      return (
        <p class="tb-wont" data-region={drawn.key}>
          <i class="tb-swatch tb-hatch tb-unchecked" />
          <strong>Won't be built</strong>
          <em>
            {state.why}
            <i>{drawn.region.check}</i>
          </em>
        </p>
      );
    case "twoParts": {
      const merged = releaseMerged(record, sheet.id, drawn.key, moment);
      const titles = state.parts.map((part) => part.title).join(", then ");
      return (
        <p class="tb-twice" data-region={drawn.key} title={regionTip(record, drawn, moment)}>
          <i class="tb-swatch" style={{ background: stripes(state.parts) }} />
          <strong>Changed in turn</strong>
          <em>
            {titles}.{merged ? " The release merged them." : ""}
          </em>
        </p>
      );
    }
    default:
      return null;
  }
}

// pigment is a part's pigment, by its start order: the six pigments in order, then round again. It is partInk's rule for the
// pigment, which the title block draws its stripes with until partInk is filled; the stripes take the token, not a colour.
function pigment(part: BlueprintPart): string {
  return `var(--o-blueprint-pigment-${((part.number - 1) % 6) + 1})`;
}

// stripes is the two parts' colours under stripes of 9 px each, in the order the parts were made.
function stripes(parts: BlueprintPart[]): string {
  const bands = parts.map((part, i) => `${pigment(part)} ${i * 9}px ${(i + 1) * 9}px`);
  return `repeating-linear-gradient(135deg, ${bands.join(", ")})`;
}
