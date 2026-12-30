import { useEffect, useMemo, useState } from "preact/hooks";
import type { Clients } from "../actions";
import type { HeadlessSession } from "../gen/vada/v1/vada_pb";

export interface ModelGroup {
  harness: string;
  models: {id: string; name: string; preset: boolean}[];
  unavailable: boolean;
}

interface Inventory {
  host: string;
  loading: boolean;
  groups: ModelGroup[];
  failed: boolean;
}

// Pass the resolved machine or "" for offline. Defaults and native input stay
// with the starter, independent of whether a provider can enumerate models.
export function useConversationModels(clients: Clients, host: string): Inventory {
  const request = useMemo(() => ({clients, host}), [clients, host]);
  const [result, setResult] = useState<{request: typeof request; inventory: Inventory}>();
  useEffect(() => {
    if (!host) return;
    const cancel = new AbortController();
    const finish = (groups: ModelGroup[], failed: boolean) => {
      if (!cancel.signal.aborted) setResult({request, inventory: {host, loading: false, groups, failed}});
    };
    void clients.host.conversationModels({host}, {signal: cancel.signal}).then(
      response => finish(response.groups, false),
      () => finish([], true),
    );
    return () => cancel.abort();
  }, [request]);
  // Hide the prior inventory even during the render before effect cleanup.
  return result?.request === request ? result.inventory : {host, loading: !!host, groups: [], failed: false};
}

// Read the authorized ListHeadless row. Open and send by session.id.
export function directorDesigns(session: HeadlessSession): string[] {
  return session.id && !session.serviceRole ? session.directorDesignIds : [];
}

export async function resolveProject(
  clients: Clients, host: string, dir: string, signal?: AbortSignal,
): Promise<{dir: string; repositoryId: string}> {
  const resolved = await clients.host.resolveProject({host, dir}, {signal});
  signal?.throwIfAborted();
  if (!resolved.dir || !resolved.repositoryId) throw new Error("Project identity unavailable");
  return {dir: resolved.dir, repositoryId: resolved.repositoryId};
}
