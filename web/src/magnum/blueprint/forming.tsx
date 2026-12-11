import { type Client, ConnectError } from "@connectrpc/connect";
import type { JSX } from "preact";
import { useEffect, useRef, useState } from "preact/hooks";

import type { BlueprintPin } from "../../gen/orrery/v1/blueprint_pb";
import type { Blueprints } from "../../gen/orrery/v1/blueprints_pb";
import type { Clock } from "./arriving";

// Forming (INTERACTIONS 14.8) is the owner's words on a pin, and a revision arriving. The note under a pin is PinNote; the words
// go to the design through Blueprints.Comment. A revision is drawn again from the left behind a bright rule over wipeMs, read from
// the clock it is given: this module only says how far the wipe has come, and when it settles.

// FormingClient is the part of Blueprints a note sends its words through.
export type FormingClient = Pick<Client<typeof Blueprints>, "comment">;

// wipeMs is how long a revision takes to be drawn again from the left, as INTERACTIONS 14.8 has it.
const wipeMs = 900;

// frameMs is how often the sheet is drawn again while a wipe runs, so its progress is drawn as the clock goes on.
const frameMs = 16;

// Arrival is a sheet's revision as it arrives: the revision its drawing settled at, the wipe that draws a later one and how far it
// has come, and the last revision that has arrived, or null before any has.
export interface Arrival {
  drawn: number;
  wipe: { to: number; progress: number } | null;
  arrived: number | null;
}

// Wipe is a revision being drawn again: the revision it draws, and when on the clock it began.
interface Wipe {
  to: number;
  start: number;
}

// useRevisionArrival follows the revision a sheet is drawn at. A later revision is wiped in over wipeMs on the clock; with no clock
// (reduced motion, or none given) it is a cut, drawn at once. A revision the sheet already holds at mount is drawn, not arrived.
export function useRevisionArrival(revision: number, clock: Clock | null): Arrival {
  const [settled, setSettled] = useState(revision);
  const [arrived, setArrived] = useState<number | null>(null);
  const [wiping, setWiping] = useState<Wipe | null>(null);
  const [, setTick] = useState(0);

  // An arrival starts when the record holds a later revision than the one drawn. Without a clock it is cut: the revision it is
  // at is settled at once, and a wipe already running is brought to its end.
  useEffect(() => {
    if (clock === null) {
      if (wiping !== null) {
        setWiping(null);
        setSettled(wiping.to);
        setArrived(wiping.to);
      } else if (revision > settled) {
        setSettled(revision);
        setArrived(revision);
      }
      return;
    }
    if (revision > settled && wiping === null) {
      setWiping({ to: revision, start: clock.now() });
    }
  }, [clock, revision, settled, wiping]);

  // A running wipe is drawn again every frame, and settles when wipeMs has passed. Each frame waits no longer than the wipe has
  // left, so the wipe settles at wipeMs exactly.
  useEffect(() => {
    if (clock === null || wiping === null) {
      return undefined;
    }
    let cancel: (() => void) | undefined;
    const frame = (): void => {
      const elapsed = clock.now() - wiping.start;
      if (elapsed >= wipeMs) {
        setSettled(wiping.to);
        setArrived(wiping.to);
        setWiping(null);
        return;
      }
      setTick((n) => n + 1);
      cancel = clock.after(Math.min(frameMs, wipeMs - elapsed), frame);
    };
    cancel = clock.after(Math.min(frameMs, wipeMs), frame);
    return () => cancel?.();
  }, [clock, wiping]);

  if (clock === null) {
    return { drawn: revision, wipe: null, arrived };
  }
  if (wiping === null) {
    return { drawn: settled, wipe: null, arrived };
  }
  const progress = Math.min(1, (clock.now() - wiping.start) / wipeMs);
  return { drawn: settled, wipe: { to: wiping.to, progress }, arrived };
}

// PinNoteProps are what a pin's note is drawn from: the design it is about, the pin and the number it wears on its balloon, the code of
// the conversation the words go to, the client they are sent through, and what is done once they are stored or cancelled.
export interface PinNoteProps {
  design: string;
  number: number;
  pin: BlueprintPin;
  code: string;
  blueprints: FormingClient;
  onSent: () => void;
  onCancel: () => void;
}

// PinNote is the note opened under a pin: ON PIN and the pin's words, a box for his words, Cancel, and Send to the conversation's code,
// dim while the box is empty. Enter sends the words through Blueprints.Comment, and Shift+Enter starts a new line. A send that is not
// stored says why, and the words stay in the box. Escape is the shell's to close: the sheet that holds the note puts it away.
export function PinNote({ design, number, pin, code, blueprints, onSent, onCancel }: PinNoteProps): JSX.Element {
  const [words, setWords] = useState("");
  const [sending, setSending] = useState(false);
  const [failure, setFailure] = useState<string | null>(null);
  const field = useRef<HTMLTextAreaElement>(null);
  const mounted = useRef(true);
  useEffect(() => {
    field.current?.focus();
    return () => {
      mounted.current = false;
    };
  }, []);
  const text = words.trim();
  const empty = text === "";
  const send = (): void => {
    if (empty || sending) {
      return;
    }
    setSending(true);
    setFailure(null);
    blueprints.comment({ design, pin: pin.number, words: text }).then(
      () => onSent(),
      (error: unknown) => {
        if (mounted.current) {
          setSending(false);
          setFailure(ConnectError.from(error).rawMessage);
        }
      },
    );
  };
  return (
    <div class="pin-note" data-pin-note={number}>
      <p class="pin-note-label">
        <b>{`ON PIN ${number}`}</b> <span>{pin.words}</span>
      </p>
      <textarea
        ref={field}
        rows={2}
        placeholder="Say what should change"
        value={words}
        disabled={sending}
        onInput={(event) => setWords(event.currentTarget.value)}
        onKeyDown={(event) => {
          if (event.key === "Enter" && !event.shiftKey) {
            event.preventDefault();
            send();
          }
        }}
      />
      {failure !== null && (
        <p class="pin-note-failed" role="alert">
          {`Not sent: ${failure}`}
        </p>
      )}
      <div class="pin-note-buttons">
        <button type="button" onClick={onCancel}>
          Cancel
        </button>
        <button
          type="button"
          class={empty ? "pin-note-send dim" : "pin-note-send"}
          disabled={empty || sending}
          onClick={send}
        >
          {`Send to ${code}`}
        </button>
      </div>
    </div>
  );
}
