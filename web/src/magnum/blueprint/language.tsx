import { create } from "@bufbuild/protobuf";
import { type Client, ConnectError } from "@connectrpc/connect";
import type { JSX } from "preact";
import { useEffect, useState } from "preact/hooks";

import {
  type BlueprintLanguageEntry,
  type BlueprintLanguageSection,
  type BlueprintsLanguageResponse,
  Blueprints,
} from "../../gen/orrery/v1/blueprints_pb";
import {
  type BlueprintPart,
  type BlueprintRecord,
  RegionSchema,
  type Sheet as SheetRecord,
  SheetSchema,
} from "../../gen/orrery/v1/blueprint_pb";
import { stateParts, tabsOf } from "./marks";
import { type Moment, type RegionState, roomAtOne } from "./model";
import { Pins } from "./pins";
import { pinsAt } from "./pinstate";
import { Regions } from "./regions";
import { Sheet } from "./sheet";

// LanguageClient is the part of Blueprints the language reads: Language, which gives the language and its worked example, and
// Picture, which the worked example's head keeps.
export type LanguageClient = Pick<Client<typeof Blueprints>, "language" | "picture">;

// swatchWidth and swatchHeight are the size of a region's swatch, at the scale of 1.0: a box a line of the language's text wide.
const swatchWidth = 44;
const swatchHeight = 24;

// swatchPinAt is where a pin's balloon stands in its swatch: its centre, half a large balloon in from the corner.
const swatchPinAt = { x: 17, y: 17 };

// exampleRoom is the width of the room the worked example is drawn in: under 80% of a page's width, so the head's Full size shows.
const exampleRoom = 640;

// chipKeys are the entries whose mark neither the region code nor the pin code draws: an arrow, a tick, a bubble, a double line and
// a folded group. Each is drawn as a chip of its own, in the token inks.
const chipKeys: readonly string[] = ["arrow", "here", "bub", "ldrawn", "group"];

// LanguageLoad is the language as its read stands: being read, read with its sections and worked example, or refused with the
// server's reason.
type LanguageLoad =
  | { state: "loading" }
  | { state: "shown"; sections: BlueprintLanguageSection[]; example: BlueprintRecord; sheet: SheetRecord }
  | { state: "failed"; reason: string };

// BlueprintLanguageProps is the client the language is read through.
export interface BlueprintLanguageProps {
  blueprints: LanguageClient;
}

// BlueprintLanguage draws the blueprint language the owner reads under ?: each section's entries, each with its name, its text and a
// swatch drawn by the region and pin code a sheet uses, and the worked example, which is a Sheet drawn from the example record.
export function BlueprintLanguage({ blueprints }: BlueprintLanguageProps): JSX.Element {
  const load = useLanguage(blueprints);
  if (load.state === "loading") {
    return <p data-language-state="loading">The blueprint language is being read.</p>;
  }
  if (load.state === "failed") {
    return <p data-language-state="failed">The blueprint language could not be read: {load.reason}</p>;
  }
  const { sections, example, sheet } = load;
  const moment = goalOf(example, sheet);
  return (
    <section class="blang" data-language-state="shown">
      {sections.map((section) => (
        <section class="blang-section" data-section={section.heading} key={section.heading}>
          <h2 class="blang-heading">{section.heading}</h2>
          <dl class="blang-entries">
            {section.entries.map((entry) => (
              <div class="blang-entry" data-key={entry.key} key={entry.key}>
                <dt class="blang-term">
                  <Swatch entry={entry} record={example} sheet={sheet} moment={moment} />
                  <span class="blang-name">{entry.name}</span>
                </dt>
                <dd class="blang-text">{entry.text}</dd>
              </div>
            ))}
          </dl>
        </section>
      ))}
      <section class="blang-section blang-example">
        <h2 class="blang-heading">A worked example</h2>
        {example.sheets.map((listed) => (
          <Sheet
            key={listed.id}
            record={example}
            sheet={listed}
            moment={goalOf(example, listed)}
            view={{ proposal: false, pickedPin: null, openedPart: null, roomWidth: exampleRoom }}
            blueprints={blueprints}
          />
        ))}
      </section>
    </section>
  );
}

// useLanguage reads the language through Blueprints.Language when the language mounts, and aborts the read when it goes.
function useLanguage(blueprints: LanguageClient): LanguageLoad {
  const [load, setLoad] = useState<LanguageLoad>({ state: "loading" });
  useEffect(() => {
    const controller = new AbortController();
    blueprints.language({}, { signal: controller.signal }).then(
      (answer) => {
        if (!controller.signal.aborted) {
          setLoad(loadOf(answer));
        }
      },
      (error: unknown) => {
        if (!controller.signal.aborted) {
          setLoad({ state: "failed", reason: ConnectError.from(error).rawMessage });
        }
      },
    );
    return () => controller.abort();
  }, [blueprints]);
  return load;
}

// loadOf reads the language's answer as it is drawn. The swatches of the pins are drawn on the worked example's first sheet, and
// the inks of the swatches are the example's first two parts, so an answer with neither is refused.
function loadOf(answer: BlueprintsLanguageResponse): LanguageLoad {
  const example = answer.example;
  const sheet = example?.sheets[0];
  if (example === undefined || sheet === undefined || example.parts.length < 2) {
    return { state: "failed", reason: "the worked example holds no sheet, or fewer than two parts to draw the swatches in" };
  }
  return { state: "shown", sections: answer.sections, example, sheet };
}

// goalOf is a sheet at its latest revision with the design's work all reached: the goal, which is how a sheet is drawn when nothing
// is left to build.
function goalOf(record: BlueprintRecord, sheet: SheetRecord): Moment {
  const latest = sheet.revisions.at(-1);
  if (latest === undefined) {
    throw new Error(`the worked example's sheet ${sheet.id} has no revision to draw`);
  }
  return {
    revision: latest.number,
    column: { kind: "goal" },
    reached: Math.max(0, ...record.captures.map((capture) => capture.ordinal)),
  };
}

// SwatchProps are what an entry's swatch is drawn from: the entry, the example record, its sheet the pins are drawn on, and the moment.
interface SwatchProps {
  entry: BlueprintLanguageEntry;
  record: BlueprintRecord;
  sheet: SheetRecord;
  moment: Moment;
}

// Swatch draws an entry's swatch. A pin is drawn by the pin code, as a pin of the worked example stands; an epic's number is the tab
// the region code stands on its colour; an ink or a graph or track mark that wears a region's look is a region in that look, drawn by
// the region code; and a chip in the token inks draws the marks neither code draws.
function Swatch({ entry, record, sheet, moment }: SwatchProps): JSX.Element {
  const [first, second] = record.parts;
  switch (entry.key) {
    case "pin":
      return pinSwatch(record, sheet, moment, "none");
    case "pinh":
      return pinSwatch(record, sheet, moment, "holds");
    case "num":
      return <div class="blang-swatch blang-swatch-tab">{tabsOf({ kind: "landed", part: first })}</div>;
    default:
      break;
  }
  const state = regionStateOf(entry.key, first, second);
  if (state !== null) {
    return regionSwatch(record, entry.key, state, moment);
  }
  if (!chipKeys.includes(entry.key)) {
    throw new Error(`the language's entry ${entry.key} has no swatch: neither the region code nor the pin code draws it`);
  }
  return (
    <div class="blang-swatch">
      <span class={`blang-chip blang-chip-${entry.key}`} aria-hidden="true" />
    </div>
  );
}

// regionStateOf gives the state a swatch's region is drawn in for an entry whose look is a region's, from the first two parts of the
// example for the inks that are a part's colour. An entry whose look is no region's gives null.
function regionStateOf(key: string, first: BlueprintPart, second: BlueprintPart): RegionState | null {
  switch (key) {
    case "was":
      return { kind: "atStart" };
    case "end":
      return { kind: "stays" };
    case "goes":
      return { kind: "goes", tag: "" };
    case "todo":
    case "endg":
      return { kind: "goal" };
    case "skel":
    case "nwait":
      return { kind: "skeleton", part: first };
    case "plan":
    case "nblock":
    case "ldash":
      return { kind: "toCome", part: first };
    case "wash":
    case "nbuild":
    case "lwash":
      return { kind: "building", part: first };
    case "set":
    case "ndone":
    case "lsolid":
    case "station":
      return { kind: "landed", part: first };
    case "two":
      return { kind: "twoParts", parts: [first, second] };
    case "wont":
      return { kind: "wontBuild", why: "", check: "" };
    case "var":
      return { kind: "varies" };
    default:
      return null;
  }
}

// regionSwatch draws a region in state as the region code draws a region of a sheet: a box of the swatch's size, in its look.
function regionSwatch(record: BlueprintRecord, key: string, state: RegionState, moment: Moment): JSX.Element {
  const sheet = create(SheetSchema, { id: "swatch", kind: "web", width: swatchWidth, height: swatchHeight });
  const region = create(RegionSchema, { key, place: { x: 0, y: 0, width: swatchWidth, height: swatchHeight } });
  const parts = stateParts(state).map((part) => part.number);
  return (
    <div class="blang-swatch">
      <Regions
        record={record}
        sheet={sheet}
        moment={moment}
        roomWidth={roomAtOne}
        pins={[]}
        title={[]}
        regions={[{ key, state, region, parts }]}
      />
    </div>
  );
}

// pinSwatch draws one of the worked example's pins that stands as standing says, by the pin code, on the swatch's centre.
function pinSwatch(record: BlueprintRecord, sheet: SheetRecord, moment: Moment, standing: "none" | "holds"): JSX.Element {
  const drawn = pinsAt(record, sheet.id, moment).find((pin) => pin.standing.kind === standing);
  if (drawn === undefined) {
    throw new Error(`the worked example's sheet ${sheet.id} holds no pin standing ${standing}, so a swatch has no pin to draw`);
  }
  return (
    <div class="blang-swatch blang-swatch-pin">
      <Pins
        record={record}
        sheet={sheet}
        moment={moment}
        pins={[drawn]}
        scale={1}
        openedPart={null}
        picked={null}
        anchors={new Map([[drawn.pin.region, swatchPinAt]])}
      />
    </div>
  );
}
