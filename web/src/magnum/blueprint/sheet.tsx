import type { JSX } from "preact";
import { useEffect, useRef, useState } from "preact/hooks";

import type { BlueprintPin, BlueprintRecord, Sheet as SheetRecord } from "../../gen/orrery/v1/blueprint_pb";
import { askAbout, commit, escape, type Layout, open, type ShellState, shut } from "../state";
import type { Clock } from "./arriving";
import { type FormingClient, PinNote, useRevisionArrival } from "./forming";
import { SheetHead, type SheetHeadClient } from "./head";
import { type DrawnPin, type Moment, roomAtOne, scaleFor, type SheetView } from "./model";
import { Pins } from "./pins";
import { anchorOf, pinsAt, regionNamed } from "./pinstate";
import { Regions } from "./regions";
import { regionsAt } from "./regionstate";
import { TitleBlock } from "./titleblock";

// noteWidth is the width of a pin's note, which stands under its pin at the left of the room it is drawn in: at most as far left as
// keeps the whole note in the room.
const noteWidth = 344;

// fullRoomOf is the room a sheet is drawn in at its full size: the room at scale 1.0, which is roomAtOne or the sheet's own
// width where that is wider.
function fullRoomOf(sheet: SheetRecord): number {
  return Math.max(roomAtOne, sheet.width);
}

// pinNumberAt gives the number of the pin a press landed on, or null where the press was not on a pin.
function pinNumberAt(target: EventTarget | null): number | null {
  if (!(target instanceof Element)) {
    return null;
  }
  const balloon = target.closest(".pin[data-pin]");
  return balloon === null ? null : Number(balloon.getAttribute("data-pin"));
}

// stage draws a sheet's drawing and its pins at a moment, in a room of roomWidth. The pins lie over the drawing, and the pins
// no region places are listed under it. The regions are drawn by Regions, the one region code. A press on a pin calls onPress
// with the number the pin wears.
function stage(
  record: BlueprintRecord,
  sheet: SheetRecord,
  moment: Moment,
  roomWidth: number,
  view: SheetView,
  onPress?: (pin: number) => void,
): JSX.Element {
  return (
    <div
      class="sheet-stage"
      onClick={
        onPress === undefined
          ? undefined
          : (event: MouseEvent) => {
              const pin = pinNumberAt(event.target);
              if (pin !== null) {
                onPress(pin);
              }
            }
      }
    >
      <Regions record={record} sheet={sheet} moment={moment} roomWidth={roomWidth} pins={[]} title={[]} />
      <Pins
        record={record}
        sheet={sheet}
        moment={moment}
        pins={pinsAt(record, sheet.id, moment)}
        scale={scaleFor(sheet, roomWidth)}
        openedPart={view.openedPart}
        picked={view.pickedPin}
      />
    </div>
  );
}

// FormingProps are what a sheet is drawn from to form: the layout the sheet is shown in, the conversation its words go to, the
// shell's state and the way it is changed, the client the words are sent through, and the clock a revision is wiped in on. Pressing
// a pin beside the field opens its note on the shell's Esc stack; in work it sets the composer's About tag instead. A send after
// acceptance leaves its toast in the shell.
export interface FormingProps {
  layout: Layout;
  conversation: { id: string; code: string };
  shell: ShellState;
  onShell: (shell: ShellState) => void;
  blueprints: FormingClient;
  clock: Clock;
  // Under reduced motion a revision is a cut: it is drawn at once, and nothing is wiped in.
  reduced: boolean;
  // Called with a revision once it has arrived: its wipe has ended, or it was cut in.
  onArrived?: (revision: number) => void;
}

// SheetProps are what a sheet is drawn from: its record and sheet, the moment it stands at, the view the viewer has chosen,
// the client Picture is fetched through, and, when the sheet forms, what it forms with.
export interface SheetProps {
  record: BlueprintRecord;
  sheet: SheetRecord;
  moment: Moment;
  view: SheetView;
  blueprints: SheetHeadClient;
  forming?: FormingProps;
}

// noteOf gives the pin whose note is open beside the field, with the number he sees on its balloon, or null where none is open. A note
// is open only while the shell holds it, and never in work.
function noteOf(
  forming: FormingProps | undefined,
  picked: number | null,
  drawn: DrawnPin[],
): { number: number; pin: BlueprintPin } | null {
  if (forming === undefined || forming.layout === "work" || picked === null || !forming.shell.openings.includes("note")) {
    return null;
  }
  const pin = drawn.at(picked - 1)?.pin;
  return pin === undefined ? null : { number: picked, pin };
}

// Sheet draws a sheet whole at a revision and a column: its head, then its drawing with its pins and its title block. The head
// starts at the revision the sheet is drawn at and chooses the revision, the full size and the picture of the sheet whole; the
// column is the moment's, and the room is the view's, or the full size the head asks for. A revision the record gains is wiped in
// from the left (see useRevisionArrival), and a press on a pin is forming's (see FormingProps).
export function Sheet({ record, sheet, moment, view, blueprints, forming }: SheetProps): JSX.Element {
  const arrival = useRevisionArrival(moment.revision, forming === undefined || forming.reduced ? null : forming.clock);
  const [chosen, setChosen] = useState<number | null>(null);
  const [fullSize, setFullSize] = useState(false);
  const [pictureOpen, setPictureOpen] = useState(false);
  const [picked, setPicked] = useState<number | null>(view.pickedPin);
  const revision = chosen ?? arrival.drawn;
  const shown: Moment = { ...moment, revision };
  const roomWidth = fullSize ? fullRoomOf(sheet) : view.roomWidth;
  const scale = scaleFor(sheet, roomWidth);
  const noted = noteOf(forming, picked, pinsAt(record, sheet.id, shown));

  // Esc closes the note when it is the last thing the shell opened. Anything opened after it is for the shell to close, so this
  // listens only while the note is on top of the stack.
  const shellNow = forming?.shell;
  const onShell = forming?.onShell;
  const noteOnTop = shellNow?.openings.at(-1) === "note";
  useEffect(() => {
    if (shellNow === undefined || onShell === undefined || !noteOnTop) {
      return undefined;
    }
    const onKey = (event: KeyboardEvent): void => {
      if (event.key !== "Escape") {
        return;
      }
      const closed = escape(shellNow);
      if (closed !== null) {
        setPicked(null);
        onShell(closed.shell);
      }
    };
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, [shellNow, onShell, noteOnTop]);

  // press picks a pin, or lets it go when it is picked already. In work the pin is the composer's About tag, and the About tag goes
  // back to the design when the pin is let go. Beside the field the pin's note opens, or shuts with the pin.
  const press = (pin: number): void => {
    if (forming === undefined) {
      return;
    }
    const next = picked === pin ? null : pin;
    setPicked(next);
    if (forming.layout === "work") {
      forming.onShell(
        askAbout(forming.shell, {
          conversation: forming.conversation.id,
          piece: { kind: "design", id: record.design },
          pin: next,
        }),
      );
      return;
    }
    forming.onShell(next === null ? shut(forming.shell, "note") : open(forming.shell, "note"));
  };

  // cancel puts the note away, and lets its pin go.
  const cancel = (): void => {
    if (forming === undefined) {
      return;
    }
    setPicked(null);
    forming.onShell(shut(forming.shell, "note"));
  };

  // sent puts the note away once its words are stored. After acceptance the send is an engine action: its toast is committed to the
  // shell with no Undo, so nothing goes on the undo stack. Before acceptance the transcript carries the words, and no toast is left.
  const sent = (number: number): void => {
    if (forming === undefined) {
      return;
    }
    setPicked(null);
    const closed = shut(forming.shell, "note");
    forming.onShell(
      view.proposal
        ? closed
        : commit(closed, `Sent to the planner, about pin ${number}.`, {
            kind: "engine",
            action: `The note on pin ${number}`,
          }).shell,
    );
  };

  // The page is told once a revision has arrived, by the ref, so a page that re-renders does not tell it again.
  const arrivedNow = arrival.arrived;
  const onArrivedRef = useRef(forming?.onArrived);
  onArrivedRef.current = forming?.onArrived;
  useEffect(() => {
    if (arrivedNow !== null) {
      onArrivedRef.current?.(arrivedNow);
    }
  }, [arrivedNow]);
  const arrivedRevision =
    arrival.arrived === null ? undefined : sheet.revisions.find((listed) => listed.number === arrival.arrived);
  const wipe = arrival.wipe;
  const notePlace = noted === null ? undefined : anchorOf(regionNamed(sheet, noted.pin.region));
  const noteLeft = notePlace === undefined ? 0 : Math.max(0, Math.min(notePlace.x * scale, roomWidth - noteWidth));
  const body = (
    <div class="sheet-body">
      {stage(record, sheet, shown, roomWidth, { ...view, pickedPin: picked }, forming === undefined ? undefined : press)}
      {wipe !== null && (
        <div class="sheet-wipe" data-wipe={wipe.to} style={`--wipe-at:${wipe.progress * 100}%`}>
          {stage(record, sheet, { ...moment, revision: wipe.to }, roomWidth, view)}
        </div>
      )}
      {wipe !== null && <div class="sheet-wipe-rule" data-wipe-rule style={`--wipe-at:${wipe.progress * 100}%`} />}
      {noted !== null && forming !== undefined && (
        <div class="pin-note-at" style={`margin-left:${noteLeft}px`}>
          <PinNote
            key={noted.number}
            design={record.design}
            number={noted.number}
            pin={noted.pin}
            code={forming.conversation.code}
            blueprints={forming.blueprints}
            onSent={() => sent(noted.number)}
            onCancel={cancel}
          />
        </div>
      )}
      <TitleBlock record={record} sheet={sheet} regions={regionsAt(record, sheet.id, shown)} moment={shown} />
    </div>
  );
  return (
    <div class="sheet">
      <SheetHead
        record={record}
        sheet={sheet}
        view={view}
        revision={revision}
        onRevision={setChosen}
        fullSize={fullSize}
        onFullSize={setFullSize}
        pictureOpen={pictureOpen}
        onPicture={setPictureOpen}
        whole={body}
        blueprints={blueprints}
      />
      {!view.proposal && arrivedRevision !== undefined && (
        <p class="sheet-revised sheet-arrived" data-arrived={arrivedRevision.number}>
          <span class="sheet-revised-tag">REVISED</span>{" "}
          <span class="sheet-arrived-count">{`revision ${arrivedRevision.number} of ${sheet.revisions.length}`}</span>{" "}
          {arrivedRevision.sentence}
        </p>
      )}
      {body}
    </div>
  );
}

// SheetSmallProps are what a small sheet is drawn from: as Sheet's, with the width of the room it is drawn in.
export interface SheetSmallProps {
  record: BlueprintRecord;
  sheet: SheetRecord;
  moment: Moment;
  roomWidth: number;
  view: SheetView;
}

// SheetSmall draws a sheet small, for a track or a transcript card: its regions and its pins in the room it is given, with no
// head and no title block.
export function SheetSmall({ record, sheet, moment, roomWidth, view }: SheetSmallProps): JSX.Element {
  return <div class="sheet-small">{stage(record, sheet, moment, roomWidth, view)}</div>;
}

// SheetCloseUpProps are what a close-up is drawn from: as SheetSmall's, with the epics whose changes it draws.
export interface SheetCloseUpProps {
  record: BlueprintRecord;
  sheet: SheetRecord;
  moment: Moment;
  roomWidth: number;
  epics: string[];
}

// SheetCloseUp draws the regions the named epics changed, at half size or more, with the rest of the sheet faint around them.
// The changed regions and the rest are drawn by Regions, each layer in its own room, the rest faint under them.
export function SheetCloseUp({ record, sheet, moment, roomWidth, epics }: SheetCloseUpProps): JSX.Element {
  const room = Math.max(roomWidth, fullRoomOf(sheet) / 2);
  const scale = scaleFor(sheet, room);
  const changed = new Set(sheet.regions.filter((r) => r.epics.some((e) => epics.includes(e))).map((r) => r.key));
  const rest = new Set(sheet.regions.map((r) => r.key).filter((key) => !changed.has(key)));
  return (
    <div class="sheet-close-up" style={`width:${sheet.width * scale}px;height:${sheet.height * scale}px`}>
      <div class="bp-faint">
        <Regions record={record} sheet={sheet} moment={moment} roomWidth={room} pins={[]} title={[]} only={rest} />
      </div>
      <div class="bp-changed">
        <Regions record={record} sheet={sheet} moment={moment} roomWidth={room} pins={[]} title={[]} only={changed} />
      </div>
    </div>
  );
}
