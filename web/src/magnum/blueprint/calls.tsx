import type { JSX } from "preact";

import type { Sheet } from "../../gen/orrery/v1/blueprint_pb";
import { regionStyle, stateClass, stateParts, stateWords, tabsOf } from "./marks";
import type { DrawnRegion } from "./model";

// The geometry of a who-calls-whom sheet, in the sheet's units. The lanes run down from their names, which hang at the top,
// and the calls run one under another from firstRow, each step apart. A call's box is boxH tall with its arrow on the line
// labelH down, its words above the line, and the tab of its part beyond its tail.
const laneMargin = 110;
const laneNamesTop = 10;
const laneTop = 46;
const laneFoot = 14;
const firstRow = 66;
const minRow = 26;
const rowFoot = 16;
const boxH = 30;
const labelH = 18;
const boxPad = 30;
const headLen = 9;
const loopLen = 22;
const tabGap = 12;

// calls draws who calls whom: each region is one call, an arrow from the lane it starts in to the lane it ends in, with its
// words above it and the number of its part at its tail. A call from a lane to the same lane is a hook that comes back to it.
export function calls(sheet: Sheet, regions: DrawnRegion[]): JSX.Element {
  const step = regions.length === 0 ? minRow : Math.max(minRow, (sheet.height - firstRow - rowFoot) / regions.length);
  return (
    <div class="bp-calls" style={`width:${sheet.width}px;height:${sheet.height}px`}>
      {sheet.lanes.map((_, i) => laneLine(sheet, i))}
      {sheet.lanes.map((name, i) => laneHead(sheet, name, i))}
      {regions.map((drawn, i) => call(sheet, drawn, firstRow + i * step))}
    </div>
  );
}

// laneX gives the x of a lane's line, in the sheet's units. The lanes share the width between the two margins.
function laneX(sheet: Sheet, lane: number): number {
  const count = sheet.lanes.length;
  if (lane < 0 || lane >= count) {
    throw new Error(`calls(${sheet.id}): a call is in lane ${lane}, and the sheet has ${count} lanes`);
  }
  if (count === 1) {
    return sheet.width / 2;
  }
  return laneMargin + (lane * (sheet.width - 2 * laneMargin)) / (count - 1);
}

// laneLine draws one lane's line from under its name to the foot of the sheet.
function laneLine(sheet: Sheet, lane: number): JSX.Element {
  return (
    <div
      class="bp-lane-line"
      data-lane={lane}
      style={`left:${laneX(sheet, lane)}px;top:${laneTop}px;height:${sheet.height - laneTop - laneFoot}px`}
    />
  );
}

// laneHead draws one lane's name, centred on its line.
function laneHead(sheet: Sheet, name: string, lane: number): JSX.Element {
  return (
    <div class="bp-lane-head" data-lane={lane} style={`left:${laneX(sheet, lane)}px;top:${laneNamesTop}px`}>
      {name}
    </div>
  );
}

// call draws one call at the row y: its box spans from its tail's lane to its head's, with the arrow across it, its words over
// the arrow, and its part's tab at the tail.
function call(sheet: Sheet, drawn: DrawnRegion, y: number): JSX.Element {
  const { region, state } = drawn;
  const x0 = laneX(sheet, region.fromLane);
  const x1 = laneX(sheet, region.toLane);
  const dir = x1 < x0 ? -1 : 1;
  const left = Math.min(x0, x1) - boxPad;
  const width = Math.abs(x1 - x0) + 2 * boxPad;
  const tail = x0 - left;
  const { shaft, head } = arrowOf(tail, x1 - left, dir);
  const parts = stateParts(state);
  return (
    <div
      class={`bp-call ${stateClass(state)}`}
      data-key={drawn.key}
      data-state={state.kind}
      data-parts={parts.map((part) => part.number).join(" ")}
      data-from={region.fromLane}
      data-to={region.toLane}
      style={`left:${left}px;top:${y - labelH}px;width:${width}px;height:${boxH}px;${regionStyle(state)}`}
    >
      <svg class="bp-call-arrow" width={width} height={boxH} viewBox={`0 0 ${width} ${boxH}`} aria-hidden="true">
        <path class="bp-shaft" d={shaft} />
        <path class="bp-head" d={head} />
        {state.kind === "twoParts" ? <path class="bp-stripe" d={shaft} /> : null}
        {state.kind === "skeleton" ? <path class="bp-hollow" d={shaft} /> : null}
      </svg>
      <span class="bp-call-say">
        <span class="bp-call-text">{region.text}</span>
        {stateWords(state)}
      </span>
      {parts.length === 0 ? null : (
        <span class="bp-call-tail" style={`left:${tail - dir * tabGap}px;top:${labelH}px`}>
          {tabsOf(state)}
        </span>
      )}
    </div>
  );
}

// arrowOf gives the shaft and the head of an arrow whose tail is at x0 and whose head is at x1, in a box's units, on the arrow's
// line. An arrow to its own lane is a hook: out to the right, and back to the lane.
function arrowOf(x0: number, x1: number, dir: number): { shaft: string; head: string } {
  const y = labelH;
  if (x0 !== x1) {
    const end = x1 - dir * headLen;
    return {
      shaft: `M${x0} ${y}H${end}`,
      head: `M${end} ${y - 5}L${x1} ${y}L${end} ${y + 5}`,
    };
  }
  const back = y + 6;
  return {
    shaft: `M${x0} ${y - 6}H${x0 + loopLen}V${back}H${x0 + headLen}`,
    head: `M${x0 + headLen} ${back - 5}L${x0} ${back}L${x0 + headLen} ${back + 5}`,
  };
}
