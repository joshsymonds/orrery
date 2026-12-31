import { create } from "@bufbuild/protobuf";
import type { Client } from "@connectrpc/connect";

import type { ConversationPlaces } from "./client";
import type { DeviceStorage } from "./device";
import {
  type AlertAck,
  AlertAckSchema,
  AlertAckState,
  type Inbox,
  type InboxTakeResponse,
} from "./gen/vada/v1/inbox_pb";
import { realClock, type SeenClock } from "./seen";

// The local storage key the seq of the last inbox item the device acknowledged is kept under, beside its device id.
export const ackedStorageKey = "vada.device.acked";

// How long the first item of a burst waits before the one Ack that acknowledges the burst is sent, so the items that
// arrive together share it.
export const ackDelayMs = 100;

// How long a stream waits after it drops or errors before it opens Take again, and how long an Ack the server refused
// waits before it is sent again.
export const retryDelayMs = 1000;

// The part of the inbox client the reader uses.
export type InboxClient = Pick<Client<typeof Inbox>, "take" | "ack">;

// The clock the reader times its Acks, its reopens and its retries on.
type InboxClock = Pick<SeenClock, "setTimeout" | "clearTimeout">;

// A timer the reader has set and may still cancel: handle is what the clock returned for it.
type Timer = { handle: unknown };

// InboxReader is what watchInbox returns: seen acks the alerts the owner has seen, and stop ends the reader.
export interface InboxReader {
  // seen acks each alert in ids as seen at at, unix seconds, in one Ack sent now. An Ack the server refuses is kept and
  // sent again after retryDelayMs, with the seen acks made since, until the server takes one.
  seen(ids: readonly string[], at: bigint): void;
  // stop aborts the open Take, cancels every pending timer, and makes later seen calls send nothing.
  stop(): void;
}

// storedAcked is the seq storage keeps as acknowledged, or 0 when it keeps none.
function storedAcked(storage: DeviceStorage | null): bigint {
  const kept = storage?.getItem(ackedStorageKey) ?? "";
  return /^\d+$/.test(kept) ? BigInt(kept) : 0n;
}

// keepAcked keeps seq as acknowledged. With storage that refuses the write, the seq lasts this load, and the next load
// takes the items after an earlier seq, which the server then takes again.
function keepAcked(storage: DeviceStorage | null, seq: bigint): void {
  try {
    storage?.setItem(ackedStorageKey, seq.toString());
  } catch {
    // The browser refused the write, so the seq is kept for this load only.
  }
}

// cancel ends timer when it is still waiting.
function cancel(clock: InboxClock, timer: Timer | undefined): void {
  if (timer !== undefined) {
    clock.clearTimeout(timer.handle);
  }
}

// watchInbox takes the inbox items from inbox in sequence order and hands each one that is not a keepalive to listener.
// It opens Take after the seq storage keeps as acknowledged. The items taken in a burst share one Ack with the
// conversation places noted in places, sent ackDelayMs after the first of them. That Ack names the newest seq taken and
// carries the newest place of each conversation in places. Once it lands, the seq it names is kept as acknowledged and
// the places it carried are dropped from places. A stream that drops or errors reopens from the acknowledged seq after
// retryDelayMs. An Ack that fails keeps its places, and is sent again after retryDelayMs, so the items it named are
// acknowledged by a later Ack or taken again after a drop.
// It returns the reader that seen and stop act through: seen sends the alerts the owner has seen, and stop ends the
// reader.
export function watchInbox(
  inbox: InboxClient,
  storage: DeviceStorage | null,
  places: ConversationPlaces,
  listener: (response: InboxTakeResponse) => void,
  clock: InboxClock = realClock,
  device?: { locks: LockManager; channel: BroadcastChannel },
): InboxReader {
  let acked = storedAcked(storage);
  // The newest seq taken, which the next through-Ack names.
  let taken = acked;
  // The timer that sends the through-Ack: the burst's window, or the wait before a refused through-Ack is sent again.
  let ackTimer: Timer | undefined;
  // The seen acks the server has not taken yet, and the timer that sends them again after a refusal.
  let seenPending: AlertAck[] = [];
  let seenTimer: Timer | undefined;
  // The timer that opens Take again after a stream ends.
  let reopenTimer: Timer | undefined;
  let stopped = false;
  const aborter = new AbortController();

  // flush sends one Ack through the newest seq taken, carrying the places held, unless it would name no seq past the
  // acknowledged one and carry no place.
  const flush = (): void => {
    ackTimer = undefined;
    const through = taken;
    const carried = places.take();
    if (through <= acked && carried.length === 0) {
      return;
    }
    void inbox.ack({ through, conversations: carried }).then(
      () => {
        places.landed(carried);
        if (through > acked && (!device || !stopped)) {
          acked = through;
          keepAcked(storage, through);
        }
      },
      () => {
        if (ackTimer === undefined && !stopped) {
          ackTimer = { handle: clock.setTimeout(flush, retryDelayMs) };
        }
      },
    );
  };

  // waitForAck arms the one Ack of a burst, unless an Ack is waiting already or the reader is stopped.
  const waitForAck = (): void => {
    if (stopped) {
      return;
    }
    if (ackTimer === undefined) {
      ackTimer = { handle: clock.setTimeout(flush, ackDelayMs) };
    }
  };

  // taking records that the item at seq was taken, and waits an Ack for the burst it is in.
  const taking = (seq: bigint): void => {
    if (stopped) {
      return;
    }
    taken = seq;
    waitForAck();
  };

  const unlisten = places.listen(waitForAck);
  // Followers still send their own seen and conversation acknowledgements.
  // Only the owner advances through, after distributing each item.
  if (device) device.channel.onmessage = (event: MessageEvent<InboxTakeResponse>) => {
    if (!stopped) listener(event.data);
  };

  // sendSeen sends every seen ack the server has not taken, in one Ack. A refused Ack keeps them and schedules their
  // send again after retryDelayMs, unless a send is scheduled already.
  const sendSeen = (): void => {
    if (seenPending.length === 0) {
      return;
    }
    const alerts = seenPending.slice();
    void inbox.ack({ alerts }).then(
      () => {
        seenPending = seenPending.filter((ack) => !alerts.includes(ack));
      },
      () => {
        if (seenTimer === undefined && !stopped) {
          seenTimer = { handle: clock.setTimeout(retrySeen, retryDelayMs) };
        }
      },
    );
  };

  // retrySeen sends the seen acks again once their retry delay has passed.
  const retrySeen = (): void => {
    seenTimer = undefined;
    sendSeen();
  };

  // seen records each alert in ids as seen at at, and sends now every seen ack the server has not taken. That Ack
  // takes the place of a retry waiting, since it carries the same acks.
  const seen = (ids: readonly string[], at: bigint): void => {
    if (stopped) {
      return;
    }
    for (const alertId of ids) {
      seenPending.push(create(AlertAckSchema, { alertId, state: AlertAckState.SEEN, time: at }));
    }
    cancel(clock, seenTimer);
    seenTimer = undefined;
    sendSeen();
  };

  // stop ends the reader: it aborts Take, cancels the timers that wait, and sends nothing more.
  const stop = (): void => {
    stopped = true;
    aborter.abort();
    device?.channel.close();
    unlisten();
    cancel(clock, ackTimer);
    ackTimer = undefined;
    cancel(clock, seenTimer);
    seenTimer = undefined;
    cancel(clock, reopenTimer);
    reopenTimer = undefined;
  };

  // pause resolves once the reopen timer has waited ms. stop cancels that timer, and the wait then never resolves.
  const pause = (ms: number): Promise<void> =>
    new Promise((resolve) => {
      reopenTimer = {
        handle: clock.setTimeout(() => {
          reopenTimer = undefined;
          resolve();
        }, ms),
      };
    });

  // take opens Take from the acknowledged seq, and opens it again from there each time the stream ends. A stream that
  // errors ends as a drop does, and stop ends the stream without reopening it.
  const take = async (): Promise<void> => {
    for (;;) {
      try {
        for await (const response of inbox.take({ after: acked }, { signal: aborter.signal })) {
          if (stopped) {
            return;
          }
          if (response.item.case === "none") {
            continue;
          }
          device?.channel.postMessage(response);
          listener(response);
          taking(response.seq);
        }
      } catch {
        // The stream failed, which reopens it below as a drop does. stop aborts it too, and that is not a failure to
        // reopen from.
      }
      if (stopped) {
        return;
      }
      await pause(retryDelayMs);
    }
  };
  if (device) {
    // Only windows that can receive each other's broadcasts should compete for the same Take.
    const acquire = () => device.locks.request(device.channel.name, { signal: aborter.signal }, async () => {
      if (stopped) return;
      acked = storedAcked(storage);
      taken = acked;
      // A cancelled retry timer need not resolve before ownership passes.
      await Promise.race([take(), new Promise<void>(resolve => {
        aborter.signal.addEventListener("abort", () => resolve(), { once: true });
      })]);
    }).catch(() => {
      if (!stopped) reopenTimer = { handle: clock.setTimeout(acquire, retryDelayMs) };
    });
    void acquire();
  } else {
    void take();
  }

  return { seen, stop };
}
