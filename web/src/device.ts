import type { Client } from "@connectrpc/connect";

import { DeviceKind, Devices } from "./gen/orrery/v1/inbox_pb";

// The local storage key the page keeps its device id under.
export const deviceStorageKey = "orrery.device";

// The storage a device id is kept in: the part of local storage the page reads and writes.
export type DeviceStorage = Pick<Storage, "getItem" | "setItem"> & Partial<Pick<Storage, "key" | "length" | "removeItem">>;

// DeviceIdentity is a device as the page is: the id every call names it by, and the name it registers under.
export interface DeviceIdentity {
  id: string;
  name: string;
}

// deviceID returns the id storage keeps, and mints and keeps one when it keeps none. With no storage, or storage that
// refuses the write, the id lasts this load only.
export function deviceID(storage: DeviceStorage | null): string {
  const kept = storage?.getItem(deviceStorageKey) ?? "";
  if (kept !== "") {
    return kept;
  }
  const id = crypto.randomUUID();
  try {
    storage?.setItem(deviceStorageKey, id);
  } catch {
    // The browser refused the write, so the next load mints another id, as it does with no storage at all.
  }
  return id;
}

// The names each part of a user agent gives, the first match of each list winning. Edge and Opera agents also name
// Chrome, and Chrome and Android agents also name Safari and Linux, so the more specific names come first.
const browsers: [RegExp, string][] = [
  [/Edg(?:e|A|iOS)?\//, "Edge"],
  [/OPR\/|Opera/, "Opera"],
  [/Firefox\/|FxiOS\//, "Firefox"],
  [/Chrome\/|CriOS\//, "Chrome"],
  [/Version\/.*Safari\//, "Safari"],
];
const systems: [RegExp, string][] = [
  [/Android/, "Android"],
  [/iPhone|iPad|iPod/, "iOS"],
  [/CrOS/, "ChromeOS"],
  [/Windows/, "Windows"],
  [/Macintosh|Mac OS X/, "macOS"],
  [/Linux/, "Linux"],
];

// firstNamed is the name of the first pattern in names that userAgent matches, or "" when none does.
function firstNamed(userAgent: string, names: [RegExp, string][]): string {
  return names.find(([pattern]) => pattern.test(userAgent))?.[1] ?? "";
}

// deviceName names a device for its browser and system from its user agent, such as "Firefox on Linux". A browser the
// agent does not name is "Web browser", and a system it does not name is left out.
export function deviceName(userAgent: string): string {
  const browser = firstNamed(userAgent, browsers) || "Web browser";
  const system = firstNamed(userAgent, systems);
  return system === "" ? browser : `${browser} on ${system}`;
}

// deviceIdentity is the device a page is, given the storage its id is kept in and the agent its browser names it by.
export function deviceIdentity(storage: DeviceStorage | null, userAgent: string): DeviceIdentity {
  return { id: deviceID(storage), name: deviceName(userAgent) };
}

// pageStorage is the page's local storage, or null where the browser refuses to give it.
export function pageStorage(): DeviceStorage | null {
  try {
    return window.localStorage;
  } catch {
    return null;
  }
}

// pageDevice is this page's device: its id kept in the page's local storage, and the name its browser gives.
export function pageDevice(): DeviceIdentity {
  return deviceIdentity(pageStorage(), globalThis.navigator?.userAgent ?? "");
}

// register records device with the server, as Devices.Register does, as a web device. The answer, the device as the
// server stored it, is not read.
export async function register(devices: Client<typeof Devices>, device: DeviceIdentity): Promise<void> {
  await devices.register({ id: device.id, kind: DeviceKind.WEB, name: device.name });
}
