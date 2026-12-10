import type { BlueprintPart, BlueprintRecord, Capture, Region } from "../../gen/orrery/v1/blueprint_pb";
import { CaptureKind, RegionDisposition } from "../../gen/orrery/v1/blueprint_pb";
import type { Column, DrawnRegion, Moment, RegionState } from "./model";

// regionsAt gives each region of a sheet, as the revision the moment shows draws it, with the state it is in at the moment:
// one of the twelve states of INTERACTIONS.md 14.4, read only from the record. The sheet's regions say what happens to each
// region (its disposition, its epics and the capture each first shows its change), the diffs say which captures show a change,
// and the sheet and the parts say whether a capture can build it and whether an epic has landed.
//
// A region is left out where the table gives it no look at the moment: one not yet added, one a part has removed, and one that
// will not be built before the start. Nothing is built before the capture of its batch, and nothing on a sheet nothing
// captures.
export function regionsAt(record: BlueprintRecord, sheetId: string, moment: Moment): DrawnRegion[] {
  const sheet = record.sheets.find((s) => s.id === sheetId);
  if (sheet === undefined) {
    throw new Error(`regionsAt(${record.design}): the design has no sheet ${sheetId}`);
  }
  const revision = sheet.revisions.find((r) => r.number === moment.revision);
  if (revision === undefined) {
    throw new Error(`regionsAt(${record.design}, ${sheetId}): the sheet has no revision ${moment.revision}`);
  }
  const captures = [...record.captures].sort((a, b) => a.ordinal - b.ordinal);
  const column = columnOrdinal(captures, moment.column);
  // A sheet is at the start until an epic's first capture is at or before the column.
  const started = captures.some((c) => c.epic !== "" && c.ordinal <= column);
  const diffed = diffKeys(record);

  // changeOf reads one epic's change to a region: the capture of its own at is its batch, and the diff at that capture must
  // name the region for the epic. The change shows once the column has reached the batch, and is built once the work has.
  const changeOf = (region: Region, epic: string, at: number): Change => {
    const part = partOfEpic(record, epic);
    const batch = captures.filter((c) => c.epic === epic)[at - 1];
    if (batch === undefined || batch.ordinal > column || !diffed.has(changeKey(sheet.id, region.key, epic, batch.ordinal))) {
      return { part, shown: false, built: false, landed: false };
    }
    const built = sheet.captured && batch.ordinal <= moment.reached;
    return { part, shown: true, built, landed: built && landingOf(captures, epic) <= moment.reached };
  };

  const drawn: DrawnRegion[] = [];
  for (const drawnRegion of revision.regions) {
    const region = sheet.regions.find((g) => g.key === drawnRegion.key);
    if (region === undefined) {
      throw new Error(
        `regionsAt(${record.design}, ${sheetId}): revision ${moment.revision} draws region ${drawnRegion.key}, which the sheet does not hold`,
      );
    }
    if (region.at.length !== region.epics.length) {
      throw new Error(
        `regionsAt(${record.design}, ${sheetId}): region ${region.key} names ${region.epics.length} epics and ${region.at.length} captures`,
      );
    }
    const changes = region.epics.map((epic, i) => changeOf(region, epic, region.at[i]));
    const state = stateOf(region, changes, started);
    if (state !== null) {
      drawn.push({
        key: region.key,
        state,
        region: drawnRegion,
        parts: region.epics.map((epic) => partOfEpic(record, epic).number),
      });
    }
  }
  return drawn;
}

// Change is one epic's change to a region, read at a moment.
interface Change {
  part: BlueprintPart;
  // shown: the column has reached the epic's batch for the region, and a diff at that capture names the region for the epic.
  shown: boolean;
  // built: shown, the work has reached the batch, and the sheet is captured.
  built: boolean;
  // landed: built, and the work has reached the epic's landing.
  landed: boolean;
}

// columnOrdinal gives the capture ordinal a column stands at: the start before any capture, a capture's own, a part's last
// capture, and the goal after every capture.
function columnOrdinal(captures: readonly Capture[], column: Column): number {
  switch (column.kind) {
    case "start":
      return 0;
    case "capture":
      return column.ordinal;
    case "part":
      return Math.max(0, ...captures.filter((c) => c.epic === column.epic).map((c) => c.ordinal));
    case "goal":
      return Number.POSITIVE_INFINITY;
  }
}

// stateOf gives a region's state from its disposition and its changes, or null where the table gives it no look.
function stateOf(region: Region, changes: Change[], started: boolean): RegionState | null {
  switch (region.disposition) {
    case RegionDisposition.STAYS:
      return { kind: "stays" };
    case RegionDisposition.VARIES:
      return { kind: "varies" };
    case RegionDisposition.GOES:
      if (changes.some((c) => c.shown)) {
        return null;
      }
      return started ? { kind: "goes", tag: region.goesTo || "goes" } : { kind: "atStart" };
    case RegionDisposition.COMES:
      return started ? addedState(changes) : null;
    case RegionDisposition.WONT_BUILD:
      if (!started) {
        return null;
      }
      return region.unchecked
        ? { kind: "unchecked", why: region.wontBuildWhy, check: region.check }
        : { kind: "wontBuild", why: region.wontBuildWhy, check: region.check };
    default:
      throw new Error(`region ${region.key} has disposition ${region.disposition}, which no look is drawn for`);
  }
}

// addedState gives the state of a region that an epic adds, from the changes shown at the moment. Two parts' changes make the
// changed-by-two state only once both are built, with both numbers; while only one is built, the region takes that part's
// state, and while neither is, it is to come in the older part's colour, since that part builds next. An interface part's
// change is a skeleton from its landing until a later part fills it: while it is only built, it is a wash.
function addedState(changes: Change[]): RegionState {
  const shown = changes.filter((c) => c.shown).sort((a, b) => a.part.number - b.part.number);
  if (shown.length === 0) {
    return { kind: "goal" };
  }
  const fills = shown.filter((c) => !c.part.interface);
  if (fills.length >= 2) {
    const [older, newer] = fills.slice(-2);
    if (older.built && newer.built) {
      return { kind: "twoParts", parts: [older.part, newer.part] };
    }
    const built = [older, newer].find((c) => c.built);
    return built === undefined ? { kind: "toCome", part: older.part } : builtState(built);
  }
  const newest = fills.length === 1 ? fills[0] : shown[shown.length - 1];
  return newest.built ? builtState(newest) : { kind: "toCome", part: newest.part };
}

// builtState gives the state of a change that is built: a skeleton for an interface part landed, a wash while it is being
// built, and solid once its part has landed.
function builtState(change: Change): RegionState {
  if (change.part.interface && change.landed) {
    return { kind: "skeleton", part: change.part };
  }
  return change.landed ? { kind: "landed", part: change.part } : { kind: "building", part: change.part };
}

// landingOf gives the capture ordinal of an epic's landing, or infinity where the record holds none.
function landingOf(captures: readonly Capture[], epic: string): number {
  const landings = captures.filter((c) => c.epic === epic && c.kind === CaptureKind.LANDING).map((c) => c.ordinal);
  return landings.length === 0 ? Number.POSITIVE_INFINITY : Math.max(...landings);
}

// diffKeys gives the key of each change a diff names, by the ordinal of the capture the diff is taken at.
function diffKeys(record: BlueprintRecord): Set<string> {
  const ordinals = new Map(record.captures.map((c) => [c.id, c.ordinal] as const));
  const keys = new Set<string>();
  for (const diff of record.diffs) {
    const ordinal = ordinals.get(diff.capture);
    if (ordinal === undefined) {
      throw new Error(`regionsAt(${record.design}): a diff is taken at capture ${diff.capture}, which the design does not hold`);
    }
    for (const change of diff.changes) {
      for (const epic of change.epics) {
        keys.add(changeKey(diff.sheet, change.region, epic, ordinal));
      }
    }
  }
  return keys;
}

// changeKey names one epic's change to a region of a sheet, as the capture at ordinal shows it.
function changeKey(sheet: string, region: string, epic: string, ordinal: number): string {
  return JSON.stringify([sheet, region, epic, ordinal]);
}

// partOfEpic gives the part of an epic, which every epic a region names must have.
function partOfEpic(record: BlueprintRecord, epic: string): BlueprintPart {
  const part = record.parts.find((p) => p.epic === epic);
  if (part === undefined) {
    throw new Error(`regionsAt(${record.design}): the design has no part for epic ${epic}`);
  }
  return part;
}
