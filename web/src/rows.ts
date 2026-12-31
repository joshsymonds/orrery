import { directorDesigns } from "./fieldservices";
import type { ConversationContext, HeadlessSession, Pane, Session } from "./gen/vada/v1/vada_pb";

// Control.Archive takes "session" for a listed session or a pane linked to one, and "headless" for a headless
// session. A pane with no session ID has no archive control.
export type ArchiveKind = "session" | "headless" | "none";

export function serviceName(role?: string) {
  if (role === "scheduler") return "Scheduler";
  if (role === "shipper") return "Shipper";
}

// One line of the list, including durable service conversations.
export interface Row {
  key: string;
  // The pane's id (such as %3) for a pane row, the session's id for a session row.
  id: string;
  // The session ID passed to Control.Archive and Control.Unarchive. For panes this comes from Pane.vadaId
  // and is empty when the pane has no linked session.
  archiveId: string;
  // Desktop-only identity from the current list, never a saved restore key.
  liveIdentity?: string;
  // A retained desktop reader cannot act on a new session reusing the same pane.
  expectedSession?: string;
  kind: "pane" | "session";
  // The conversation's name, which its title draws after its directory: a pane's Pane.label, its stored title, which is
  // empty until one is written; a headless session's HeadlessSession.label, its stored title or serve's fallback; or a
  // Sessions.List row's label, which reads 'session' when it is empty. Never the summary or the headline.
  label: string;
  // The directory the row runs in, which its title draws as the last element of its path. Empty for a Sessions.List row.
  project: string;
  // The host the row runs on: a pane's host, or a headless session's, serving host included. Empty for a Sessions.List row,
  // which carries no host.
  host: string;
  // A headless session's execution details, until its conversation stream updates them.
  serviceRole?: string;
  repositoryId?: string;
  directorDesigns?: readonly string[];
  roleStatus?: string;
  schedulerHosts?: readonly Pick<HeadlessSession["schedulerHosts"][number], "name" | "status">[];
  placementReason?: string;
  harness?: string;
  model?: string;
  state: string;
  summary: string;
  // The conversation's stored summary of what it is about and where it stands, at most two lines: a pane's
  // Pane.conversationSummary, a Sessions.List row's Session.conversationSummary, or a headless session's
  // HeadlessSession.conversationSummary. Absent reads as empty, and an empty summary draws no second line.
  conversationSummary?: string;
  question: string;
  // The pane's question_hash, which answers a waiting question by hash. Empty for a session row.
  questionHash: string;
  // The pane's running tool: its @vada_tool value as Panes.List gives it, a JSON object with name, input and start, or
  // empty. Empty for a session or headless row.
  tool: string;
  changed: number;
  seen: number;
  unseen: boolean;
  // A pane is archived only if its linked session is listed and archived.
  archived: boolean;
  // Whether the owner put the row's question off: a pane's Pane.putOff, a headless session's HeadlessSession.putOff,
  // and always false for a Sessions.List row. A new question reads false again.
  putOff: boolean;
  archiveKind: ArchiveKind;
  // Whether serve reports the session as ended. Panes inherit this from their linked session. Absent reads as false.
  ended?: boolean;
  // The unix seconds serve's ended_at gives when the session ended, or 0 while it runs or when unknown.
  // Absent reads as 0.
  endedAt?: number;
  // When the conversation started, in Unix seconds. Panes inherit this from their linked session.
  // A missing session or unknown start time reads as 0.
  started?: number;
  // Whether the pane is unbound (Pane.unbound). Absent reads as false, and always false for a session or headless row.
  unbound?: boolean;
  // Whether the row is offline: a pane's Pane.unreachable, or a row on a host the page judges offline at its clock, which app.tsx
  // marks. Absent reads as false, and a session or headless row is marked by app.tsx, so it is never set here for one.
  unreachable?: boolean;
  // The words that say when an offline row's host was last heard, from heardWords: 'offline · last heard 3 min ago'. app.tsx
  // sets them with unreachable on a row whose host the page judges offline. Absent, or empty, a row that is offline reads
  // offline alone.
  heard?: string;
  // The row's context figure, read from its transcript: a Sessions.List row's Session.contextFigure, or a headless
  // session's HeadlessSession.contextFigure. Absent when none was read, and always absent for a pane row.
  contextFigure?: ConversationContext;
}

// figureOf is a session row's context figure as a row carries it: the figure its session read, and no key at all when it
// read none.
function figureOf(figure: ConversationContext | undefined): { contextFigure?: ConversationContext } {
  return figure === undefined ? {} : { contextFigure: figure };
}

// Panes in a tmux session with this prefix are internal to Vada and are not listed.
const shellSessionPrefix = "_vada-shell-";

// A Sessions.List row with no label reads this word as its line.
const sessionLabel = "session";

// rowsFrom makes a row of each pane outside Vada's own shells that has a conversation or is unbound, of each session
// that names no pane, and of each headless session. A pane with no claudeSession and not unbound is a plain shell and
// makes no row. A row's project is its directory and its label is its name: a pane's stored title, a headless session's
// label, or a Sessions.List row's label. A session row is driven by its id, through the session row path,
// Sessions.WatchConversation and Control.
export function rowsFrom(panes: Pane[], sessions: Session[], headless: HeadlessSession[] = []): Row[] {
  const archivedSessions = new Map(sessions.map((session) => [session.id, session.archived]));
  const sessionsById = new Map(sessions.map((session) => [session.id, session]));
  const rows: Row[] = [];
  for (const pane of panes) {
    if (pane.session.startsWith(shellSessionPrefix)) {
      continue;
    }
    if (pane.claudeSession === "" && !pane.unbound) {
      continue;
    }
    const changed = Number(pane.changed);
    const seen = Number(pane.seen);
    const archivable = pane.vadaId !== "";
    const owner = archivable ? sessionsById.get(pane.vadaId) : undefined;
    rows.push({
      key: `pane:${pane.host}:${pane.id}`,
      id: pane.id,
      archiveId: pane.vadaId,
      kind: "pane",
      label: pane.label,
      project: pane.cwd,
      ...(pane.repositoryId && { repositoryId: pane.repositoryId }),
      host: pane.host,
      state: pane.state,
      summary: pane.summary,
      conversationSummary: pane.conversationSummary,
      question: pane.question,
      questionHash: pane.questionHash,
      tool: pane.tool,
      changed,
      seen,
      unseen: isUnseen(pane.state, changed, seen),
      archived: archivable && archivedSessions.get(pane.vadaId) === true,
      putOff: pane.putOff,
      archiveKind: archivable ? "session" : "none",
      ended: owner?.ended ?? false,
      endedAt: owner ? Number(owner.endedAt) : 0,
      started: owner ? Number(owner.started) : 0,
      unbound: pane.unbound,
      unreachable: pane.unreachable,
    });
  }
  for (const session of sessions) {
    if (session.pane !== "") {
      continue;
    }
    const changed = parseSeconds(session.changed);
    const seen = parseSeconds(session.seen);
    rows.push({
      key: `session:${session.id}`,
      id: session.id,
      archiveId: session.id,
      kind: "session",
      label: session.label || sessionLabel,
      project: "",
      host: "",
      state: session.state,
      summary: session.summary,
      conversationSummary: session.conversationSummary,
      question: session.question,
      questionHash: "",
      tool: "",
      changed,
      seen,
      unseen: isUnseen(session.state, changed, seen),
      archived: session.archived,
      putOff: false,
      archiveKind: "session",
      ended: session.ended,
      endedAt: Number(session.endedAt),
      started: Number(session.started),
      unbound: false,
      ...figureOf(session.contextFigure),
    });
  }
  for (const session of headless) {
    const changed = Number(session.changed);
    const name = serviceName(session.serviceRole);
    const designs = directorDesigns(session);
    const seen = Number(session.seen);
    rows.push({
      key: `session:${session.id}`,
      id: session.id,
      archiveId: session.id,
      kind: "session",
      label: name ?? session.label,
      ...(designs.length && { directorDesigns: designs }),
      ...(name && { serviceRole: session.serviceRole, roleStatus: session.roleStatus, schedulerHosts: session.schedulerHosts }),
      ...(session.repositoryId && { repositoryId: session.repositoryId }),
      ...(session.placementReason && { placementReason: session.placementReason }),
      project: session.dir,
      host: session.host,
      harness: session.harness,
      model: session.model,
      state: session.state,
      summary: session.summary,
      conversationSummary: [session.goalSummary, session.conversationSummary].filter(Boolean).join(" · "),
      question: session.question,
      questionHash: "",
      tool: "",
      changed,
      seen,
      unseen: isUnseen(session.state, changed, seen),
      archived: session.archived,
      putOff: session.putOff,
      archiveKind: name ? "none" : "headless",
      ended: session.ended,
      endedAt: Number(session.endedAt),
      started: Number(session.started),
      unbound: false,
      ...figureOf(session.contextFigure),
    });
  }
  return rows;
}

// waitsOnYou reports whether a row's question waits on the owner: the row is waiting, not archived, and not put off.
export function waitsOnYou(row: Row): boolean {
  return row.state === "waiting" && !row.archived && !row.putOff;
}

function isUnseen(state: string, changed: number, seen: number): boolean {
  return state !== "" && changed > seen;
}

// parseSeconds reads a decimal session timestamp; anything non-numeric reads as zero.
function parseSeconds(value: string): number {
  return /^\d+$/.test(value) ? Number(value) : 0;
}
