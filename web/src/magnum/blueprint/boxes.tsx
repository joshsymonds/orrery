import type { JSX } from "preact";

import type { Sheet } from "../../gen/orrery/v1/blueprint_pb";
import { arriveStyle, regionStyle, stateClass, stateParts, stateWords, styleWith, tabsOf } from "./marks";
import type { DrawnRegion } from "./model";

// boxes draws a web page or a phone screen: each region as a box at its place, with the page's own words, in the look its
// state wears. A phone's screen is drawn inside a phone's frame.
export function boxes(sheet: Sheet, regions: DrawnRegion[]): JSX.Element {
  const drawn = regions.map((region) => box(region));
  if (sheet.kind !== "phone") {
    return <div class="bp-boxes">{drawn}</div>;
  }
  return (
    <div class="bp-phone" data-frame="phone">
      <div class="bp-phone-screen">{drawn}</div>
    </div>
  );
}

// box draws one region as a box at its place.
function box(drawn: DrawnRegion): JSX.Element {
  const place = drawn.region.place;
  if (place === undefined) {
    throw new Error(`boxes: region ${drawn.key} has no place to draw its box at`);
  }
  const style = `left:${place.x}px;top:${place.y}px;width:${place.width}px;height:${place.height}px;${regionStyle(drawn.state)}`;
  return (
    <div
      class={`bp-region ${stateClass(drawn.state)}`}
      data-key={drawn.key}
      data-state={drawn.state.kind}
      data-arrive={drawn.arrival?.stage}
      data-parts={stateParts(drawn.state)
        .map((part) => part.number)
        .join(" ")}
      style={styleWith(style, arriveStyle(drawn.arrival))}
    >
      <div class="bp-in">{drawn.region.words}</div>
      {stateWords(drawn.state)}
      {tabsOf(drawn.state)}
    </div>
  );
}
