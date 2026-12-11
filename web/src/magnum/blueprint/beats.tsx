import type { JSX } from "preact";

import type { Sheet } from "../../gen/orrery/v1/blueprint_pb";
import { regionStyle, stateClass, stateParts, stateWords, tabsOf } from "./marks";
import type { DrawnRegion } from "./model";

// The geometry of a fault sheet, in the sheet's units: the lanes' names stand in a column at the left, each lane a row of laneH,
// and the steps run across from nameWidth to the right edge.
const nameWidth = 150;
const edge = 20;
const laneTop = 14;
const laneH = 44;

// beats draws a fault, step by step: each region is one beat in its lane, at its first step and across its span, in steps and not
// seconds. The first lane is the fault itself, and it is drawn white.
export function beats(sheet: Sheet, regions: DrawnRegion[]): JSX.Element {
  if (sheet.columns < 1) {
    throw new Error(`beats(${sheet.id}): a fault sheet shows no steps, and its beats have no place`);
  }
  const stepWidth = (sheet.width - nameWidth - edge) / sheet.columns;
  return (
    <div class="bp-beats" style={`width:${sheet.width}px;height:${sheet.height}px`}>
      {sheet.lanes.map((name, i) => (
        <div
          class={`bp-beat-lane${i === 0 ? " bp-fault-lane" : ""}`}
          data-lane={i}
          style={`top:${laneTop + i * laneH}px;height:${laneH - 6}px`}
        >
          <b>{name}</b>
        </div>
      ))}
      {regions.map((drawn) => beat(sheet, drawn, stepWidth))}
    </div>
  );
}

// beat draws one region as a beat in its lane, at its step and across its span, in the look its state wears.
function beat(sheet: Sheet, drawn: DrawnRegion, stepWidth: number): JSX.Element {
  const { region, state } = drawn;
  if (region.lane < 0 || region.lane >= sheet.lanes.length) {
    throw new Error(`beats(${sheet.id}): region ${drawn.key} is in lane ${region.lane}, and the sheet has ${sheet.lanes.length} lanes`);
  }
  const fault = region.lane === 0;
  return (
    <div
      class={`bp-region bp-beat ${stateClass(state)}${fault ? " bp-fault-beat" : ""}`}
      data-key={drawn.key}
      data-state={state.kind}
      data-parts={stateParts(state)
        .map((part) => part.number)
        .join(" ")}
      data-lane={region.lane}
      data-step={region.step}
      data-span={region.span}
      style={`left:${nameWidth + region.step * stepWidth + 3}px;top:${laneTop + region.lane * laneH}px;` +
        `width:${region.span * stepWidth - 6}px;height:${laneH - 6}px;${regionStyle(state)}`}
    >
      <div class="bp-in">{region.text}</div>
      {stateWords(state)}
      {tabsOf(state)}
    </div>
  );
}
