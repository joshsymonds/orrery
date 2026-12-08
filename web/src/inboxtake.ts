import type { Client } from "@connectrpc/connect";

import type { ConversationPlaces } from "./client";
import type { DeviceStorage } from "./device";
import type { Inbox, InboxTakeResponse } from "./gen/orrery/v1/inbox_pb";
import { realClock, type SeenClock } from "./seen";

// The local storage key the seq of the last inbox item the device acknowledged is kept under, beside its device id.
export const ackedStorageKey = "orrery.device.acked";

// How long the first item of a burst waits before the one Ack that acknowledges the burst is sent, so the items that
// arrive together share it.
export const ackDelayMs = 100;

// How long a stream waits after it drops or errors before it opens Take again, and how long an Ack the server refused
// waits before it is sent again.
export const retryDelayMs = 1000;

// The part of the inbox client the reader uses.
export type InboxClient = Pick<Client<typeof Inbox>, "take" | "ack">;

// The clock the reader times its Acks and its reopens on.
type InboxClock = Pick<SeenClock, "setTimeout">;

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

// pause resolves once clock has waited ms.
function pause(clock: InboxClock, ms: number): Promise<void> {
  return new Promise((resolve) => {
    clock.setTimeout(() => resolve(), ms);
  });
}

// watchInbox takes the inbox items from inbox in sequence order and hands each one that is not a keepalive to listener.
// It opens Take after the seq storage keeps as acknowledged. The items taken in a burst share one Ack with the
// conversation places noted in places, sent ackDelayMs after the first of them. That Ack names the newest seq taken and
// carries the newest place of each conversation in places. Once it lands, the seq it names is kept as acknowledged and
// the places it carried are dropped from places. A stream that drops or errors reopens from the acknowledged seq after
// retryDelayMs. An Ack that fails keeps its places, and is sent again after retryDelayMs, so the items it named are
// acknowledged by a later Ack or taken again after a drop.
export function watchInbox(
  inbox: InboxClient,
  storage: DeviceStorage | null,
  places: ConversationPlaces,
  listener: (response: InboxTakeResponse) => void,
  clock: InboxClock = realClock,
): void {
  let acked = storedAcked(storage);
  // The newest seq taken, which the next Ack names.
  let taken = acked;
  // Whether an Ack is waiting on the clock to be sent.
  let ackWaiting = false;

  // flush sends one Ack through the newest seq taken, carrying the places held, unless it would name no seq past the
  // acknowledged one and carry no place.
  const flush = (): void => {
    ackWaiting = false;
    const through = taken;
    const carried = places.take();
    if (through <= acked && carried.length === 0) {
      return;
    }
    void inbox.ack({ through, conversations: carried }).then(
      () => {
        places.landed(carried);
        if (through > acked) {
          acked = through;
          keepAcked(storage, through);
        }
      },
      () => {
        if (!ackWaiting) {
          ackWaiting = true;
          clock.setTimeout(flush, retryDelayMs);
        }
      },
    );
  };

  // waitForAck arms the one Ack of a burst, unless an Ack is waiting already.
  const waitForAck = (): void => {
    if (!ackWaiting) {
      ackWaiting = true;
      clock.setTimeout(flush, ackDelayMs);
    }
  };

  // taking records that the item at seq was taken, and waits an Ack for the burst it is in.
  const taking = (seq: bigint): void => {
    taken = seq;
    waitForAck();
  };

  places.listen(waitForAck);

  // take opens Take from the acknowledged seq, and opens it again from there each time the stream ends. A stream that
  // errors ends as a drop does.
  const take = async (): Promise<void> => {
    for (;;) {
      try {
        for await (const response of inbox.take({ after: acked })) {
          if (response.item.case === "none") {
            continue;
          }
          listener(response);
          taking(response.seq);
        }
      } catch {
        // The stream failed, which reopens it below as a drop does.
      }
      await pause(clock, retryDelayMs);
    }
  };
  void take();
}
