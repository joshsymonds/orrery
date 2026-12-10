import {
  type BlueprintPart,
  type BlueprintPin,
  type BlueprintRecord,
  type Capture,
  CaptureKind,
  type Diff,
  type Region,
  type Sheet,
  VerdictOutcome,
} from "../../gen/orrery/v1/blueprint_pb";
import type { Column, DrawnPin, DrawnRegion, Moment, PinStanding, TitleLine } from "./model";

// A pin stands on its region, and a region is read at its place. The pins of a sheet are numbered in reading order: rows of
// this many units from the top, and left to right within a row.
const ROW = 36;

// A pin's words and its ruling are read at a moment, from the record. A pin's number on its sheet is its place in reading
// order among the pins drawn at the moment, so pinsAt gives the pins in that order and the number of the first is 1.

// Anchor is a point on a sheet, in its own units: where a region's pin stands.
export interface Anchor {
  x: number;
  y: number;
}

// Judgement is what a pin says of its standing at a moment: its ruling, what is its own in its line, and what is said of
// when it will be judged or since when it has held. A line two or more pins share is said once, over them, so when is
// said of the pin only as far as it is not shared.
interface Judgement {
  standing: PinStanding;
  own: string;
  when: string;
}

// Ruling is one judge's ruling on a pin, and the capture it was made at.
interface Ruling {
  outcome: VerdictOutcome;
  capture: Capture;
}

// readPins gives each pin drawn at a moment, in reading order, with what it says of its standing. A pin is not drawn at the
// start, and only the pins the sheet has by the moment's revision are drawn.
function readPins(record: BlueprintRecord, sheetId: string, moment: Moment): { pin: BlueprintPin; judgement: Judgement }[] {
  if (moment.column.kind === "start") return [];
  const sheet = sheetNamed(record, sheetId);
  return record.pins
    .filter((pin) => pin.sheet === sheetId && pin.firstRevision <= moment.revision)
    .sort((a, b) => compareReading(sheet, a, b))
    .map((pin) => ({ pin, judgement: judge(record, sheet, moment, pin) }));
}

// pinsAt gives each pin of a sheet with how it stands at a moment, in reading order from the top left: the first is pin 1 on
// the sheet. A pin shows no ruling from a capture later than the moment's column, or later than where the work has reached,
// whichever is earlier, and none on a sheet nothing captures. Pins are not drawn at the start.
export function pinsAt(record: BlueprintRecord, sheetId: string, moment: Moment): DrawnPin[] {
  return readPins(record, sheetId, moment).map(({ pin, judgement }) => ({ pin, standing: judgement.standing }));
}

// titleBlock gives the lines of the title block under a sheet at a moment: first each line two or more pins share, said once
// over them ("All since ...", "Both since ...", "Pins 2, 3 since ..."), then the lines of each pin in number order. A pin's
// own line says what is its own: where it failed first, where a judge could not tell, when it will be judged, what stops it
// being judged, its seen words where it is large, and "moved" where a revision moved it. A pin with nothing to say has no line.
export function titleBlock(record: BlueprintRecord, sheetId: string, moment: Moment): TitleLine[] {
  const reads = readPins(record, sheetId, moment);
  const sharing = new Map<string, number[]>();
  reads.forEach(({ judgement }, i) => {
    if (judgement.when !== "") sharing.set(judgement.when, [...(sharing.get(judgement.when) ?? []), i + 1]);
  });
  const shared = new Map([...sharing].filter(([, numbers]) => numbers.length > 1));
  const lines: TitleLine[] = [];
  for (const [when, numbers] of shared) {
    lines.push({ pins: numbers, text: `${sharedLead(numbers, reads.length)} ${when}` });
  }
  reads.forEach(({ pin, judgement }, i) => {
    const text = [
      judgement.own,
      shared.has(judgement.when) ? "" : judgement.when,
      pin.large ? pin.seen : "",
      movedBy(pin, moment) ? "moved" : "",
    ]
      .filter((part) => part !== "")
      .join(" · ");
    if (text !== "") lines.push({ pins: [i + 1], text });
  });
  return lines;
}

// pinTip gives a pin's tip: its words, its line in the title block, and which requirement of which part it is.
export function pinTip(record: BlueprintRecord, sheetId: string, moment: Moment, drawn: DrawnPin): string {
  const judgement = judge(record, sheetNamed(record, sheetId), moment, drawn.pin);
  const line = [judgement.own, judgement.when].filter((part) => part !== "").join(" · ");
  const part = partNamed(record, drawn.pin.epic);
  return [drawn.pin.words, line, `${drawn.pin.requirement} of ${part.title}`].filter((text) => text !== "").join(" · ");
}

// regionTip gives a region's tip: each epic that changes it, with the day it landed, "built so far, in a batch", "fixed its
// outline" or "to come", in the order the region names them.
export function regionTip(record: BlueprintRecord, drawn: DrawnRegion, moment: Moment): string {
  const ceiling = ceilingOf(moment);
  const { epics, at } = drawn.region;
  return epics
    .map((epic, i) => {
      const part = partNamed(record, epic);
      // An epic's change is the capture of its own that the region names, from 1; none is named by a number below 1.
      const change = at[i] >= 1 ? epicCaptures(record, epic).at(at[i] - 1) : undefined;
      return `${circled(part.number)} ${part.title}: ${statusOf(record, part, change, ceiling)}`;
    })
    .join(" · ");
}

// releaseMerged says whether the release merged the changes that two epics made to a region, in a diff the work has reached.
export function releaseMerged(record: BlueprintRecord, sheetId: string, regionKey: string, moment: Moment): boolean {
  const ceiling = ceilingOf(moment);
  return record.diffs.some(
    (diff: Diff) =>
      diff.sheet === sheetId &&
      captureNamed(record, diff.capture).ordinal <= ceiling &&
      diff.changes.some((change) => change.region === regionKey && change.merged),
  );
}

// anchorOf gives where a region's pin stands: its place's corner, or else its label on a figure. A region drawn from text has
// neither, and its drawing gives its pin an anchor.
export function anchorOf(region: Region): Anchor | undefined {
  return region.place ? { x: region.place.x, y: region.place.y } : region.shape?.label;
}

// regionNamed gives a sheet's region by its key.
export function regionNamed(sheet: Sheet, key: string): Region {
  const region = sheet.regions.find((r) => r.key === key);
  if (!region) throw new Error(`sheet ${sheet.id} holds no region ${key}`);
  return region;
}

// judge says how a pin stands at a moment, and what its title-block line says of it.
function judge(record: BlueprintRecord, sheet: Sheet, moment: Moment, pin: BlueprintPin): Judgement {
  if (!sheet.captured) {
    return {
      standing: { kind: "cannotJudge" },
      own: "",
      when: `can't be judged: nothing captures this ${kindNoun(sheet.kind)} yet`,
    };
  }
  const ceiling = ceilingOf(moment);
  const rulings = rulingsOf(record, pin.number);
  const shown = rulings.filter((r) => r.capture.ordinal <= ceiling);
  const later = rulings.filter((r) => r.capture.ordinal > ceiling && r.capture.ordinal <= moment.reached);
  const current = shown.at(-1);
  if (current === undefined) {
    const first = later[0];
    if (first) {
      return { standing: { kind: "none" }, own: "", when: `first judged at ${captureSay(record, first.capture, false)}` };
    }
    const when = landedBy(record, pin.epic, moment.reached)
      ? "no judge has ruled"
      : nextJudged(record, pin.epic, moment.reached);
    return { standing: { kind: "none" }, own: "", when };
  }
  const standing = standingOf(current);
  if (current.outcome === VerdictOutcome.HOLDS) {
    let start = shown.length - 1;
    while (start > 0 && shown[start - 1].outcome === VerdictOutcome.HOLDS) start -= 1;
    const failed = shown.find((r) => r.outcome === VerdictOutcome.FAILS);
    return {
      standing,
      own: failed ? `failed at ${captureSay(record, failed.capture, true)}` : "",
      when: `since ${captureSay(record, shown[start].capture, false)}`,
    };
  }
  const own =
    current.outcome === VerdictOutcome.FAILS
      ? `failed at ${captureSay(record, current.capture, true)}`
      : `the judge could not tell at ${captureSay(record, current.capture, true)}`;
  const when = landedBy(record, pin.epic, moment.reached) ? "" : nextJudged(record, pin.epic, moment.reached);
  return { standing, own, when };
}

// standingOf is a ruling as a pin's standing. A ruling that is neither holds nor fails is one the judge could not tell.
function standingOf(ruling: Ruling): PinStanding {
  switch (ruling.outcome) {
    case VerdictOutcome.HOLDS:
      return { kind: "holds", capture: ruling.capture };
    case VerdictOutcome.FAILS:
      return { kind: "fails", capture: ruling.capture };
    default:
      return { kind: "undetermined", capture: ruling.capture };
  }
}

// ceilingOf is the last capture a pin may show a ruling from at a moment: the column's, or where the work has reached when that
// is earlier. A judge has ruled only on what is built.
function ceilingOf(moment: Moment): number {
  return Math.min(columnOrdinal(moment.column), moment.reached);
}

// columnOrdinal is the capture ordinal a column stands at: the start before any capture, a capture's own ordinal, and no end for
// a part still to come or the goal, so that the work's reach decides.
function columnOrdinal(column: Column): number {
  switch (column.kind) {
    case "start":
      return 0;
    case "capture":
      return column.ordinal;
    case "part":
    case "goal":
      return Infinity;
  }
}

// rulingsOf gives a pin's rulings in the order they were made.
function rulingsOf(record: BlueprintRecord, pinNumber: number): Ruling[] {
  return record.verdicts
    .filter((verdict) => verdict.pin === pinNumber)
    .map((verdict) => ({ outcome: verdict.outcome, capture: captureNamed(record, verdict.capture) }))
    .sort((a, b) => a.capture.ordinal - b.capture.ordinal);
}

// captureSay names a capture: "④ landed, Dec 4" and "④'s third batch, Dec 5", or with bare, the epic's own: "its landing" and "its
// first batch". The base is named as the base.
function captureSay(record: BlueprintRecord, capture: Capture, bare: boolean): string {
  const when = Number(capture.time) > 0 ? `, ${dayOf(capture.time)}` : "";
  if (capture.epic === "") return `the base${when}`;
  const part = partNamed(record, capture.epic);
  if (capture.kind === CaptureKind.LANDING) {
    return bare ? `its landing${when}` : `${circled(part.number)} landed${when}`;
  }
  const batch = ordinal(batchNumber(record, capture));
  return bare ? `its ${batch} batch${when}` : `${circled(part.number)}'s ${batch} batch${when}`;
}

// batchNumber is which of its epic's batches a capture is, counting the captures that are not its landing.
function batchNumber(record: BlueprintRecord, capture: Capture): number {
  return epicCaptures(record, capture.epic).filter((c) => c.kind !== CaptureKind.LANDING && c.ordinal <= capture.ordinal).length;
}

// nextJudged says when a pin of an epic not yet landed will be judged: at the epic's next batch once it has begun, or when it
// lands.
function nextJudged(record: BlueprintRecord, epic: string, reached: number): string {
  const part = partNamed(record, epic);
  const name = `${circled(part.number)} ${part.shortTitle || part.title}`;
  const begun = epicCaptures(record, epic).some((c) => c.ordinal <= reached);
  return begun ? `judged at the next batch of ${name}` : `judged when ${name} lands`;
}

// landedBy says whether an epic has landed by the capture ordinal.
function landedBy(record: BlueprintRecord, epic: string, ordinal: number): boolean {
  return epicCaptures(record, epic).some((c) => c.kind === CaptureKind.LANDING && c.ordinal <= ordinal);
}

// statusOf says what a region's change by an epic stands at: to come, fixed its outline (an interface epic), landed on its day, or
// built so far in a batch.
function statusOf(record: BlueprintRecord, part: BlueprintPart, change: Capture | undefined, ceiling: number): string {
  if (change === undefined || change.ordinal > ceiling) return "to come";
  if (part.interface) return "fixed its outline";
  const landing = epicCaptures(record, part.epic).find((c) => c.kind === CaptureKind.LANDING && c.ordinal <= ceiling);
  return landing ? `landed ${dayOf(landing.time)}` : "built so far, in a batch";
}

// movedBy says whether a revision moved a pin's region, at the moment's revision.
function movedBy(pin: BlueprintPin, moment: Moment): boolean {
  return pin.movedAtRevision > 0 && moment.revision >= pin.movedAtRevision;
}

// sharedLead is what a line two or more pins share begins with: All, Both, or the pins' numbers.
function sharedLead(numbers: number[], drawn: number): string {
  if (numbers.length !== drawn) return `Pins ${numbers.join(", ")}`;
  return drawn === 2 ? "Both" : "All";
}

// compareReading orders two pins of a sheet in reading order. A pin whose region has a place reads by its row and then its
// column, and a pin on a region drawn from text reads in the order its regions are drawn, after the placed ones.
function compareReading(sheet: Sheet, a: BlueprintPin, b: BlueprintPin): number {
  const pa = anchorOf(regionNamed(sheet, a.region));
  const pb = anchorOf(regionNamed(sheet, b.region));
  if (pa && pb) return Math.round(pa.y / ROW) - Math.round(pb.y / ROW) || pa.x - pb.x;
  if (pa || pb) return pa ? -1 : 1;
  return sheet.regions.findIndex((r) => r.key === a.region) - sheet.regions.findIndex((r) => r.key === b.region);
}

// kindNouns names a sheet's kind as its line says it: "nothing captures this phone screen yet".
const KIND_NOUNS: Readonly<Record<string, string>> = {
  web: "web page",
  phone: "phone screen",
  tui: "terminal screen",
  cli: "command output",
  api: "request and answer",
  config: "config",
  schema: "schema",
  code: "code shape",
  seq: "call sequence",
  fault: "fault",
  world: "world",
  talk: "conversation",
  measure: "measure",
  scenario: "scenario",
  none: "goal",
};

function kindNoun(kind: string): string {
  return KIND_NOUNS[kind] ?? kind;
}

function sheetNamed(record: BlueprintRecord, sheetId: string): Sheet {
  const sheet = record.sheets.find((s) => s.id === sheetId);
  if (!sheet) throw new Error(`design ${record.design} holds no sheet ${sheetId}`);
  return sheet;
}

function partNamed(record: BlueprintRecord, epic: string): BlueprintPart {
  const part = record.parts.find((p) => p.epic === epic);
  if (!part) throw new Error(`design ${record.design} holds no part ${epic}`);
  return part;
}

function captureNamed(record: BlueprintRecord, id: string): Capture {
  const capture = record.captures.find((c) => c.id === id);
  if (!capture) throw new Error(`design ${record.design} holds no capture ${id}`);
  return capture;
}

// epicCaptures gives an epic's own captures in the order they were taken.
function epicCaptures(record: BlueprintRecord, epic: string): Capture[] {
  return record.captures.filter((c) => c.epic === epic);
}

const DAY = new Intl.DateTimeFormat("en-US", { month: "short", day: "numeric", timeZone: "UTC" });

// dayOf gives a capture's day, as the title block writes it: "Dec 4", in UTC.
function dayOf(seconds: bigint): string {
  return DAY.format(new Date(Number(seconds) * 1000));
}

const ORDINALS = ["first", "second", "third", "fourth", "fifth", "sixth", "seventh", "eighth", "ninth", "tenth"];

// ordinal writes a batch's place as the title block says it: "third", and past the tenth, "11th".
function ordinal(n: number): string {
  if (n <= ORDINALS.length) return ORDINALS[n - 1];
  const tail = n % 100;
  const suffix = tail >= 11 && tail <= 13 ? "th" : ["th", "st", "nd", "rd"][n % 10] ?? "th";
  return `${n}${suffix}`;
}

// circled writes an epic's number on its colour as the title block writes it: ④. Past twenty it is in brackets.
function circled(n: number): string {
  return n >= 1 && n <= 20 ? String.fromCodePoint(0x2460 + n - 1) : `(${n})`;
}
