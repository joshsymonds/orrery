import type { JSX } from "preact";

import type { BlueprintPart, Sheet, SheetMeasure, SheetMeasure_Step } from "../../gen/orrery/v1/blueprint_pb";
import { partVar, stateParts } from "./marks";
import type { DrawnRegion, Moment, RegionState } from "./model";

// The axis is drawn in the sheet's units: its left edge, its top, and its foot, which the sheet's height sets the bottom from.
// The first step's column is centred on firstColumn, and each later column is columnStep to the right of the one before.
const axisLeft = 70;
const axisTop = 38;
const axisFoot = 52;
const axisRightMargin = 20;
const firstColumn = 262;
const columnStep = 118;
const barHalf = 30;
const capHalf = 7;
const histogramUnit = 6;
const tabDrop = 10;
const titleDrop = 30;

// Axis maps a number on the measure's axis to a height in the sheet: the low end at the bottom and the high end at the top. So a
// band at the low end stands at the bottom, which is where less is better.
interface Axis {
  top: number;
  bottom: number;
  right: number;
  at: (value: number) => number;
}

// Shown is a step as the moment shows it: the part that makes it, and the state its region is in.
interface Shown {
  part: BlueprintPart;
  state: RegionState;
}

// measure draws a number to measure: one axis from its low end to its high end, with its ticks and unit. The start is its
// histogram over a stone line at the base, and from the first moment past the start the goal is a chalk dashed band. Each part is
// a step in its colour over its number and title, with a whisker for the spread of its runs, drawn once the moment shows its
// change. A step smaller than its spread is dashed grey and credited to no one; a step away from the band is verdigris and
// hatched; a part still to come is an outline in its colour reaching the band. The value at the moment is the base and every
// built step that is not within noise, in order.
export function measure(sheet: Sheet, regions: DrawnRegion[], moment: Moment): JSX.Element {
  const measured = sheet.measure;
  if (measured === undefined) {
    throw new Error(`measure(${sheet.id}): the sheet has no number to measure`);
  }
  if (!(measured.high > measured.low) || !(measured.tick > 0)) {
    throw new Error(`measure(${sheet.id}): the axis runs from ${measured.low} to ${measured.high} by ${measured.tick}`);
  }
  const axis = axisOf(sheet, measured);
  const edge = measured.lessIsBetter ? measured.bandHigh : measured.bandLow;
  let value = measured.base;
  const steps: JSX.Element[] = [];
  measured.steps.forEach((step, column) => {
    const shown = shownOf(step, regions);
    if (shown === undefined) {
      return;
    }
    const x = firstColumn + column * columnStep;
    if (shown.state.kind === "toCome") {
      steps.push(stillToCome(step, shown, x, value, edge, axis));
      return;
    }
    steps.push(built(step, shown, x, value, measured, axis));
    if (!isNoise(step)) {
      value += step.delta;
    }
  });
  return (
    <svg
      class="bp-measure"
      width={sheet.width}
      height={sheet.height}
      viewBox={`0 0 ${sheet.width} ${sheet.height}`}
      data-top={axis.top}
      data-bottom={axis.bottom}
    >
      <defs>
        <pattern
          id="bp-measure-hatch"
          class="bp-measure-hatch"
          width={7}
          height={7}
          patternUnits="userSpaceOnUse"
          patternTransform="rotate(45)"
        >
          <rect width={3} height={7} />
        </pattern>
      </defs>
      <path class="bp-measure-axis" d={`M${axisLeft} ${axis.top}V${axis.bottom}`} />
      <text class="bp-measure-unit" x={axisLeft - 8} y={axis.top - 14}>
        {measured.unit}
      </text>
      {ticksOf(measured, axis)}
      {moment.column.kind === "start" ? null : bandOf(measured, axis)}
      {todayOf(measured, axis)}
      {steps}
      {nowOf(measured, axis, value)}
    </svg>
  );
}

// axisOf gives the axis of a sheet's measure, its top and foot in the sheet's units.
function axisOf(sheet: Sheet, measured: SheetMeasure): Axis {
  const top = axisTop;
  const bottom = sheet.height - axisFoot;
  const right = sheet.width - axisRightMargin;
  const span = measured.high - measured.low;
  return { top, bottom, right, at: (value) => bottom - ((value - measured.low) / span) * (bottom - top) };
}

// ticksOf draws the axis's ticks, from its low end to its high end in steps of its tick, each labelled in the record's decimals.
function ticksOf(measured: SheetMeasure, axis: Axis): JSX.Element[] {
  const count = Math.round((measured.high - measured.low) / measured.tick);
  return Array.from({ length: count + 1 }, (_, i) => {
    const value = measured.low + i * measured.tick;
    return (
      <g class="bp-measure-tick">
        <path d={`M${axisLeft} ${axis.at(value)}H${axis.right}`} />
        <text x={axisLeft - 8} y={axis.at(value) + 4}>
          {value.toFixed(measured.decimals)}
        </text>
      </g>
    );
  });
}

// bandOf draws the goal: a chalk dashed band from its low end to its high end, with what it is in a line at its top.
function bandOf(measured: SheetMeasure, axis: Axis): JSX.Element {
  const top = axis.at(measured.bandHigh);
  const foot = axis.at(measured.bandLow);
  return (
    <g class="bp-measure-band" data-low={measured.bandLow} data-high={measured.bandHigh}>
      <rect x={axisLeft} y={top} width={axis.right - axisLeft} height={foot - top} />
      <text x={axisLeft + 10} y={top + 18}>
        {measured.bandSay}
      </text>
    </g>
  );
}

// todayOf draws the start: the histogram of the runs today, and the stone line at the base, with what the base is in a line.
function todayOf(measured: SheetMeasure, axis: Axis): JSX.Element {
  const above = measured.lessIsBetter ? -7 : 17;
  return (
    <g class="bp-measure-today">
      {measured.histogram.map((bin) => {
        const top = axis.at(bin.value + measured.bin / 2);
        const foot = axis.at(bin.value - measured.bin / 2);
        return (
          <rect
            class="bp-measure-bin"
            data-value={bin.value}
            data-count={bin.count}
            x={axisLeft + 6}
            y={top}
            width={bin.count * histogramUnit}
            height={Math.max(1, foot - top - 1)}
          />
        );
      })}
      <path class="bp-measure-base" d={`M${axisLeft} ${axis.at(measured.base)}H${axis.right}`} />
      <text x={axis.right - 8} y={axis.at(measured.base) + above}>
        today: {measured.base.toFixed(measured.decimals)} {measured.unit}
        {measured.baseSay === "" ? "" : ` · ${measured.baseSay}`}
      </text>
    </g>
  );
}

// nowOf draws the value at the moment: a line across the axis after the last column, and the value on it.
function nowOf(measured: SheetMeasure, axis: Axis, value: number): JSX.Element {
  const above = measured.lessIsBetter ? 17 : -7;
  return (
    <g class="bp-measure-now">
      <path d={`M${firstColumn + measured.steps.length * columnStep - 80} ${axis.at(value)}H${axis.right}`} />
      <text x={axis.right - 8} y={axis.at(value) + above}>
        at this moment: {value.toFixed(measured.decimals)} {measured.unit}
      </text>
    </g>
  );
}

// shownOf finds the part a step is drawn for at the moment, and the state its region is in. A state names its part, so a step is
// drawn where a region's state names the part of its epic. A moment before a part's batch draws the region as the goal, which
// names no part, so that part's step is not drawn yet: its title is not in the regions.
function shownOf(step: SheetMeasure_Step, regions: DrawnRegion[]): Shown | undefined {
  for (const drawn of regions) {
    const part = stateParts(drawn.state).find((named) => named.epic === step.epic);
    if (part !== undefined) {
      return { part, state: drawn.state };
    }
  }
  return undefined;
}

// isNoise says whether a step is smaller than its spread: it is dashed grey, credited to no one, and does not move the line.
function isNoise(step: SheetMeasure_Step): boolean {
  return Math.abs(step.delta) < step.spread;
}

// built draws a step whose part the moment shows as built, from the value before it to the value after it. Within noise it is
// dashed grey; away from the band it is verdigris and hatched; otherwise it is in the part's colour, washed while the part is
// being built and solid once it has landed.
function built(
  step: SheetMeasure_Step,
  shown: Shown,
  x: number,
  from: number,
  measured: SheetMeasure,
  axis: Axis,
): JSX.Element {
  const to = from + step.delta;
  const noise = isNoise(step);
  const back = !noise && (measured.lessIsBetter ? step.delta > 0 : step.delta < 0);
  const look = noise ? "within-noise" : back ? "step-back" : shown.state.kind === "building" ? "building" : "landed";
  const top = Math.min(axis.at(from), axis.at(to));
  const height = Math.max(2, Math.abs(axis.at(from) - axis.at(to)));
  const whiskerTop = axis.at(to + step.spread);
  const whiskerFoot = axis.at(to - step.spread);
  const labelY = Math.min(top, whiskerTop) - 8;
  return (
    <g
      class={`bp-measure-step bp-measure-${look}`}
      data-step={step.epic}
      data-part={shown.part.number}
      data-look={look}
      style={`--t: ${partVar(shown.part)}`}
    >
      <path class="bp-measure-join" d={`M${x - columnStep + barHalf} ${axis.at(from)}H${x - barHalf}`} />
      <rect class="bp-measure-bar" x={x - barHalf} y={top} width={2 * barHalf} height={height} />
      {back ? <rect class="bp-measure-tarn" x={x - barHalf} y={top} width={2 * barHalf} height={height} /> : null}
      <path
        class="bp-measure-whisker"
        d={`M${x} ${whiskerTop}V${whiskerFoot}M${x - capHalf} ${whiskerTop}h${2 * capHalf}M${x - capHalf} ${whiskerFoot}h${2 * capHalf}`}
      />
      <text class="bp-measure-value" x={x} y={labelY}>
        {noise ? "within noise" : formatDelta(step.delta, measured.decimals)}
      </text>
      {noise ? <text class="bp-measure-note" x={x} y={labelY - 15}>credited to no one</text> : null}
      {back ? <text class="bp-measure-note" x={x} y={labelY - 15}>a step back</text> : null}
      {tabOf(shown.part, false, axis.bottom, x)}
      {titleOf(shown.part, x, axis.bottom)}
    </g>
  );
}

// stillToCome draws a part still to come: an outline in its colour from the value before it to the band.
function stillToCome(
  step: SheetMeasure_Step,
  shown: Shown,
  x: number,
  from: number,
  edge: number,
  axis: Axis,
): JSX.Element {
  const top = Math.min(axis.at(from), axis.at(edge));
  const height = Math.max(2, Math.abs(axis.at(from) - axis.at(edge)));
  return (
    <g
      class="bp-measure-step bp-measure-still-to-come"
      data-step={step.epic}
      data-part={shown.part.number}
      data-look="still-to-come"
      style={`--t: ${partVar(shown.part)}`}
    >
      <rect class="bp-measure-bar" x={x - barHalf} y={top} width={2 * barHalf} height={height} />
      <text class="bp-measure-value" x={x} y={top - 8}>
        still to come
      </text>
      {tabOf(shown.part, true, axis.bottom, x)}
      {titleOf(shown.part, x, axis.bottom)}
    </g>
  );
}

// formatDelta gives a step's change with its sign, in the record's decimals.
function formatDelta(delta: number, decimals: number): string {
  return `${delta < 0 ? "−" : "+"}${Math.abs(delta).toFixed(decimals)}`;
}

// tabOf stands a part's number under its column, filled in its colour, or outlined while the part is still to come.
function tabOf(part: BlueprintPart, toCome: boolean, bottom: number, x: number): JSX.Element {
  return (
    <g class={toCome ? "bp-measure-tab bp-measure-tab-plan" : "bp-measure-tab"} transform={`translate(${x} ${bottom + tabDrop})`}>
      <rect x={-6.5} y={-6.5} width={13} height={13} rx={2} />
      <text y={3.6}>{part.number}</text>
    </g>
  );
}

// titleOf gives a part's title under its column, in two lines: the words split as near the middle as they go.
function titleOf(part: BlueprintPart, x: number, bottom: number): JSX.Element {
  const words = part.title.split(" ");
  const half = Math.ceil(words.length / 2);
  return (
    <text class="bp-measure-title">
      <tspan x={x} y={bottom + titleDrop}>
        {words.slice(0, half).join(" ")}
      </tspan>
      <tspan x={x} y={bottom + titleDrop + 14}>
        {words.slice(half).join(" ")}
      </tspan>
    </text>
  );
}
