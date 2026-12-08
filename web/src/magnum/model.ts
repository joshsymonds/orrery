import { type Transport, ConnectError, createClient } from "@connectrpc/connect";

import type { BlueprintRecord } from "../gen/orrery/v1/blueprint_pb";
import { Blueprints } from "../gen/orrery/v1/blueprints_pb";
import { Field, type FieldGetResponse, FieldPieceKind, FieldPieceState } from "../gen/orrery/v1/field_pb";
import type { FieldEvent } from "../gen/orrery/v1/fieldevent_pb";

// The project's live model: its field as Field.Get gave it, with the events Field.Watch sends applied in sequence, and the
// blueprint record of each open design as Blueprints.Get gave it. Subscribers hear each change. Nothing live reads it yet:
// it is the shared state the web epics build on.

// Change is one thing the model heard: an event applied to the field, a design's blueprint loaded or refused, or a break in
// the watch that the model resumes from its last sequence.
export type Change =
  | { kind: "event"; event: FieldEvent }
  | { kind: "blueprint"; design: string }
  | { kind: "break"; reason: string };

// BlueprintLoad is the state of one design's blueprint record: being read, read, or refused with the server's reason.
export type BlueprintLoad =
  | { status: "loading" }
  | { status: "loaded"; record: BlueprintRecord | undefined }
  | { status: "failed"; reason: string };

// MagnumModel is the project's live model.
export interface MagnumModel {
  readonly project: string;
  // field is the field as the model holds it now: Field.Get's pieces, areas and clusters with the events applied.
  field(): FieldGetResponse;
  // seq is the sequence number of the last event applied, 0 before any.
  seq(): bigint;
  // blueprint is the state of a design's blueprint record, or undefined when none has been asked for.
  blueprint(design: string): BlueprintLoad | undefined;
  // subscribe registers a listener, called with each change. It returns the function that unregisters it.
  subscribe(listener: (change: Change) => void): () => void;
  // stop ends the watch and any blueprint read in flight. Nothing reaches a listener after it.
  stop(): void;
}

// Schedule runs run after ms and returns the function that cancels it. The watch's retry wait goes through one, so a test
// can see the wait armed and end it when it chooses.
export type Schedule = (run: () => void, ms: number) => () => void;

// ModelOptions are the model's waits and its first listener. onChange is registered before the watch starts, so it hears
// every change from the first one. retryMs is the wait before a watch that broke is resumed, waited through schedule.
export interface ModelOptions {
  onChange?: (change: Change) => void;
  retryMs?: number;
  schedule?: Schedule;
}

// timerSchedule is the Schedule of a page: setTimeout, cancelled by clearTimeout.
const timerSchedule: Schedule = (run, ms) => {
  const timer = setTimeout(run, ms);
  return () => clearTimeout(timer);
};

// stateWords maps the state words events carry to the piece states the field shows.
const stateWords = new Map<string, FieldPieceState>([
  ["working", FieldPieceState.WORKING],
  ["idle", FieldPieceState.IDLE],
  ["could not start", FieldPieceState.COULD_NOT_START],
  ["shaping", FieldPieceState.SHAPING],
  ["proposed", FieldPieceState.PROPOSED],
  ["open", FieldPieceState.OPEN],
  ["not started", FieldPieceState.NOT_STARTED],
  ["building", FieldPieceState.BUILDING],
  ["stalled", FieldPieceState.STALLED],
  ["needs you", FieldPieceState.NEEDS_YOU],
  ["landed", FieldPieceState.LANDED],
  ["unattached", FieldPieceState.UNATTACHED],
]);

// openModel loads project's field with Field.Get, then watches its events from sequence 0, applying each in order. Each design
// the field holds open has its blueprint record read with Blueprints.Get, and so does each design an event opens. The promise
// rejects when Field.Get fails. A watch that breaks is resumed after retryMs from the last sequence applied.
export async function openModel(
  transport: Transport,
  project: string,
  { onChange, retryMs = 1000, schedule = timerSchedule }: ModelOptions = {},
): Promise<MagnumModel> {
  const field = createClient(Field, transport);
  const blueprints = createClient(Blueprints, transport);
  const controller = new AbortController();
  const listeners = new Set<(change: Change) => void>(onChange ? [onChange] : []);
  const loads = new Map<string, BlueprintLoad>();
  let held: FieldGetResponse = await field.get({ project }, { signal: controller.signal });
  let seq = 0n;
  let stopped = false;
  let cancelWait: () => void = () => {};
  let wakeWait: () => void = () => {};

  const emit = (change: Change) => {
    for (const listener of [...listeners]) {
      listener(change);
    }
  };

  // loadBlueprint reads a design's record once. Its answer, or its refusal, is held and told to each listener.
  const loadBlueprint = (design: string) => {
    if (loads.has(design)) {
      return;
    }
    loads.set(design, { status: "loading" });
    blueprints.get({ design }, { signal: controller.signal }).then(
      (answer) => {
        if (stopped) {
          return;
        }
        loads.set(design, { status: "loaded", record: answer.record });
        emit({ kind: "blueprint", design });
      },
      (error: unknown) => {
        if (stopped) {
          return;
        }
        loads.set(design, { status: "failed", reason: ConnectError.from(error).rawMessage });
        emit({ kind: "blueprint", design });
      },
    );
  };

  // setState gives the piece its state word's state. A word the model does not know leaves the piece with no state, which the
  // field never sends.
  const setState = (id: string, word: string) => {
    const state = stateWords.get(word) ?? FieldPieceState.UNSPECIFIED;
    held = { ...held, pieces: held.pieces.map((piece) => (piece.id === id ? { ...piece, state } : piece)) };
    return state;
  };

  // apply applies one event, unless the model already holds its sequence number or a later one.
  const apply = (event: FieldEvent) => {
    if (event.seq <= seq) {
      return;
    }
    seq = event.seq;
    const payload = event.payload;
    if (payload.case === "pieceChanged") {
      const state = setState(payload.value.piece, payload.value.state);
      openedDesign(payload.value.piece, state);
    } else if (payload.case === "conversationState") {
      setState(payload.value.conversation, payload.value.state);
    }
    emit({ kind: "event", event });
  };

  // openedDesign reads a design's record when an event opens the design.
  const openedDesign = (id: string, state: FieldPieceState) => {
    const piece = held.pieces.find((listed) => listed.id === id);
    if (piece?.kind === FieldPieceKind.DESIGN && state === FieldPieceState.OPEN) {
      loadBlueprint(id);
    }
  };

  const pause = () =>
    new Promise<void>((resolve) => {
      wakeWait = resolve;
      cancelWait = schedule(resolve, retryMs);
    });

  // watch streams the events after seq and applies them. When the stream ends or fails, it waits and resumes from seq.
  const watch = async () => {
    while (!stopped) {
      let reason = "the stream ended";
      try {
        for await (const frame of field.watch({ project, afterSeq: seq }, { signal: controller.signal })) {
          if (stopped) {
            return;
          }
          if (frame.event !== undefined) {
            apply(frame.event);
          }
        }
      } catch (error) {
        if (stopped) {
          return;
        }
        reason = ConnectError.from(error).rawMessage;
      }
      if (stopped) {
        return;
      }
      emit({ kind: "break", reason });
      await pause();
    }
  };

  for (const piece of held.pieces) {
    if (piece.kind === FieldPieceKind.DESIGN && piece.state === FieldPieceState.OPEN) {
      loadBlueprint(piece.id);
    }
  }
  void watch();

  return {
    project,
    field: () => held,
    seq: () => seq,
    blueprint: (design) => loads.get(design),
    subscribe(listener) {
      listeners.add(listener);
      return () => {
        listeners.delete(listener);
      };
    },
    stop() {
      if (stopped) {
        return;
      }
      stopped = true;
      controller.abort();
      cancelWait();
      wakeWait();
      listeners.clear();
    },
  };
}
