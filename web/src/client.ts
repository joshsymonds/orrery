import type { MessageInitShape } from "@bufbuild/protobuf";
import { Code, ConnectError, createClient, type Interceptor, type Transport } from "@connectrpc/connect";
import { createConnectTransport } from "@connectrpc/connect-web";

import { type DeviceIdentity, type DeviceStorage, pageDevice, pageStorage, register } from "./device";
import { Accounts, Routes } from "./gen/orrery/v1/accounts_pb";
import { Contracts } from "./gen/orrery/v1/contracts_pb";
import { Delivery } from "./gen/orrery/v1/delivery_pb";
import { Proofs } from "./gen/orrery/v1/proofs_pb";
import { Designs } from "./gen/orrery/v1/designs_pb";
import { Epics, Evidence, Steps } from "./gen/orrery/v1/epics_pb";
import { ConversationAckSchema, Devices, Inbox } from "./gen/orrery/v1/inbox_pb";
import { Notices } from "./gen/orrery/v1/notice_pb";
import { Control, Events, Host, Panes, Picker, Presence, Sessions } from "./gen/orrery/v1/orrery_pb";
import { Usage } from "./gen/orrery/v1/usage_pb";
import { createOutbox, type OutboxClock } from "./outbox";
import { realClock } from "./seen";

// The header internal/server/server.go requires on every request, so the serve guard admits it. Its value only has
// to be non-empty.
const clientHeader = "X-Orrery-Client";
const clientValue = "orrery web";

const addClientHeader: Interceptor = (next) => (req) => {
  req.header.set(clientHeader, clientValue);
  return next(req);
};

// The header a call names its device in, as internal/clientinbox.HeaderDevice gives it.
const deviceHeader = "X-Orrery-Device";

// addDeviceHeader names device on every call. A call that serve refuses as unauthenticated, because the device it names
// is not registered, registers the device again and is retried once; a second refusal is the call's error. A Register
// call is never retried, so a refused registration is the answer it gets.
function addDeviceHeader(device: DeviceIdentity, registerDevice: () => Promise<void>): Interceptor {
  return (next) => async (req) => {
    req.header.set(deviceHeader, device.id);
    try {
      return await next(req);
    } catch (error) {
      if (req.service.typeName === Devices.typeName || ConnectError.from(error).code !== Code.Unauthenticated) {
        throw error;
      }
    }
    await registerDevice();
    return next(req);
  };
}

export interface TransportOptions {
  // The server every call goes to. Defaults to the page's own origin.
  baseUrl?: string;
  // Replaces the global fetch, so a test can answer calls without a network.
  fetch?: typeof globalThis.fetch;
  // The device every call names. Defaults to this page's device, as pageDevice gives it.
  device?: DeviceIdentity;
}

export function createTransport(options: TransportOptions = {}): Transport {
  const device = options.device ?? pageDevice();
  // The retry registers through this transport, so the transport is named before the interceptor that uses it runs.
  const transport: Transport = createConnectTransport({
    baseUrl: options.baseUrl ?? window.location.origin,
    fetch: options.fetch,
    interceptors: [addClientHeader, addDeviceHeader(device, () => register(createClient(Devices, transport), device))],
  });
  return transport;
}

// ConversationPlace is a conversation's place as ConversationAck names it: a pane by pane and host, or a session by
// session alone, with the transcript and seq the page has read to.
export type ConversationPlace = MessageInitShape<typeof ConversationAckSchema>;

// placeKey is the conversation a place is of: a pane by its host and pane, a session by its id.
function placeKey(place: ConversationPlace): string {
  return place.session ? JSON.stringify(["session", place.session]) : JSON.stringify(["pane", place.host, place.pane]);
}

// ConversationPlaces is the sink of the places a page's conversation follows have read to. note keeps a place as the
// newest of its conversation, replacing an earlier one not yet acknowledged, and calls the listener. take returns the
// places kept, for an Ack to carry. landed drops the places an Ack carried once it has landed, keeping any a later note
// replaced.
export class ConversationPlaces {
  private readonly kept = new Map<string, ConversationPlace>();
  private listener: (() => void) | null = null;

  note(place: ConversationPlace): void {
    this.kept.set(placeKey(place), place);
    this.listener?.();
  }

  // listen sets the listener each note calls. It calls the listener at once when places are kept already, so a note
  // made before the listener was set is still acknowledged.
  listen(listener: () => void): () => void {
    this.listener = listener;
    if (this.kept.size > 0) {
      listener();
    }
    return () => {
      if (this.listener === listener) this.listener = null;
    };
  }

  take(): ConversationPlace[] {
    return [...this.kept.values()];
  }

  landed(carried: ConversationPlace[]): void {
    for (const place of carried) {
      const key = placeKey(place);
      if (this.kept.get(key) === place) {
        this.kept.delete(key);
      }
    }
  }
}

export interface ClientsOptions {
  // The storage the outbox keeps its device_seq in. Defaults to the page's local storage, or none where the browser
  // refuses it.
  storage?: DeviceStorage | null;
  // The clock the outbox composes its messages on. Defaults to real time.
  clock?: OutboxClock;
}

export function createClients(transport: Transport, options: ClientsOptions = {}) {
  const inbox = createClient(Inbox, transport);
  return {
    panes: createClient(Panes, transport),
    sessions: createClient(Sessions, transport),
    events: createClient(Events, transport),
    control: createClient(Control, transport),
    picker: createClient(Picker, transport),
    epics: createClient(Epics, transport),
    contracts: createClient(Contracts, transport),
    delivery: createClient(Delivery, transport),
    proofs: createClient(Proofs, transport),
    designs: createClient(Designs, transport),
    evidence: createClient(Evidence, transport),
    steps: createClient(Steps, transport),
    presence: createClient(Presence, transport),
    notices: createClient(Notices, transport),
    host: createClient(Host, transport),
    accounts: createClient(Accounts, transport),
    routes: createClient(Routes, transport),
    usage: createClient(Usage, transport),
    devices: createClient(Devices, transport),
    inbox,
    places: new ConversationPlaces(),
    outbox: createOutbox(
      inbox,
      options.storage === undefined ? pageStorage() : options.storage,
      options.clock ?? realClock,
    ),
  };
}
