import type { JSX } from "preact";

import type { Sheet } from "../../gen/orrery/v1/blueprint_pb";
import { arriveStyle, regionStyle, stateClass, stateParts, stateWords, styleWith, tabsOf } from "./marks";
import type { DrawnRegion, RegionState } from "./model";

// lines draws the six text kinds: a terminal screen, command output, a request and answer, config, a schema and a code
// shape. Each region is a line of text: + for what comes, − and struck for what goes, and × for what won't be built.
export function lines(sheet: Sheet, regions: DrawnRegion[]): JSX.Element {
  return <div class="bp-lines" style={`width:${sheet.width}px`}>{regions.map((region) => line(region))}</div>;
}

// line draws one region as a line of its text, in the look its state wears.
function line(drawn: DrawnRegion): JSX.Element {
  return (
    <div
      class={`bp-line ${stateClass(drawn.state)}`}
      data-key={drawn.key}
      data-state={drawn.state.kind}
      data-arrive={drawn.arrival?.stage}
      data-parts={stateParts(drawn.state)
        .map((part) => part.number)
        .join(" ")}
      style={styleWith(regionStyle(drawn.state), arriveStyle(drawn.arrival))}
    >
      <span class="bp-sign">{signOf(drawn.state)}</span>
      <code class="bp-text">{drawn.region.text}</code>
      {stateWords(drawn.state)}
      {tabsOf(drawn.state)}
    </div>
  );
}

// signOf gives the mark a line wears beside its text.
function signOf(state: RegionState): string {
  switch (state.kind) {
    case "goes":
      return "−";
    case "wontBuild":
    case "unchecked":
      return "×";
    case "goal":
    case "toCome":
    case "skeleton":
    case "building":
    case "landed":
    case "twoParts":
      return "+";
    default:
      return "";
  }
}
