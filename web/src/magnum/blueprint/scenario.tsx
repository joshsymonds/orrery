import type { JSX } from "preact";

import {
  type BlueprintPart,
  type Region,
  RegionDisposition,
  type RegionPath,
  type Sheet,
  type SheetScenario_Node,
} from "../../gen/orrery/v1/blueprint_pb";
import { regionStyle, stateParts, stateWords, tabsOf } from "./marks";
import type { DrawnRegion, Moment, RegionState } from "./model";

// scenario draws a scenario to run: one path on a small map of what talks to what, inside its lines of trust. The zones are
// drawn behind; each node is drawn from its first revision, with the words of each path that starts at it; each path runs
// from its node with its barrier as the moment stands. The start is every probe that gets through, so a path not yet begun is
// drawn open. A part to come hatches its barrier in its colour, a sealed path's is solid in its part's colour, the goal's is
// chalk, and a path with no probe is grey and never sealed.
export function scenario(sheet: Sheet, regions: DrawnRegion[], moment: Moment): JSX.Element {
  const script = sheet.scenario;
  if (script === undefined) {
    throw new Error(`scenario(${sheet.id}): the sheet has no scenario to run`);
  }
  const revision = sheet.revisions.find((r) => r.number === moment.revision);
  if (revision === undefined) {
    throw new Error(`scenario(${sheet.id}): the sheet has no revision ${moment.revision}`);
  }
  const drawn = new Map(regions.map((region) => [region.key, region.state] as const));
  const ways: Way[] = [];
  for (const region of revision.regions) {
    const state = stateOfWay(region, drawn.get(region.key));
    if (state !== null) {
      ways.push(wayOf(region, state));
    }
  }
  const nodes = script.nodes.filter((node) => node.firstRevision <= moment.revision);
  for (const way of ways) {
    if (!nodes.some((node) => node.key === way.path.from)) {
      throw new Error(
        `scenario(${sheet.id}): path ${way.key} starts at node ${way.path.from}, which revision ${moment.revision} does not draw`,
      );
    }
  }
  return (
    <div class="bp-scenario">
      {script.zones.map((zone) => (
        <div
          class="bp-zone"
          style={`left:${zone.x}px;top:${zone.y}px;width:${zone.width}px;height:${zone.height}px`}
        >
          <span class="bp-zone-name">{zone.name}</span>
        </div>
      ))}
      {ways.map((way) => wayView(way, sheet))}
      {nodes.map((node) => nodeView(node, ways.filter((way) => way.path.from === node.key)))}
    </div>
  );
}

// Look is how a path is drawn at a moment: its kind, the classes of its barrier where it has one, the state its colours and its
// parts are read from, and the words its node says of it.
interface Look {
  kind: "open" | "goes" | "varies" | "chalk" | "plan" | "sealed" | "wont" | "unchecked";
  barrier: string | null;
  state: RegionState;
  words: JSX.Element | null;
}

// Way is one path of the sheet as the moment draws it: its region's key, the path itself, and its look.
interface Way {
  key: string;
  path: RegionPath;
  look: Look;
}

// stateOfWay gives the state a path is drawn in, or null where it is not drawn. regionsAt leaves out a path a part has removed,
// and a path not yet begun. Before the start every probe gets through, so a path not yet begun is drawn open, as the start
// draws it; one a part removed is not drawn.
function stateOfWay(region: Region, drawn: RegionState | undefined): RegionState | null {
  if (drawn !== undefined) {
    return drawn;
  }
  return region.disposition === RegionDisposition.GOES ? null : { kind: "atStart" };
}

// wayOf gives the way a path is drawn in, from its region and the state it is in.
function wayOf(region: Region, state: RegionState): Way {
  const path = region.path;
  if (path === undefined) {
    throw new Error(`scenario: region ${region.key} has no path to run`);
  }
  if (path.points.length < 2) {
    throw new Error(`scenario: path ${region.key} has ${path.points.length} points, and a path needs two`);
  }
  return { key: region.key, path, look: lookOf(state, path) };
}

// lookOf gives how a path is drawn in a state. A path with no probe is grey and unchecked whatever its state, and is never
// sealed. Otherwise its barrier is chalk at the goal, hatched while its part is still to come, solid in its part's colour once
// the part has built or landed it, and red where it won't be built.
function lookOf(state: RegionState, path: RegionPath): Look {
  if (path.probe === "") {
    return { kind: "unchecked", barrier: null, state, words: says("unchecked: nothing probes it") };
  }
  switch (state.kind) {
    case "stays":
    case "atStart":
      return { kind: "open", barrier: null, state, words: openSays(path.open) };
    case "goal":
      return { kind: "chalk", barrier: "bp-barrier-chalk", state, words: openSays(path.open) };
    case "goes":
      return { kind: "goes", barrier: null, state, words: stateWords(state) };
    case "varies":
      return { kind: "varies", barrier: null, state, words: stateWords(state) };
    case "toCome":
      return { kind: "plan", barrier: "bp-barrier-plan", state, words: sealSays(state, "still open: to be sealed") };
    case "skeleton":
      return sealedLook(state, "bp-barrier-sealed bp-skeleton");
    case "building":
    case "landed":
      return sealedLook(state, "bp-barrier-sealed");
    case "twoParts":
      return sealedLook(state, "bp-barrier-sealed bp-two-parts");
    case "wontBuild":
      return { kind: "wont", barrier: "bp-barrier-wont", state, words: stateWords(state) };
    case "unchecked":
      return { kind: "wont", barrier: "bp-barrier-wont bp-unchecked", state, words: stateWords(state) };
  }
}

// sealedLook is the look of a path a part has built or landed: its barrier solid in the part's colour, and the words that say
// the probe fails.
function sealedLook(state: RegionState, barrier: string): Look {
  return { kind: "sealed", barrier, state, words: sealSays(state, "sealed: the probe fails") };
}

// says is a line of words a node says of a path.
function says(text: string): JSX.Element {
  return <span class="bp-said-words">{text}</span>;
}

// openSays gives the words of what stays open today, or none where the record gives none.
function openSays(open: string): JSX.Element | null {
  return open === "" ? null : says(open);
}

// sealSays gives the words of a path a part is to seal or has sealed: the part's tab, the words, and each part's title.
function sealSays(state: RegionState, text: string): JSX.Element {
  return (
    <>
      {tabsOf(state)}
      {says(text)}
      {stateParts(state).map((part: BlueprintPart) => (
        <span class="bp-said-part">{part.title}</span>
      ))}
    </>
  );
}

// wayView draws one path: its line from the point the probe starts at, and its barrier at its place, turned at its angle.
function wayView(way: Way, sheet: Sheet): JSX.Element {
  const [from] = way.path.points;
  return (
    <div
      class={`bp-way bp-way-${way.look.kind}`}
      data-key={way.key}
      data-state={way.look.kind}
      data-parts={partNumbers(way.look.state)}
    >
      <svg class="bp-way-line" viewBox={`0 0 ${sheet.width} ${sheet.height}`}>
        <path d={lineOf(way.path)} />
        <circle cx={from.x} cy={from.y} r={4} />
      </svg>
      {way.look.barrier === null ? null : barrierView(way, way.look.barrier)}
    </div>
  );
}

// lineOf gives the path's line through its points, in order.
function lineOf(path: RegionPath): string {
  return path.points.map((point, i) => `${i === 0 ? "M" : "L"}${point.x} ${point.y}`).join(" ");
}

// barrierView draws a path's barrier, a bar of 10 by 32 centred on the barrier's point and turned at the path's angle.
function barrierView(way: Way, classes: string): JSX.Element {
  const bar = way.path.barrier;
  if (bar === undefined) {
    throw new Error(`scenario: path ${way.key} is drawn with a barrier, and has none`);
  }
  const turn = `transform:rotate(${way.path.barrierAngle}deg)`;
  const style = `left:${bar.x - 5}px;top:${bar.y - 16}px;${turn};${regionStyle(way.look.state)}`;
  return <div class={`bp-barrier ${classes}`} style={style} />;
}

// nodeView draws a node at its place, with its label and the words of each path that starts at it.
function nodeView(node: SheetScenario_Node, ways: Way[]): JSX.Element {
  return (
    <div
      class="bp-node"
      data-node={node.key}
      style={`left:${node.x}px;top:${node.y}px;width:${node.width}px;height:${node.height}px`}
    >
      <b class="bp-node-label">{node.label}</b>
      {ways.map((way) => (
        <p class={`bp-said bp-said-${way.look.kind}`} data-said={way.key} style={regionStyle(way.look.state)}>
          {way.look.words}
        </p>
      ))}
    </div>
  );
}

// partNumbers gives the numbers of the parts a state names, in the order it names them.
function partNumbers(state: RegionState): string {
  return stateParts(state)
    .map((part) => part.number)
    .join(" ");
}
