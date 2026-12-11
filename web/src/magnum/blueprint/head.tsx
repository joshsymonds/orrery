import { type Client, ConnectError } from "@connectrpc/connect";
import type { JSX } from "preact";
import { useEffect, useState } from "preact/hooks";

import {
  type BlueprintRecord,
  type Revision,
  type Sheet,
  SheetFamily,
} from "../../gen/orrery/v1/blueprint_pb";
import type { Blueprints } from "../../gen/orrery/v1/blueprints_pb";
import type { SheetView } from "./model";

// SheetHeadClient is the part of Blueprints the head reads: Picture, for the pictures a check and a restyle keep.
export type SheetHeadClient = Pick<Client<typeof Blueprints>, "picture">;

// kindLabels names each kind of sheet as the head writes it. A kind it does not name is written as its own word, in capitals.
const kindLabels: Readonly<Record<string, string | undefined>> = {
  web: "WEB PAGE",
  phone: "PHONE SCREEN",
  tui: "TERMINAL SCREEN",
  cli: "COMMAND OUTPUT",
  api: "REQUEST AND ANSWER",
  config: "CONFIG",
  schema: "SCHEMA",
  code: "CODE SHAPE",
  talk: "IN CONVERSATION",
  seq: "WHO CALLS WHOM",
  fault: "A FAULT, STEP BY STEP",
  world: "A WORLD",
  measure: "A MEASURE",
  scenario: "A SCENARIO",
  none: "NOTHING TO SHOW YET",
};

// SheetHeadProps are the head's inputs. The page keeps what the head shows and what it chooses: the revision the sheet is
// drawn at, whether it is drawn at full size, and whether Picture is open. Picture is an opening of the shell's Esc stack
// (state.ts), so the shell puts it away on Esc and the head is shown it closed. whole is the sheet drawn whole, with its
// criteria, as Picture shows it.
export interface SheetHeadProps {
  record: BlueprintRecord;
  sheet: Sheet;
  view: SheetView;
  revision: number;
  onRevision: (revision: number) => void;
  fullSize: boolean;
  onFullSize: (fullSize: boolean) => void;
  pictureOpen: boolean;
  onPicture: (open: boolean) => void;
  whole: JSX.Element;
  blueprints: SheetHeadClient;
}

// Restyle is one restyling a sheet's diffs carry: the epics that restyled it, and the hashes of its picture before and after.
interface Restyle {
  epics: string[];
  base: string;
  tip: string;
}

// restylesOf gives the restyles of a sheet, each once, from the diffs of its captures.
function restylesOf(record: BlueprintRecord, sheet: Sheet): Restyle[] {
  const seen = new Set<string>();
  const restyles: Restyle[] = [];
  for (const diff of record.diffs) {
    if (diff.sheet !== sheet.id) {
      continue;
    }
    for (const change of diff.changes) {
      if (change.restyled === undefined) {
        continue;
      }
      const epics = [...new Set(change.epics)];
      const base = change.restyled.basePictureHash;
      const tip = change.restyled.tipPictureHash;
      const key = `${epics.join(",")}|${base}|${tip}`;
      if (!seen.has(key)) {
        seen.add(key);
        restyles.push({ epics, base, tip });
      }
    }
  }
  return restyles;
}

// partName names an epic as the sheets name it: its short title, or its id when the record names it no part.
function partName(record: BlueprintRecord, epic: string): string {
  return record.parts.find((part) => part.epic === epic)?.shortTitle || epic;
}

// dataUrl gives a picture's bytes as a data URL, so an img draws them without a page-wide object URL.
function dataUrl(mediaType: string, data: Uint8Array): string {
  let binary = "";
  for (const byte of data) {
    binary += String.fromCharCode(byte);
  }
  return `data:${mediaType};base64,${btoa(binary)}`;
}

// PictureState is a picture as its fetch stands: being fetched, shown, or refused with the server's reason.
type PictureState = { state: "loading" } | { state: "shown"; src: string } | { state: "failed"; reason: string };

// usePicture fetches the picture of hash through Blueprints.Picture when the frame mounts, and aborts the fetch when it goes.
function usePicture(blueprints: SheetHeadClient, design: string, hash: string): PictureState {
  const [picture, setPicture] = useState<PictureState>({ state: "loading" });
  useEffect(() => {
    const controller = new AbortController();
    blueprints.picture({ design, hash }, { signal: controller.signal }).then(
      (answer) => {
        if (!controller.signal.aborted) {
          setPicture({ state: "shown", src: dataUrl(answer.mediaType, answer.data) });
        }
      },
      (error: unknown) => {
        if (!controller.signal.aborted) {
          setPicture({ state: "failed", reason: ConnectError.from(error).rawMessage });
        }
      },
    );
    return () => controller.abort();
  }, [blueprints, design, hash]);
  return picture;
}

// PictureFrame draws one picture with its caption. A picture the server refuses is said to be refused, with why.
function PictureFrame({
  blueprints,
  design,
  hash,
  caption,
}: {
  blueprints: SheetHeadClient;
  design: string;
  hash: string;
  caption: string;
}): JSX.Element {
  const picture = usePicture(blueprints, design, hash);
  return (
    <figure class="sheet-picture-frame" data-hash={hash} data-state={picture.state}>
      {picture.state === "shown" && <img src={picture.src} alt={caption} />}
      {picture.state === "failed" && <p class="sheet-picture-failed">The picture could not be fetched: {picture.reason}</p>}
      {picture.state === "loading" && <p class="sheet-picture-loading">Fetching the picture</p>}
      <figcaption>{caption}</figcaption>
    </figure>
  );
}

// RestyleLine says a sheet was restyled by its epics, and holds the two pictures of the restyling until Show is pressed.
function RestyleLine({
  blueprints,
  design,
  names,
  base,
  tip,
}: {
  blueprints: SheetHeadClient;
  design: string;
  names: string;
  base: string;
  tip: string;
}): JSX.Element {
  const [shown, setShown] = useState(false);
  return (
    <div class="sheet-restyled">
      <p>
        Restyled by {names}; looks aren't judged.{" "}
        <button type="button" aria-expanded={shown ? "true" : "false"} onClick={() => setShown(!shown)}>
          {shown ? "Hide" : "Show"} the two pictures
        </button>
      </p>
      {shown && (
        <div class="sheet-restyled-pictures">
          <PictureFrame blueprints={blueprints} design={design} hash={base} caption="The picture before" />
          <PictureFrame blueprints={blueprints} design={design} hash={tip} caption="The picture after" />
        </div>
      )}
    </div>
  );
}

// CheckPanel shows the drafter's own check of a sheet: the picture of its first draft, the picture of the draft that
// reached him, what the judge found hard to read or to tell apart, and what was changed.
function CheckPanel({
  blueprints,
  design,
  revision,
}: {
  blueprints: SheetHeadClient;
  design: string;
  revision: Revision;
}): JSX.Element {
  return (
    <section class="sheet-check" aria-label="How it was checked">
      <div class="sheet-check-pictures">
        <PictureFrame
          blueprints={blueprints}
          design={design}
          hash={revision.firstPictureHash}
          caption="The picture of its first draft"
        />
        <PictureFrame
          blueprints={blueprints}
          design={design}
          hash={revision.finalPictureHash}
          caption={`The picture of draft ${revision.number}, as it reached you`}
        />
      </div>
      <div class="sheet-check-notes">
        {revision.judgeNotes.length > 0 && <h3>What the judge found hard to read or to tell apart</h3>}
        <ul>
          {revision.judgeNotes.map((note, index) => (
            <li key={index}>
              <b>{note.what}</b> {note.text}
            </li>
          ))}
        </ul>
        {revision.whatChanged !== "" && (
          <p class="sheet-check-changed">
            <b>Changed</b> {revision.whatChanged}
          </p>
        )}
        {revision.selfCheck !== "" && <p class="sheet-check-self">{revision.selfCheck}</p>}
      </div>
    </section>
  );
}

// SheetHead draws a sheet's head: its kind and name, its revisions, its Full size, its check and its Picture, and the
// lines under it that apply: a measure's how, a restyling, and REVISED with the revision's sentence.
export function SheetHead(props: SheetHeadProps): JSX.Element {
  const { record, sheet, view, revision, onRevision, fullSize, onFullSize, pictureOpen, onPicture, whole, blueprints } =
    props;
  const [checking, setChecking] = useState(false);
  const index = sheet.revisions.findIndex((listed) => listed.number === revision);
  const shown: Revision | undefined = index < 0 ? undefined : sheet.revisions[index];
  const last: Revision | undefined = sheet.revisions.at(-1);
  const kind = kindLabels[sheet.kind] ?? sheet.kind.toUpperCase();
  const restyles = restylesOf(record, sheet);
  const roomUnder = view.roomWidth < sheet.width * 0.8;

  return (
    <section class="sheet-head" data-sheet={sheet.id}>
      <div class="sheet-head-bar">
        <h2 class="sheet-title">
          {`${kind} · ${sheet.name}`}
          {sheet.sideEffect ? " · side effect" : ""}
        </h2>
        <div class="sheet-controls">
          {view.proposal && shown !== undefined && sheet.revisions.length > 1 && (
            <span class="sheet-revisions">
              <button
                type="button"
                aria-label="The revision before"
                disabled={index <= 0}
                onClick={() => onRevision(sheet.revisions[index - 1].number)}
              >
                ‹
              </button>
              <span>{`${shown.number} of ${sheet.revisions.length}`}</span>
              <button
                type="button"
                aria-label="The revision after"
                disabled={index >= sheet.revisions.length - 1}
                onClick={() => onRevision(sheet.revisions[index + 1].number)}
              >
                ›
              </button>
            </span>
          )}
          {roomUnder && (
            <button type="button" onClick={() => onFullSize(!fullSize)}>
              {fullSize ? "Fit" : "Full size"}
            </button>
          )}
          {last !== undefined && last.selfCheck !== "" && (
            <button type="button" aria-pressed={checking ? "true" : "false"} onClick={() => setChecking(!checking)}>
              How it was checked
            </button>
          )}
          <button type="button" onClick={() => onPicture(true)}>
            Picture
          </button>
        </div>
      </div>
      {sheet.family === SheetFamily.MEASURE && sheet.how !== "" && <p class="sheet-how">{sheet.how}</p>}
      {restyles.map((restyle) => (
        <RestyleLine
          key={`${restyle.epics.join(",")}|${restyle.base}|${restyle.tip}`}
          blueprints={blueprints}
          design={record.design}
          names={restyle.epics.map((epic) => partName(record, epic)).join(" and ")}
          base={restyle.base}
          tip={restyle.tip}
        />
      ))}
      {view.proposal && shown !== undefined && shown.number > 1 && (
        <p class="sheet-revised">
          <span class="sheet-revised-tag">REVISED</span> {shown.sentence}
        </p>
      )}
      {checking && last !== undefined && last.selfCheck !== "" && (
        <CheckPanel blueprints={blueprints} design={record.design} revision={last} />
      )}
      {pictureOpen && (
        <div
          class="sheet-picture"
          role="dialog"
          aria-label={`${sheet.name}, whole`}
          data-picture
          onClick={(event) => {
            if (event.target === event.currentTarget) {
              onPicture(false);
            }
          }}
        >
          <div class="sheet-picture-panel">
            <div class="sheet-picture-bar">
              <b>{sheet.name}</b>
              <button type="button" onClick={() => onPicture(false)}>
                Close
              </button>
            </div>
            {whole}
          </div>
        </div>
      )}
    </section>
  );
}
