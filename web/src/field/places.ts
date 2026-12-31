import { useLayoutEffect, useState } from "preact/hooks";
import { pitch } from "./grid";
import type { FieldTarget, Square } from "./types";

const cameraKey = (scope: string, project: string) => JSON.stringify(["vada.field.camera", scope, project]);

export function readCamera(scope: string, project: string): Square {
  try {
    const p = scope && project && JSON.parse(window.localStorage.getItem(cameraKey(scope, project)) ?? "null");
    if (Math.abs(p?.x) <= Number.MAX_SAFE_INTEGER && Math.abs(p?.y) <= Number.MAX_SAFE_INTEGER &&
        Number.isFinite(p.x) && Number.isFinite(p.y)) return { x: p.x, y: p.y };
  } catch { /* A damaged or disabled profile starts at the origin. */ }
  return { x: 0, y: 0 };
}

export function saveCamera(scope: string, project: string, center: Square) {
  if (!scope || !project) return;
  try {
    window.localStorage.setItem(cameraKey(scope, project), JSON.stringify(center));
    window.vadaDesktop?.flushStorage?.();
  } catch { /* Panning remains usable when storage is disabled. */ }
}

// Only opaque identity and position are persisted here. The workspace remains the
// authority for visibility, current bindings, drafts and previews.
interface Position extends FieldTarget, Square { scope: string }
type Outcome = "placed" | "occupied" | "mismatch" | "unavailable";

function openPlaces(): Promise<IDBDatabase> {
  return new Promise((resolve, reject) => {
    const request = window.indexedDB.open("vada.field", 1);
    request.onupgradeneeded = () => {
      const db = request.result;
      const store = db.createObjectStore("positions", { keyPath: ["scope", "projectId", "sessionId"] });
      store.createIndex("project", ["scope", "projectId"]);
      store.createIndex("square", ["scope", "projectId", "x", "y"], { unique: true });
    };
    request.onerror = () => reject(request.error);
    request.onsuccess = () => resolve(request.result);
  });
}

// Serialize the identity check and insert across windows. Replaying the same receipt
// succeeds, but cannot move a previous marker, including one outside the live rows.
async function claim(position: Position): Promise<Outcome> {
  const db = await openPlaces();
  try {
    return await new Promise<Outcome>((resolve, reject) => {
      const tx = db.transaction("positions", "readwrite");
      tx.onabort = () => reject(tx.error);
      let result: Outcome = "placed";
      tx.oncomplete = () => resolve(result);
      const store = tx.objectStore("positions");
      const { scope, projectId, sessionId, x, y } = position;
      const existing = store.get([scope, projectId, sessionId]);
      existing.onsuccess = () => {
        const saved: Position | undefined = existing.result;
        if (saved) {
          if (saved.x !== x || saved.y !== y) result = "mismatch";
          return;
        }
        const insert = store.add(position);
        insert.onerror = event => {
          if (insert.error?.name === "ConstraintError") {
            event.preventDefault();
            result = "occupied";
          }
        };
      };
    });
  } finally {
    db.close();
  }
}

const topic = (scope: string, project: string) => JSON.stringify(["vada.field.positions", scope, project]);

function subscribe(name: string) {
  try {
    return new window.BroadcastChannel(name);
  } catch {
    // Profiles without channels still refresh on focus and page restoration.
    return undefined;
  }
}

export async function placeSession(
  scope: string, originalProjectId: string, target: FieldTarget, square: Square,
): Promise<Outcome> {
  const { projectId, sessionId } = target;
  const { x, y } = square;
  if (!scope || !projectId || projectId !== originalProjectId || !sessionId ||
      !Number.isSafeInteger(x) || !Number.isSafeInteger(y) || x % pitch || y % pitch) return "mismatch";

  let result: Outcome;
  try {
    result = await claim({ scope, projectId, sessionId, x, y });
  } catch {
    return "unavailable";
  }
  const name = topic(scope, projectId);
  // Broadcast from the listening channel itself so it cannot receive its own
  // update. A write with no mounted view still needs to notify other windows.
  const watch = watches.get(name);
  watch?.refresh();
  const channel = watch?.channel ?? subscribe(name);
  channel?.postMessage(null);
  if (!watch?.channel) channel?.close();
  return result;
}

async function readPlaces(scope: string, project: string) {
  const db = await openPlaces();
  try {
    return await new Promise<Map<string, Square>>((resolve, reject) => {
      const store = db.transaction("positions").objectStore("positions");
      const request = store.index("project").getAll([scope, project]);
      request.onsuccess = () => resolve(new Map(request.result.map(({ sessionId, x, y }: Position) => [sessionId, { x, y }])));
      request.onerror = () => reject(request.error);
    });
  } finally {
    db.close();
  }
}

const empty: ReadonlyMap<string, Square> = new Map();

// Keep one live snapshot for the workspace and its mounted board. Stop watching
// (and discard the data) as soon as the last consumer leaves this project.
interface Snapshot {
  name: string;
  places: ReadonlyMap<string, Square>;
  state: "loading" | "ready" | "failed";
}
const pending: Snapshot = { name: "", places: empty, state: "loading" };
const watches = new Map<string, ReturnType<typeof watchPlaces>>();

function watchPlaces(name: string, scope: string, projectId: string) {
  const listeners = new Set<(snapshot: Snapshot) => void>();
  let snapshot = pending;
  let version = 0;
  const refresh = () => {
    const start = ++version;
    readPlaces(scope, projectId).catch(() => undefined).then(places => {
      if (start !== version) return;
      snapshot = places ? { name, places, state: "ready" } : { name, places: snapshot.places, state: "failed" };
      for (const update of listeners) update(snapshot);
    });
  };
  const channel = subscribe(name);
  if (channel) channel.onmessage = refresh;
  window.addEventListener("focus", refresh);
  window.addEventListener("pageshow", refresh);
  refresh();
  function listen(update: (snapshot: Snapshot) => void) {
    listeners.add(update);
    update(snapshot);
    return () => {
      listeners.delete(update);
      if (listeners.size) return;
      watches.delete(name);
      channel?.close();
      window.removeEventListener("focus", refresh);
      window.removeEventListener("pageshow", refresh);
    };
  }
  return { listen, refresh, channel };
}

export function usePlacementSnapshot(scope: string, projectId: string) {
  const name = topic(scope, projectId);
  const [snapshot, set] = useState(pending);
  useLayoutEffect(() => {
    if (!scope || !projectId) return;
    const watch = watches.get(name) ?? watchPlaces(name, scope, projectId);
    watches.set(name, watch);
    return watch.listen(set);
  }, [scope, projectId]);
  return snapshot.name === name ? snapshot : pending;
}

export function useFieldPlaces(scope: string, projectId: string): ReadonlyMap<string, Square> {
  return usePlacementSnapshot(scope, projectId).places;
}
