import { Code, ConnectError, createClient, type Interceptor, type Transport } from "@connectrpc/connect";
import { createConnectTransport } from "@connectrpc/connect-web";

import { type DeviceIdentity, type DeviceStorage, pageDevice, pageStorage, register } from "./device";
import { Accounts, Routes } from "./gen/orrery/v1/accounts_pb";
import { Contracts } from "./gen/orrery/v1/contracts_pb";
import { Designs } from "./gen/orrery/v1/designs_pb";
import { Epics, Evidence, Steps } from "./gen/orrery/v1/epics_pb";
import { Devices, Inbox } from "./gen/orrery/v1/inbox_pb";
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
    outbox: createOutbox(
      inbox,
      options.storage === undefined ? pageStorage() : options.storage,
      options.clock ?? realClock,
    ),
  };
}
