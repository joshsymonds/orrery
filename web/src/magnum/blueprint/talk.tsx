import type { JSX } from "preact";

import type { Sheet } from "../../gen/orrery/v1/blueprint_pb";
import { regionStyle, stateClass, stateParts, stateWords, tabsOf } from "./marks";
import type { DrawnRegion } from "./model";

// talk draws a conversation: each region is one turn, in the order its revision draws them, with who speaks on its first line
// and what is said under it. A speaker in lower case is a tool the conversation reads, and its turn is a mono line: a person's
// name is capitalised, and a tool's is not.
export function talk(sheet: Sheet, regions: DrawnRegion[]): JSX.Element {
  return (
    <div class="bp-talk" style={`width:${sheet.width}px`}>
      {regions.map((drawn) => turn(drawn))}
    </div>
  );
}

// isTool reports whether a speaker is a tool the conversation reads with, which is named in lower case.
function isTool(speaker: string): boolean {
  return /^[a-z]/.test(speaker);
}

// turn draws one turn: who speaks, and what is said, in the look its state wears. A tool's words are a mono line.
function turn(drawn: DrawnRegion): JSX.Element {
  const { region, state } = drawn;
  const tool = isTool(region.speaker);
  return (
    <div
      class={`bp-turn ${stateClass(state)}${tool ? " bp-tool" : ""}`}
      data-key={drawn.key}
      data-state={state.kind}
      data-parts={stateParts(state)
        .map((part) => part.number)
        .join(" ")}
      style={regionStyle(state)}
    >
      <i class="bp-who">{region.speaker}</i>
      {tool ? <code class="bp-said">{region.text}</code> : <p class="bp-said">{region.text}</p>}
      {stateWords(state)}
      {tabsOf(state)}
    </div>
  );
}
