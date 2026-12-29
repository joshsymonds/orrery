import assert from "node:assert/strict";
import { test } from "node:test";

import { Code, ConnectError } from "@connectrpc/connect";

import { createClients, createTransport } from "./client";
import { type DeviceIdentity, type DeviceStorage, deviceIdentity, deviceName, deviceStorageKey, register } from "./device";

const origin = "https://vada.test";
const firefoxLinux = "Mozilla/5.0 (X11; Linux x86_64; rv:121.0) Gecko/20100101 Firefox/121.0";
const deviceHeader = "X-Orrery-Device";
const registerPath = "/orrery.v1.Devices/Register";
const panesPath = "/orrery.v1.Panes/List";
const sessionsPath = "/orrery.v1.Sessions/List";
const uuidPattern = /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/;

// memoryStorage is the page's local storage as a test holds it, which outlives each load of the page.
function memoryStorage(): DeviceStorage {
  const items = new Map<string, string>();
  return {
    getItem: (key) => items.get(key) ?? null,
    setItem: (key, value) => {
      items.set(key, value);
    },
  };
}

// One call the page made, as the server received it: its path, the device it named, and the status it answered with.
interface Call {
  path: string;
  device: string | null;
  status: number;
}

interface DeviceServer {
  fetch: typeof globalThis.fetch;
  // The devices the server holds. A call that names another device is refused as unauthenticated.
  registered: Set<string>;
  // The Register calls the server received, in order, as the request carried them.
  registrations: { id: string; kind: string; name: string }[];
  // Every call the page made, in order.
  calls: Call[];
  // While set, every call but Register is refused, whatever device it names.
  refuseAll: boolean;
  // While set, Register is refused.
  refuseRegister: boolean;
}

// deviceServer answers Devices.Register by holding the device it names, and answers every other call with an empty
// reply when the device it names is held, and with the code unauthenticated when it is not.
function deviceServer(): DeviceServer {
  const server: DeviceServer = {
    fetch: async (input, init) => {
      const request = new Request(input, init);
      const path = new URL(request.url).pathname;
      const device = request.headers.get(deviceHeader);
      if (path === registerPath) {
        const body = (await request.json()) as { id: string; kind: string; name: string };
        server.registrations.push({ id: body.id, kind: body.kind, name: body.name });
        server.calls.push({ path, device, status: server.refuseRegister ? 401 : 200 });
        if (server.refuseRegister) {
          return refused();
        }
        server.registered.add(body.id);
        return json({ device: { id: body.id, kind: body.kind, name: body.name } });
      }
      const held = server.registered.has(device ?? "");
      if (!held || server.refuseAll) {
        server.calls.push({ path, device, status: 401 });
        return refused();
      }
      server.calls.push({ path, device, status: 200 });
      return json({});
    },
    registered: new Set(),
    registrations: [],
    calls: [],
    refuseAll: false,
    refuseRegister: false,
  };
  return server;
}

function json(body: unknown): Response {
  return new Response(JSON.stringify(body), { status: 200, headers: { "content-type": "application/json" } });
}

function refused(): Response {
  return new Response(JSON.stringify({ code: "unauthenticated", message: "device not registered" }), {
    status: 401,
    headers: { "content-type": "application/json" },
  });
}

// load is one load of the page, as main.tsx makes it: the device its storage holds, or a new one, and the clients
// that name it, with the device registered before the page's first call.
async function load(storage: DeviceStorage, server: DeviceServer) {
  const device = deviceIdentity(storage, firefoxLinux);
  const clients = createClients(createTransport({ baseUrl: origin, fetch: server.fetch, device }));
  await register(clients.devices, device);
  return { device, clients };
}

test("DeviceWeb registers the page's device on its first load", async () => {
  const storage = memoryStorage();
  const server = deviceServer();
  const { device } = await load(storage, server);
  assert.match(device.id, uuidPattern, "the id was not minted as a random UUID");
  assert.equal(storage.getItem(deviceStorageKey), device.id, "the id was not kept in local storage");
  assert.deepEqual(server.registrations, [{ id: device.id, kind: "DEVICE_KIND_WEB", name: "Firefox on Linux" }]);
});

test("DeviceWeb registers with the ID saved by an earlier release", async () => {
  const storage = memoryStorage();
  const server = deviceServer();
  const id = "61ee0853-4c57-4895-94d7-617f2b9adf4c";
  storage.setItem("orrery.device", id);
  const { clients } = await load(storage, server);
  await clients.panes.list({});
  assert.deepEqual(server.registrations.map((registration) => registration.id), [id]);
  assert.deepEqual(server.calls.map((call) => call.device), [id, id]);
});

test("DeviceWeb registers again on a second load with the same id", async () => {
  const storage = memoryStorage();
  const server = deviceServer();
  const first = await load(storage, server);
  const second = await load(storage, server);
  assert.equal(second.device.id, first.device.id, "a later load minted another id");
  assert.deepEqual(
    server.registrations.map((registration) => registration.id),
    [first.device.id, first.device.id],
  );
});

test("DeviceWeb registers again after an unregistered refusal, then retries the call", async () => {
  const storage = memoryStorage();
  const server = deviceServer();
  const { device, clients } = await load(storage, server);
  // The server forgets the device, so its next call is refused as unregistered.
  server.registered.clear();
  const response = await clients.panes.list({});
  assert.deepEqual(response.panes, []);
  assert.deepEqual(
    server.calls.slice(1).map((call) => [call.path, call.device, call.status]),
    [
      [panesPath, device.id, 401],
      [registerPath, device.id, 200],
      [panesPath, device.id, 200],
    ],
  );
  assert.equal(server.registrations.length, 2);
});

test("DeviceWeb retries a refused call once, and a second refusal is the call's error", async () => {
  const storage = memoryStorage();
  const server = deviceServer();
  const { clients } = await load(storage, server);
  server.refuseAll = true;
  const error = await clients.panes.list({}).then(
    () => null,
    (caught: unknown) => caught,
  );
  assert.equal(ConnectError.from(error).code, Code.Unauthenticated, "the second refusal was not the call's error");
  assert.deepEqual(
    server.calls.slice(1).map((call) => call.path),
    [panesPath, registerPath, panesPath],
  );
  assert.equal(server.registrations.length, 2, "the refused call registered the device more than once");
});

test("DeviceWeb does not retry a registration the server refuses", async () => {
  const storage = memoryStorage();
  const server = deviceServer();
  server.refuseRegister = true;
  const device: DeviceIdentity = deviceIdentity(storage, firefoxLinux);
  const clients = createClients(createTransport({ baseUrl: origin, fetch: server.fetch, device }));
  const error = await register(clients.devices, device).then(
    () => null,
    (caught: unknown) => caught,
  );
  assert.equal(ConnectError.from(error).code, Code.Unauthenticated, "the refused registration was not the call's error");
  assert.deepEqual(
    server.calls.map((call) => call.path),
    [registerPath],
  );
});

test("DeviceWeb names the device id on every call", async () => {
  const storage = memoryStorage();
  const server = deviceServer();
  const { device, clients } = await load(storage, server);
  await clients.panes.list({});
  await clients.sessions.list({});
  // Each call names the id, and the server answers it: a call without the id is refused.
  assert.deepEqual(server.calls, [
    { path: registerPath, device: device.id, status: 200 },
    { path: panesPath, device: device.id, status: 200 },
    { path: sessionsPath, device: device.id, status: 200 },
  ]);
});

test("DeviceWeb names its browser and system, with a plain fallback for an unknown agent", () => {
  assert.equal(deviceName(firefoxLinux), "Firefox on Linux");
  assert.equal(
    deviceName(
      "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36",
    ),
    "Chrome on Windows",
  );
  assert.equal(
    deviceName(
      "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.1 Safari/605.1.15",
    ),
    "Safari on macOS",
  );
  assert.equal(deviceName("curl/8.5.0"), "Web browser");
});
