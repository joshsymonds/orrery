import { type DeviceStorage, deviceStorageKey } from "./device";
import { type MessageReceipt, ReceiptState } from "./gen/vada/v1/inbox_pb";

// One entry per message so simultaneous windows never replace each other's sends.
// The desktop already saves the draft. Keep only its digest, with no text, until
// Send accepts it and the pane clears its draft.
export interface SayDraft {
  pane: string;
  text: string;
  digest?: string;
  tabLocal?: boolean;
}

export interface PendingSay extends SayDraft {
  id: string;
  session: string;
  seq: string;
  composed: string;
  observedPromptId?: string;
  accepted: boolean;
  final?: "failed" | "delivered";
}

export async function draftDigest(text: string): Promise<string> {
  const bytes = await crypto.subtle.digest("SHA-256", new TextEncoder().encode(JSON.stringify(text)));
  return btoa(String.fromCharCode(...new Uint8Array(bytes)));
}

export function pendingSays(storage: DeviceStorage | null) {
  let device: string | null | undefined;
  try {
    device = storage?.getItem(deviceStorageKey);
  } catch {
    // Without a durable device identity the draft stays on this page.
  }
  // A browser Field tab owns its recovery records for exactly as long as
  // its draft. The device sequence is still shared by all windows.
  let tab: Storage | undefined;
  try { tab = window.sessionStorage; } catch { /* No browser storage. */ }
  const prefix = "vada.say." + JSON.stringify(device) + ".";
  function read(id: string): PendingSay | undefined {
    if (!device || !storage) return;
    try {
      const raw = tab?.getItem(prefix + id) ?? storage.getItem(prefix + id);
      if (!raw) return;
      const say = JSON.parse(raw);
      if (
        say.id === id &&
        id &&
        typeof say.session === "string" &&
        typeof say.pane === "string" &&
        typeof say.text === "string" &&
        (say.observedPromptId === undefined || typeof say.observedPromptId === "string") &&
        typeof say.accepted === "boolean" &&
        typeof say.seq === "string" &&
        /^[1-9]\d*$/.test(say.seq) &&
        BigInt(say.seq) <= 0x7fffffffffffffffn &&
        typeof say.composed === "string" &&
        /^\d+$/.test(say.composed) &&
        (say.final === undefined || say.final === "failed" || say.final === "delivered") &&
        (say.digest === undefined || typeof say.digest === "string")
      )
        return say;
    } catch {
      // A corrupt or unavailable entry cannot identify a retry.
    }
  }

  function matching(include: (say: PendingSay) => boolean): PendingSay[] {
    const entries: PendingSay[] = [];
    if (!device) return entries;
    for (const source of [storage,tab]) {
      if (!source?.key) continue;
      try {
        for (let i = 0; i < (source.length ?? 0); i++) {
          const key = source.key(i);
          if (!key?.startsWith(prefix)) continue;
          const say = read(key.slice(prefix.length));
          if (say && include(say)) entries.push(say);
        }
      } catch {
        // Storage can become unavailable while the page is open.
      }
    }
    return entries.sort((a, b) => Number(BigInt(a.seq) - BigInt(b.seq)));
  }

  function list(session: string, pane: string) {
    return matching(say => say.session === session && say.pane === pane);
  }

  function save(say: PendingSay): void {
    if (!device) return;
    try {
      (say.tabLocal ? tab : storage)?.setItem(prefix + say.id, JSON.stringify(say));
    } catch {
      // As for the device counter, in-memory retry still works on this load.
    }
  }

  function forget(id: string): void {
    if (!device) return;
    try {
      storage?.removeItem?.(prefix + id);
      tab?.removeItem?.(prefix + id);
    } catch {
      // A storage failure must not prevent receipt processing.
    }
  }

  function finish(receipt: MessageReceipt): void {
    const say = read(receipt.id);
    if (!say || say.final) return;
    if (receipt.state === ReceiptState.DELIVERED && !say.digest) forget(receipt.id);
    else save({ ...say, final: receipt.state === ReceiptState.FAILED ? "failed" : "delivered" });
  }

  return { read, list, matching, save, forget, finish };
}
