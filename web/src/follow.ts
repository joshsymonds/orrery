import { equals, type DescMessage, type MessageShape } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";

import type { ConversationPlace, createClients } from "./client";
import { applyDelta, type Conversation, prependOlder } from "./conversation";
import {
  ConversationStateSchema,
  EngineTextSchema,
  type OlderResponse,
  QueuedMessageSchema,
  type SessionsOlderResponse,
  type SessionsWatchConversationResponse,
  type WatchConversationResponse,
} from "./gen/orrery/v1/orrery_pb";

// Followed names the conversation follow streams. host is the host a pane runs on, which every pane call names; a
// session's is unused, since serve routes a session by its id.
export interface Followed {
  kind: "pane" | "session";
  id: string;
  host: string;
}

// Follow is what follow returns: stop ends the stream, and older asks for the page before the oldest item held.
export interface Follow {
  stop: () => void;
  older: () => void;
}

// Schedule runs run after ms and returns the function that cancels it. follow's retry wait goes through one, so a test
// can see the wait armed and end it when it chooses.
export type Schedule = (run: () => void, ms: number) => () => void;

// timerSchedule is the Schedule of a page: setTimeout, cancelled by clearTimeout.
const timerSchedule: Schedule = (run, ms) => {
  const timer = setTimeout(run, ms);
  return () => clearTimeout(timer);
};

type Delta = WatchConversationResponse | SessionsWatchConversationResponse;

// placeOf is the place a follow of row has read to, as held: a pane's by its pane and host, a session's by its id.
function placeOf(row: Followed, held: Conversation): ConversationPlace {
  const read = { transcript: held.transcript, seq: held.seq };
  return row.kind === "pane" ? { pane: row.id, host: row.host, ...read } : { session: row.id, ...read };
}

// changesDrawn is whether a delta, folded from previous into next, changes what a reader draws: it resets the held
// conversation, adds items, or changes the state, the unfinished set or the queued set. A delta that changes none of them
// is a keepalive, and reaches no onChange.
function changesDrawn(previous: Conversation | null, delta: Delta, next: Conversation): boolean {
  return (
    previous === null ||
    delta.reset ||
    delta.items.length > 0 ||
    !sameState(previous.state, next.state) ||
    !sameMessages(EngineTextSchema, previous.unfinished, next.unfinished) ||
    !sameMessages(QueuedMessageSchema, previous.queued, next.queued)
  );
}

// sameState is whether two conversation states are equal: both absent, or equal in content.
function sameState(previous: Conversation["state"], next: Conversation["state"]): boolean {
  if (previous === undefined || next === undefined) {
    return previous === next;
  }
  return equals(ConversationStateSchema, previous, next);
}

// sameMessages is whether two lists hold equal messages in the same order.
function sameMessages<Desc extends DescMessage>(
  schema: Desc,
  previous: MessageShape<Desc>[],
  next: MessageShape<Desc>[],
): boolean {
  return (
    previous.length === next.length &&
    previous.every((message, index) => {
      const other = next[index];
      return other !== undefined && equals(schema, message, other);
    })
  );
}

// FollowOptions are follow's waits and its refusal hook. retryMs is the wait before a stream that ended or failed is
// asked for again, waited through schedule. onRefused is told the server's reason when it refuses the stream as
// invalid_argument, which no retry of the same request can change.
export interface FollowOptions {
  retryMs?: number;
  schedule?: Schedule;
  onRefused?: (reason: string) => void;
}

// follow streams one row's conversation into onChange and keeps it current. A stream that ends or fails is retried
// after retryMs, waited through schedule, resuming from the held transcript and seq, so the server answers with only
// what came after. A stream the server refuses as invalid_argument is not retried: onRefused is told why, and follow
// streams nothing more until it is called again. The returned stop aborts the stream and any pending retry, and nothing reaches onChange after it.
// After each delta it folds, follow notes the place the held transcript and seq show to clients.places, which the inbox
// acknowledges. onChange is told fromDelta true for a change a delta made, and false for an older page's.
// The returned older asks for the page before the oldest item held, and prepends it when it answers. Only one page is
// asked for at a time, and none is asked for once the held conversation has no older items. A page that answers after
// stop, or after a reset changed the held transcript or oldest, is dropped. A failed_precondition answer means the
// pane's transcript changed under the page, so the history is taken to end there; any other failure leaves more as it
// was, and a later call asks again.
export function follow(
  clients: ReturnType<typeof createClients>,
  row: Followed,
  onChange: (conversation: Conversation, fromDelta: boolean) => void,
  { retryMs = 1000, schedule = timerSchedule, onRefused = () => {} }: FollowOptions = {},
): Follow {
  const controller = new AbortController();
  let held: Conversation | null = null;
  let stopped = false;
  let olderInFlight = false;
  let cancel: () => void = () => {};
  let wake: () => void = () => {};

  const pause = () =>
    new Promise<void>((resolve) => {
      wake = resolve;
      cancel = schedule(resolve, retryMs);
    });

  const streams = (): AsyncIterable<WatchConversationResponse | SessionsWatchConversationResponse> => {
    const signal = controller.signal;
    const transcript = held?.transcript ?? "";
    const after = held?.seq ?? 0n;
    if (row.kind === "pane") {
      return clients.panes.watchConversation({ pane: row.id, host: row.host, transcript, after }, { signal });
    }
    return clients.sessions.watchConversation({ id: row.id, after }, { signal });
  };

  const pump = async () => {
    while (!stopped) {
      try {
        for await (const delta of streams()) {
          if (stopped) {
            return;
          }
          const previous = held;
          const folded = applyDelta(previous, delta);
          // A delta that resets nothing and adds no items keeps the held items array it came with, so the reader does
          // not derive its rows again for it.
          const keepsItems = previous !== null && !delta.reset && delta.items.length === 0;
          const next: Conversation = keepsItems ? { ...folded, items: previous.items } : folded;
          held = next;
          // A conversation with no transcript yet has no place to have read to. The server refuses an Ack that names
          // one, and with it every Ack the page sends, so none is noted.
          if (next.transcript !== "") {
            clients.places.note(placeOf(row, next));
          }
          if (changesDrawn(previous, delta, next)) {
            onChange(next, true);
          }
        }
      } catch (error) {
        // A refused request is refused again however often it is sent, so it is reported and not retried. Any other
        // failure is retried below, with the held transcript and seq.
        const failure = ConnectError.from(error);
        if (!stopped && failure.code === Code.InvalidArgument) {
          onRefused(failure.rawMessage);
          return;
        }
      }
      if (stopped) {
        return;
      }
      await pause();
    }
  };

  // stillHolds reports whether the held conversation is still the one a page was asked of: the same transcript, with
  // the same oldest cursor. A reset that moved either makes the page's cursor wrong for it.
  const stillHolds = (asked: Conversation): boolean =>
    held !== null && held.transcript === asked.transcript && held.oldest === asked.oldest;

  const older = (): void => {
    if (stopped || held === null || !held.more || olderInFlight) {
      return;
    }
    const asked = held;
    olderInFlight = true;
    const signal = controller.signal;
    const request: Promise<SessionsOlderResponse | OlderResponse> =
      row.kind === "pane"
        ? clients.panes.older(
            { pane: row.id, host: row.host, transcript: asked.transcript, before: asked.oldest },
            { signal },
          )
        : clients.sessions.older({ id: row.id, before: asked.oldest }, { signal });
    request.then(
      (page) => {
        olderInFlight = false;
        if (stopped || !stillHolds(asked) || held === null) {
          return;
        }
        held = prependOlder(held, page);
        onChange(held, false);
      },
      (error: unknown) => {
        olderInFlight = false;
        if (stopped || !stillHolds(asked) || held === null) {
          return;
        }
        if (ConnectError.from(error).code === Code.FailedPrecondition) {
          held = { ...held, more: false };
          onChange(held, false);
        }
      },
    );
  };

  void pump();

  const stop = () => {
    stopped = true;
    cancel();
    wake();
    controller.abort();
  };

  return { stop, older };
}
