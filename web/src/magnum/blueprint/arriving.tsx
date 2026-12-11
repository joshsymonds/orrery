import type { JSX } from "preact";
import { useEffect, useState } from "preact/hooks";

import { type BlueprintPart, type BlueprintRecord, type Capture, CaptureKind, type Sheet } from "../../gen/orrery/v1/blueprint_pb";
import type { FieldEvent } from "../../gen/orrery/v1/fieldevent_pb";
import type { Arrival, DrawnPin, DrawnRegion, Moment, TitleLine } from "./model";
import { pinsAt, titleBlock } from "./pinstate";
import { Regions } from "./regions";
import { regionsAt } from "./regionstate";

// Work arriving (INTERACTIONS 14.10) applies a sheet's Field.Watch events to the sheet as it is drawn. A batch that passes fills
// each region its diff names, from the left, in its part's colour; a landing crosses each region its part changed with a sheen,
// and the wash is solid after. A pin that is ruled on shows its ruling. The record says how each region and pin stands: this
// module only says when each step of an arrival is drawn, from the clock it is given.

// The timing of the steps, as INTERACTIONS 14.10 has it: each region a batch changed fills 620 ms, and begins 110 ms after the one
// before it; each region a landing changed is crossed by a sheen of 640 ms, and begins 70 ms after the one before it.
const fill = { span: 620, gap: 110 };
const sheen = { span: 640, gap: 70 };

// frameMs is how often the sheet is drawn again while an arrival runs, so each region's progress is drawn as the clock goes on.
const frameMs = 16;

// Clock is the time an arrival runs on: now, in milliseconds, and after, which runs a step ms from now and returns the function that
// cancels it. Every step of an arrival is read from the clock, and a sheet starts no timer of its own.
export interface Clock {
  now(): number;
  after(ms: number, run: () => void): () => void;
}

// ArrivingProps are what a sheet is drawn from as its events arrive: its record and sheet, the moment it stands at before the events,
// the width of its room, the events it has been given, the clock they run on and whether reduced motion is asked for.
export interface ArrivingProps {
  record: BlueprintRecord;
  sheet: Sheet;
  // The moment the sheet stands at before any of the events. It is read once, when the sheet mounts, and the events move it on.
  moment: Moment;
  roomWidth: number;
  // The Field.Watch events the sheet has been given, in order. Each is applied once, however often it is given again.
  events: readonly FieldEvent[];
  clock: Clock;
  // Under reduced motion each arrival is a cut: the state it reaches is drawn at once, and no region moves.
  reduced: boolean;
}

// Arriving draws a sheet as its Field.Watch events move it on. The regions the work is arriving at are drawn with their progress,
// and the rest in the state the moment gives them; the pins and the title block read the moment the work has settled at, and show
// a pin's ruling as soon as its event comes.
export function Arriving({ record, sheet, moment, roomWidth, events, clock, reduced }: ArrivingProps): JSX.Element {
  const [, setDrawn] = useState(0);
  const [playback] = useState(() => new Playback(record, sheet, moment, clock, () => setDrawn((n) => n + 1)));
  useEffect(() => {
    playback.apply(events, reduced);
  }, [playback, events, reduced]);
  useEffect(() => () => playback.dispose(), [playback]);
  const view = playback.view();
  return (
    <Regions
      record={record}
      sheet={sheet}
      moment={view.moment}
      roomWidth={roomWidth}
      pins={view.pins}
      title={view.title}
      regions={view.regions}
    />
  );
}

// Stroke is one region's part in an arrival: when it begins on the clock, and how long it runs.
interface Stroke {
  start: number;
  span: number;
}

// Step is one arrival on a sheet's timeline: its stage and part, the strokes of its regions by key, the regions drawn before it and
// after it, the moment the work has reached once it ends, and when it ends.
interface Step {
  stage: Arrival["stage"];
  part: BlueprintPart;
  strokes: Map<string, Stroke>;
  before: Map<string, DrawnRegion>;
  after: Map<string, DrawnRegion>;
  moment: Moment;
  end: number;
}

// View is what a sheet is drawn with: the moment it has settled at, its regions as they stand, and its pins and title block.
interface View {
  moment: Moment;
  regions: DrawnRegion[];
  pins: DrawnPin[];
  title: TitleLine[];
}

// Playback is one sheet's arrivals. Each applied event adds its steps to the end of the timeline, so an arrival begins once the ones
// before it have ended. A region is drawn from the step it is arriving at, and the moment the sheet stands at moves on as each step
// ends. notify is called when a step begins or ends, so the sheet is drawn again.
class Playback {
  private readonly record: BlueprintRecord;
  private readonly sheet: Sheet;
  private readonly start: Moment;
  private readonly clock: Clock;
  private readonly notify: () => void;
  private readonly steps: Step[] = [];
  // rulings holds each pin's latest ruling event: the ordinal of the capture it was made at, by the pin's number.
  private readonly rulings = new Map<number, number>();
  private last: Moment;
  private seen = 0n;
  private stopped = false;
  private cancelFrame: (() => void) | undefined;

  constructor(record: BlueprintRecord, sheet: Sheet, start: Moment, clock: Clock, notify: () => void) {
    this.record = record;
    this.sheet = sheet;
    this.start = start;
    this.last = start;
    this.clock = clock;
    this.notify = notify;
  }

  // apply applies each event not yet applied, in order, and keeps the sheet drawn while an arrival runs.
  apply(events: readonly FieldEvent[], reduced: boolean): void {
    let applied = false;
    for (const event of events) {
      if (event.seq <= this.seen) {
        continue;
      }
      this.seen = event.seq;
      applied = true;
      this.applyEvent(event, reduced);
    }
    if (applied && !this.stopped) {
      this.notify();
    }
    this.keepFrames();
  }

  // dispose stops the frames, so nothing is drawn once the sheet has unmounted.
  dispose(): void {
    this.stopped = true;
    this.cancelFrame?.();
    this.cancelFrame = undefined;
  }

  // view gives the sheet as it is drawn now, on the clock.
  view(): View {
    const now = this.clock.now();
    let settled = this.start;
    let current: Step | undefined;
    for (const step of this.steps) {
      if (step.end > now) {
        current = step;
        break;
      }
      settled = step.moment;
    }
    const regions = current === undefined ? regionsAt(this.record, this.sheet.id, settled) : drawnAt(current, now);
    return { moment: settled, regions, ...this.readPins(settled) };
  }

  // applyEvent applies one event: a batch that passed, a landing, or a pin's ruling. The others change nothing the sheet shows.
  private applyEvent(event: FieldEvent, reduced: boolean): void {
    const payload = event.payload;
    switch (payload.case) {
      case "batchPassed":
        this.batchPassed(payload.value.epic, payload.value.batch, reduced);
        break;
      case "landed":
        this.landed(payload.value.epic, reduced);
        break;
      case "pinRuled":
        this.pinRuled(payload.value.epic, payload.value.pin, payload.value.capture);
        break;
    }
  }

  // batchPassed fills the regions the batch's diff names, at the batch's own capture. An epic the record does not hold is another
  // design's, and a batch the record does not hold yet changes nothing.
  private batchPassed(epic: string, batch: number, reduced: boolean): void {
    const part = this.partOf(epic);
    const capture = batchCapture(this.record, epic, batch);
    if (part === undefined || capture === undefined) {
      return;
    }
    this.arrive("filling", part, this.changedBy(capture), capture, reduced);
  }

  // landed crosses each region the part changed with a sheen, at the part's landing capture. A landing the record does not hold yet
  // changes nothing.
  private landed(epic: string, reduced: boolean): void {
    const part = this.partOf(epic);
    const landing = latestLanding(this.record, epic);
    if (part === undefined || landing === undefined) {
      return;
    }
    const keys = this.sheet.regions.filter((region) => region.epics.includes(epic)).map((region) => region.key);
    this.arrive("sheen", part, keys, landing, reduced);
  }

  // pinRuled records a ruling on a pin of this sheet, made at a capture the record holds. Only that pin's standing and its line change.
  private pinRuled(epic: string, number: number, captureId: string): void {
    const pin = this.record.pins.find((p) => p.number === number && p.sheet === this.sheet.id && p.epic === epic);
    const capture = this.record.captures.find((c) => c.id === captureId && c.epic === epic);
    if (pin === undefined || capture === undefined) {
      return;
    }
    if (!this.record.verdicts.some((verdict) => verdict.pin === number && verdict.capture === captureId)) {
      return;
    }
    this.rulings.set(number, capture.ordinal);
  }

  // arrive adds an arrival to the end of the timeline. Its keys are the regions it moves, from the left; each begins once the one
  // before it has begun, as its stage's timing says. Under reduced motion there are no strokes, so it ends as it begins. A capture
  // the work has already reached is stale: the sheet shows it, and the arrival changes nothing.
  private arrive(stage: Arrival["stage"], part: BlueprintPart, keys: string[], capture: Capture, reduced: boolean): void {
    const from = this.last;
    if (capture.ordinal <= from.reached) {
      return;
    }
    const moment: Moment = { revision: from.revision, column: { kind: "capture", ordinal: capture.ordinal }, reached: capture.ordinal };
    const before = regionMap(this.record, this.sheet.id, from);
    const after = regionMap(this.record, this.sheet.id, moment);
    const start = Math.max(this.clock.now(), this.steps.at(-1)?.end ?? 0);
    const timing = stage === "filling" ? fill : sheen;
    const strokes = new Map<string, Stroke>();
    if (!reduced) {
      const drawn = keys.filter((key) => before.has(key) || after.has(key));
      leftToRight(this.sheet, drawn).forEach((key, i) => {
        strokes.set(key, { start: start + i * timing.gap, span: timing.span });
      });
    }
    const end = [...strokes.values()].reduce((latest, stroke) => Math.max(latest, stroke.start + stroke.span), start);
    this.steps.push({ stage, part, strokes, before, after, moment, end });
    this.last = moment;
    this.keepFrames();
  }

  // readPins gives the pins and the title block at the settled moment. A pin that is ruled on at a capture the moment has not reached
  // shows its ruling, read at that capture, with its own line; every other pin and line stays as the settled moment reads it.
  private readPins(settled: Moment): { pins: DrawnPin[]; title: TitleLine[] } {
    const pins = pinsAt(this.record, this.sheet.id, settled);
    let title = titleBlock(this.record, this.sheet.id, settled);
    const ceiling = ceilingOf(settled);
    for (const [number, ordinal] of this.rulings) {
      const index = pins.findIndex((drawn) => drawn.pin.number === number);
      if (index === -1 || ordinal <= ceiling) {
        continue;
      }
      const at: Moment = {
        revision: settled.revision,
        column: { kind: "capture", ordinal },
        reached: Math.max(settled.reached, ordinal),
      };
      const ruled = pinsAt(this.record, this.sheet.id, at).find((drawn) => drawn.pin.number === number);
      if (ruled === undefined) {
        continue;
      }
      pins[index] = ruled;
      const own = (line: TitleLine) => line.pins.length === 1 && line.pins[0] === index + 1;
      const line = titleBlock(this.record, this.sheet.id, at).find(own);
      title = title.filter((existing) => !own(existing));
      if (line !== undefined) {
        title.push(line);
      }
    }
    return { pins, title: inTitleOrder(title) };
  }

  // keepFrames draws the sheet again every frameMs while an arrival is still running, and once more when the last one has ended.
  private keepFrames(): void {
    if (this.stopped || this.cancelFrame !== undefined || !this.running()) {
      return;
    }
    this.cancelFrame = this.clock.after(frameMs, () => {
      this.cancelFrame = undefined;
      this.notify();
      this.keepFrames();
    });
  }

  private running(): boolean {
    const now = this.clock.now();
    return this.steps.some((step) => step.end > now);
  }

  // changedBy gives the keys of the regions of this sheet that a capture's diff names.
  private changedBy(capture: Capture): string[] {
    const keys = new Set<string>();
    for (const diff of this.record.diffs) {
      if (diff.capture === capture.id && diff.sheet === this.sheet.id) {
        for (const change of diff.changes) {
          keys.add(change.region);
        }
      }
    }
    return [...keys];
  }

  private partOf(epic: string): BlueprintPart | undefined {
    return this.record.parts.find((part) => part.epic === epic);
  }
}

// regionMap gives the regions a moment draws a sheet with, by key.
function regionMap(record: BlueprintRecord, sheetId: string, moment: Moment): Map<string, DrawnRegion> {
  return new Map(regionsAt(record, sheetId, moment).map((region): [string, DrawnRegion] => [region.key, region]));
}

// drawnAt gives the regions a step draws at now: every region key it draws, the ones drawn before it in order and then those only
// drawn after, each as regionAt gives it.
function drawnAt(step: Step, now: number): DrawnRegion[] {
  const keys = new Set([...step.before.keys(), ...step.after.keys()]);
  return [...keys].flatMap((key) => regionAt(step, key, now) ?? []);
}

// regionAt gives a region of a step as it is drawn at now: before its stroke, the region as it was before the step; during its
// stroke, that region with the arrival's progress; and after it, the region as the step leaves it. A region the step does not move is
// drawn as it was before the step, until the step ends.
function regionAt(step: Step, key: string, now: number): DrawnRegion | undefined {
  const stroke = step.strokes.get(key);
  const before = step.before.get(key);
  if (stroke === undefined || now < stroke.start) {
    return before;
  }
  if (now >= stroke.start + stroke.span) {
    return step.after.get(key);
  }
  const base = before ?? step.after.get(key);
  if (base === undefined) {
    return undefined;
  }
  const progress = (now - stroke.start) / stroke.span;
  return { ...base, arrival: { part: step.part, stage: step.stage, progress } };
}

// batchCapture gives the capture of an epic's batch-th batch. A batch that passed and kept no capture is a gap, which still counts as
// a batch; a landing and a recut are not batches.
function batchCapture(record: BlueprintRecord, epic: string, batch: number): Capture | undefined {
  const batches = record.captures
    .filter((c) => c.epic === epic && (c.kind === CaptureKind.BATCH || c.kind === CaptureKind.GAP))
    .sort((a, b) => a.ordinal - b.ordinal);
  return batches[batch - 1];
}

// latestLanding gives an epic's landing capture of the latest ordinal, or undefined where the record holds none.
function latestLanding(record: BlueprintRecord, epic: string): Capture | undefined {
  const landings = record.captures
    .filter((c) => c.epic === epic && c.kind === CaptureKind.LANDING)
    .sort((a, b) => b.ordinal - a.ordinal);
  return landings[0];
}

// leftToRight orders region keys from the left, and from the top where two stand in one column. A region with no place keeps the
// order it was given in, as a drawing of lines has no places.
function leftToRight(sheet: Sheet, keys: string[]): string[] {
  const placeOf = (key: string) => sheet.regions.find((region) => region.key === key)?.place;
  return keys
    .map((key, order) => ({ key, order, place: placeOf(key) }))
    .sort((a, b) => (a.place?.x ?? 0) - (b.place?.x ?? 0) || (a.place?.y ?? 0) - (b.place?.y ?? 0) || a.order - b.order)
    .map((item) => item.key);
}

// ceilingOf is the last capture a pin may show a ruling from at a moment: the column's, or where the work has reached when that is
// earlier, as pinsAt reads it.
function ceilingOf(moment: Moment): number {
  const column =
    moment.column.kind === "capture" ? moment.column.ordinal : moment.column.kind === "start" ? 0 : Number.POSITIVE_INFINITY;
  return Math.min(column, moment.reached);
}

// inTitleOrder puts the title block's lines in the order titleBlock gives them: the lines two or more pins share first, then each
// pin's own line in pin order.
function inTitleOrder(lines: TitleLine[]): TitleLine[] {
  const rank = (line: TitleLine) => (line.pins.length > 1 ? 0 : 1);
  return [...lines].sort((a, b) => rank(a) - rank(b) || a.pins[0] - b.pins[0]);
}
