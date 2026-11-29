// Meter: one stat drawn as a meter, its name, its bar and its value. A host's stats, a host's load and memory, and a
// contract's length draw it alike, so it lives apart from the strip that holds the stats.

import type { JSX } from "preact";

// MeterStat is what a meter draws: its name, its value as text, its percent when it has one, and its level.
export interface MeterStat {
  label: string;
  value: string;
  percent?: number;
  level: string;
}

// Meter draws one stat: its name, its bar, and its value, in the series it is given and at its level. The bar is filled to
// its percent; a stat with no percent draws an empty bar line. title, when given, is what a pointer resting on the meter
// reads: what it counts and how its levels are set.
export function Meter({ stat, series, title }: { stat: MeterStat; series: number; title?: string }): JSX.Element {
  return (
    <span class={`meter series-${series} level-${stat.level}`} title={title}>
      <span class="name">{stat.label}</span>
      <span class="bar">{stat.percent !== undefined && <i style={{ width: `${stat.percent}%` }} />}</span>
      <span class="value">{stat.value}</span>
    </span>
  );
}
