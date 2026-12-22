import { useEffect, useMemo, useState } from "preact/hooks";
import type { Row } from "./rows";

// Start has committed the session and its first prompt. Give the reader its durable identity
// immediately, even when the list request in flight predates that commit. Never cache prompt text.
export function startedSession(id: string, host: string, project: string, now: number): Row {
  return {
    key: "session:" + id, id, archiveId: id, archiveKind: "headless", kind: "session",
    label: "New session", host, project, state: "working", changed: now, seen: now,
    summary: "", question: "", questionHash: "", tool: "", unseen: false, archived: false, putOff: false,
  };
}

// In Electron the rows belong to the window, since opening the reader replaces the Inbox pane.
export function useStartedSessions(listed: Row[]) {
  const [started, setStarted] = useState<Row[]>([]);
  const pending = useMemo(() => started.filter(row => !listed.some(item => item.key === row.key)), [started, listed]);
  useEffect(() => {
    if (pending.length !== started.length) setStarted(previous => previous.filter(row => !listed.some(item => item.key === row.key)));
  }, [listed, pending, started]);
  const rows = useMemo(() => pending.length ? [...listed, ...pending] : listed, [listed, pending]);
  return { rows, add: (row: Row) => setStarted(previous => [...previous, row]) };
}
