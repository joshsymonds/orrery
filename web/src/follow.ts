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

// Both Older RPCs accept up to 100 items. Leave the first paint on the smaller watch reset.
const historyLimit = 100;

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

// Trouble is what keeps a followed conversation from being current, as its reader says it. refused is the server's
// reason for refusing the stream as invalid_argument, which no retry of the same request can change. failing is the
// reason the last attempt at the stream failed, while follow tries it again. older is the reason the last page asked for
// before the oldest item failed. Each is "" when there is none.
export interface Trouble {
  refused: string;
  failing: string;
  older: string;
}

// noTrouble is the Trouble of a conversation nothing keeps from being current.
export const noTrouble: Trouble = { refused: "", failing: "", older: "" };

// reasonOf is what a reader says of a failed call: the server's message, or its code's name on the wire, such as
// failed_precondition, when it sent none.
function reasonOf(failure: ConnectError): string {
  if (failure.rawMessage !== "") {
    return failure.rawMessage;
  }
  return Code[failure.code].replace(/([a-z])([A-Z])/g, "$1_$2").toLowerCase();
}

// FollowOptions are follow's waits and its trouble hook. retryMs is the first wait before a stream that ended or failed
// is asked for again, waited through schedule; each further attempt that receives nothing waits twice as long as the
// one before it, up to retryCapMs, and any message received sets the wait back to retryMs. onTrouble is told the
// followed conversation's Trouble each time it changes.
export interface FollowOptions {
  retryMs?: number;
  retryCapMs?: number;
  schedule?: Schedule;
  onTrouble?: (trouble: Trouble) => void;
}

// follow streams one row's conversation into onChange and keeps it current. A stream that ends or fails is retried
// after a wait through schedule, resuming from the held transcript and seq, so the server answers with only what came
// after. The wait starts at retryMs, doubles for each attempt that receives nothing up to retryCapMs, and goes back to
// retryMs once a message arrives. A failure's reason reaches onTrouble as failing, and the next message received
// clears it. A stream the server refuses as invalid_argument is not retried: onTrouble is told why as refused, and follow
// streams nothing more until it is called again. The returned stop aborts the stream and any pending retry, and nothing
// reaches onChange or onTrouble after it.
// After each delta it folds, follow notes the place the held transcript and seq show to clients.places, which the inbox
// acknowledges. onChange is told fromDelta true for a change a delta made, and false for an older page's.
// The returned older asks for the page before the oldest item held, and prepends it when it answers. Only one page is
// asked for at a time, and none is asked for once the held conversation has no older items. A page that answers after
// stop, or after a reset changed the held transcript or oldest, is dropped. A failed_precondition answer means the
// pane's transcript changed under the page, so the history is taken to end there; any other failure leaves more as it
// was, its reason reaches onTrouble as older, and a later call asks again and clears it.
export function follow(
  clients: ReturnType<typeof createClients>,
  row: Followed,
  onChange: (conversation: Conversation, fromDelta: boolean) => void,
  { retryMs = 1000, retryCapMs = 30_000, schedule = timerSchedule, onTrouble = () => {} }: FollowOptions = {},
): Follow {
  const controller = new AbortController();
  let held: Conversation | null = null;
  let stopped = false;
  let olderInFlight = false;
  let cancel: () => void = () => {};
  let wake: () => void = () => {};
  let wait = retryMs;
  let trouble = noTrouble;

  // tell folds change into the trouble held and tells onTrouble when that changes what it says.
  const tell = (change: Partial<Trouble>): void => {
    const next = { ...trouble, ...change };
    if (stopped || (next.refused === trouble.refused && next.failing === trouble.failing && next.older === trouble.older)) {
      return;
    }
    trouble = next;
    onTrouble(next);
  };

  const pause = () =>
    new Promise<void>((resolve) => {
      wake = resolve;
      cancel = schedule(resolve, wait);
      wait = Math.min(wait * 2, retryCapMs);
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
          wait = retryMs;
          tell({ failing: "" });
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
        // failure is reported while it is retried below, with the held transcript and seq.
        const failure = ConnectError.from(error);
        if (!stopped && failure.code === Code.InvalidArgument) {
          tell({ refused: failure.rawMessage, failing: "" });
          return;
        }
        tell({ failing: reasonOf(failure) });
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
    tell({ older: "" });
    const signal = controller.signal;
    const request: Promise<SessionsOlderResponse | OlderResponse> =
      row.kind === "pane"
        ? clients.panes.older(
            { pane: row.id, host: row.host, transcript: asked.transcript, before: asked.oldest, limit: historyLimit },
            { signal },
          )
        : clients.sessions.older({ id: row.id, before: asked.oldest, limit: historyLimit }, { signal });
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
        const failure = ConnectError.from(error);
        if (failure.code === Code.FailedPrecondition) {
          held = { ...held, more: false };
          onChange(held, false);
          return;
        }
        tell({ older: reasonOf(failure) });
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
