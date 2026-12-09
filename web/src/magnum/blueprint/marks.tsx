import type { JSX } from "preact";

import type { BlueprintPart } from "../../gen/orrery/v1/blueprint_pb";
import { type Arrival, inkOf, type RegionState } from "./model";

// The marks boxes and lines share: the class a region wears for its state, its words, and the tab that stands its part's
// number on the part's colour. The look itself is in blueprint.css.

// classOf names the look of each state, the class a region wears for it.
const classOf: Readonly<Record<RegionState["kind"], string>> = {
  stays: "stays",
  atStart: "at-start",
  goes: "goes",
  goal: "goal",
  toCome: "to-come",
  skeleton: "skeleton",
  building: "building",
  landed: "landed",
  twoParts: "two-parts",
  varies: "varies",
  wontBuild: "wont",
  unchecked: "unchecked",
};

// stateParts gives the parts a state names, in the order it names them.
export function stateParts(state: RegionState): BlueprintPart[] {
  switch (state.kind) {
    case "toCome":
    case "skeleton":
    case "building":
    case "landed":
      return [state.part];
    case "twoParts":
      return [...state.parts];
    default:
      return [];
  }
}

// stateClass gives the classes a region wears for its state: its look, and stippled where a part's colour is.
export function stateClass(state: RegionState): string {
  const stippled = stateParts(state).some((part) => inkOf(part).stippled);
  return `bp-${classOf[state.kind]}${stippled ? " bp-stippled" : ""}`;
}

// partVar is the CSS colour of a part: its pigment, of the six in start order.
export function partVar(part: BlueprintPart): string {
  return `var(--o-blueprint-pigment-${inkOf(part).pigment + 1})`;
}

// regionStyle gives the colours a region is drawn in, in CSS custom properties: --t for its part, and --t2 for a second part
// whose colour stripes it.
export function regionStyle(state: RegionState): string {
  const [first, second] = stateParts(state);
  if (first === undefined) {
    return "";
  }
  return second === undefined ? `--t: ${partVar(first)}` : `--t: ${partVar(first)};--t2: ${partVar(second)}`;
}

// arriveStyle gives the custom properties an arriving region is drawn with: how far its arrival has come, as a percentage of its
// width, and the colour a fill takes. The look of each stage, a fill's white edge among it, is in blueprint.css, keyed on the
// region's data-arrive. A region with no arrival has none, so the style a region without one is drawn with is unchanged.
export function arriveStyle(arrival: Arrival | undefined): string {
  if (arrival === undefined) {
    return "";
  }
  return [`--arrive-at: ${arrival.progress * 100}%`, `--arrive-part: ${partVar(arrival.part)}`].join("; ");
}

// styleWith joins a region's style with the style it gets from its arrival, each in turn, leaving out one that is empty.
export function styleWith(style: string, arriving: string): string {
  return [style, arriving].filter((declarations) => declarations !== "").join("; ");
}

// stateWords gives the words a state writes on its region: the tag of what goes, the note of what varies between captures,
// and for what won't be built, WON'T BE BUILT with why and how it is checked. Other states write none.
export function stateWords(state: RegionState): JSX.Element | null {
  switch (state.kind) {
    case "goes":
      return <em class="bp-tag">{state.tag}</em>;
    case "varies":
      return <em class="bp-tag">varies between captures</em>;
    case "wontBuild":
    case "unchecked":
      return (
        <span class="bp-wont-words">
          <b>WON'T BE BUILT</b>
          {state.why === "" ? null : <span class="bp-why">{state.why}</span>}
          {state.check === "" ? null : <i class="bp-check">{state.check}</i>}
        </span>
      );
    default:
      return null;
  }
}

// tabsOf gives the tabs that stand each part's number on its colour: outlined for a part still to come, filled otherwise.
export function tabsOf(state: RegionState): JSX.Element | null {
  const parts = stateParts(state);
  if (parts.length === 0) {
    return null;
  }
  const toCome = state.kind === "toCome";
  return (
    <span class="bp-tabs">
      {parts.map((part) => (
        <span class={toCome ? "bp-tab bp-tab-plan" : "bp-tab"} data-part={part.number} style={`--t: ${partVar(part)}`}>
          {part.number}
        </span>
      ))}
    </span>
  );
}
