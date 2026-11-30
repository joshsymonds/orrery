import { putOffWords } from "./dockwords";
import { type MarkDetail, markDetailOf } from "./epicrow";
import type { NoticeBlock, NoticeKey } from "./gen/orrery/v1/notice_pb";
import { stateWord } from "./glyphs";
import { quietRow, stateWaiting } from "./inboxrow";
import type { Row } from "./rows";
import { lastPathElement } from "./titleparts";
import type { EpicNode, Project } from "./tree";

// noticeKey names a notice's key as one string over all ten fields in order, so a key that sets a different field is a
// different notice. Two account questions under different accounts are two notices, and two design notices about
// different parts of one design, or of two designs, are different notices. It is the same string web/src/notices.tsx
// names a key by.
export function noticeKey(key: NoticeKey | undefined): string {
  return JSON.stringify([
    key?.pane ?? "",
    key?.session ?? "",
    key?.epic ?? "",
    key?.alert ?? "",
    key?.account ?? "",
    key?.design ?? "",
    key?.designEpic ?? "",
    key?.designContract ?? "",
    key?.designQuestion ?? "",
    key?.designStep ?? "",
  ]);
}

// NoticeFields is what a notice says: what it is about, its state, its server title and the block of its epic it opens on.
export interface NoticeFields {
  key?: NoticeKey;
  state: string;
  title: string;
  block?: NoticeBlock;
}

// NoticeIcon is an icon a notice can lead with, by its kind (round 8's notices): a clock for an account's limit question, a
// bell for an alert, a design's mark for a design notice, and for an epic the page does not list, its block's: a doc for a
// contract, a check for a report, a question for a question, a warning for a release step, and the bell for none.
export type NoticeIcon = "bell" | "clock" | "design" | "doc" | "check" | "question" | "warn";

// NoticeLead is what a notice's first line is led by: an epic's mark, a pane's or session's state glyph, or an icon.
export type NoticeLead = { kind: "mark"; detail: MarkDetail } | { kind: "glyph"; state: string } | { kind: "icon"; icon: NoticeIcon };

// NoticeTone is the tone a notice's rail and its lead take (round 8): attention while it waits on the owner, ok for an
// epic's report, bad for a failure, live for an account's limit question, and none otherwise.
export type NoticeTone = "attention" | "ok" | "bad" | "live" | "";

// NoticeHead is a notice's first line: its lead, its directory or slug, what in words, and the tone its rail takes.
export interface NoticeHead {
  lead: NoticeLead;
  dir: string;
  what: string;
  tone: NoticeTone;
}

// The words an epic's notice says of its block kind. A block of any other kind, or none, waits on you.
const blockWords: Record<string, string> = {
  question: "asks you a question",
  release_step: "a release step failed",
  report: "finished",
  contract: "has a contract for you",
};
const waitsOnYou = "waits on you";

// blockIcons are the icons an epic's notice leads with, by its block kind, when the page lists no epic to draw the mark of.
// A block of any other kind, or none, is the bell.
const blockIcons: Record<string, NoticeIcon> = { contract: "doc", report: "check", question: "question", release_step: "warn" };

// blockTones are the tones an epic's notice takes, by its block kind: a report is ok, a failed release step bad, and any
// other block, or none, waits on the owner.
const blockTones: Record<string, NoticeTone> = { report: "ok", release_step: "bad" };

// rowTones are the tones a pane's or session's notice takes, by the state it reports: waiting on the owner is attention, a
// failure bad, and any other state none.
const rowTones: Record<string, NoticeTone> = { [stateWaiting]: "attention", failed: "bad" };

// designTones are the tones a design's notice takes, by the state it reports: waiting on the owner is attention, and done
// is ok. Any other state, released included, is none, so a released design's notice is drawn quiet.
const designTones: Record<string, NoticeTone> = { [stateWaiting]: "attention", done: "ok" };

// keySeparator is what a pane's or session's title the server builds by its key joins its project and its name with
// ("tidepool · session 1a2b3c4d", "tidepool · rota:2"). A title without it is the notice's own words.
const keySeparator = " · ";

// The notice's subject: the epic it is about, a pane or session row, an account's limit question, a design, or otherwise
// an alert.
type NoticeSubject = "epic" | "row" | "account" | "design" | "alert";

// subjectOf is the subject a notice's key names. A limit question is keyed by its account, and draws as a limit. A key
// that names none of the others is an alert.
function subjectOf(key: NoticeKey | undefined): NoticeSubject {
  if (key?.epic) {
    return "epic";
  }
  if (key?.pane || key?.session) {
    return "row";
  }
  if (key?.account) {
    return "account";
  }
  if (key?.design) {
    return "design";
  }
  return "alert";
}

// epicNodeOf finds the listed epic whose id is id, among the conversations in the tree, with the ended epics folded under
// them, and behind the ended lines.
function epicNodeOf(projects: readonly Project[], id: string): EpicNode | undefined {
  return projects
    .flatMap((project) => [...project.convos, ...project.ended])
    .flatMap((convo) => [...convo.hung, ...convo.folded])
    .find((hung): hung is EpicNode => hung.kind === "epic" && hung.block.epic.id === id);
}

// listedRowOf finds the listed row a notice's pane or session names. A session notice names the row whose id is its session.
function listedRowOf(rows: readonly Row[], key: NoticeKey | undefined): Row | undefined {
  const pane = key?.pane ?? "";
  const session = key?.session ?? "";
  return rows.find((row) => (row.kind === "pane" ? pane !== "" && row.id === pane : session !== "" && row.id === session));
}

// quietRowOf is the listed row a notice reads quiet from: a notice that says waiting whose listed row is quiet (quietRow).
// A notice of another state keeps its own state, whatever its row is now. The head and noticeAct both read this one rule,
// so a notice and the inbox never disagree about whether something waits on the owner.
function quietRowOf(notice: NoticeFields, rows: readonly Row[]): Row | undefined {
  const listed = listedRowOf(rows, notice.key);
  return notice.state === stateWaiting && listed !== undefined && quietRow(listed) ? listed : undefined;
}

// quietWordsOf is what a listed row that does not wait on the owner says: its put-off words when its owner put it off, else
// the idle state's word. An archived row that is also put off reads put off.
function quietWordsOf(row: Row): string {
  return row.putOff ? putOffWords : stateWord("idle");
}

// epicLead is an epic's lead: its mark, drawn from the detail its inbox row reads.
function epicLead(node: EpicNode): NoticeLead {
  return { kind: "mark", detail: markDetailOf(node.block.epic.detail) };
}

// noticeHead writes a notice's first line, and the tone its rail and lead take (round 8). An epic's line is led by its mark
// and named by its slug, or, when no listed project holds it, by its block's icon and the text after the last slash of its
// id; its words are its block's, and it waits on the owner unless its block is a report (ok) or a failed release step
// (bad). A pane's or session's is led by its state glyph and its state's word, and names the directory its listed row runs
// in, or the title before its separator when no listed row names one; a title the server sends with no separator is the
// notice's own words, which it reads in place of the state's word. It waits on the owner while it reports waiting and its
// listed row is not quiet, and a failure is bad. An account's limit question is led by a clock, is live and reads its
// title, as a usage limit's notice was drawn. A design's is led by its design icon and reads its title, toned by its
// state: attention while it waits, ok when done, and quiet otherwise. An alert is led by a bell, is bad and reads its
// title. A session's id never appears.
export function noticeHead(notice: NoticeFields, projects: readonly Project[], rows: readonly Row[]): NoticeHead {
  const key = notice.key;
  switch (subjectOf(key)) {
    case "epic": {
      const id = key?.epic ?? "";
      const node = epicNodeOf(projects, id);
      const block = notice.block?.kind ?? "";
      const words = blockWords[block] ?? waitsOnYou;
      const tone = blockTones[block] ?? "attention";
      if (node === undefined) {
        return {
          lead: { kind: "icon", icon: blockIcons[block] ?? "bell" },
          dir: "",
          what: `${id.slice(id.lastIndexOf("/") + 1)} ${words}`,
          tone,
        };
      }
      return { lead: epicLead(node), dir: "", what: `${node.listed.slug} ${words}`, tone };
    }
    case "row": {
      const listed = listedRowOf(rows, key);
      const quiet = quietRowOf(notice, rows);
      const separator = notice.title.indexOf(keySeparator);
      const own = notice.title !== "" && separator === -1;
      const titled = separator === -1 ? "" : notice.title.slice(0, separator);
      const dir = listed === undefined ? "" : lastPathElement(listed.project);
      return {
        lead: { kind: "glyph", state: quiet !== undefined ? "idle" : notice.state },
        dir: dir !== "" ? dir : titled,
        what: quiet !== undefined ? quietWordsOf(quiet) : own ? notice.title : stateWord(notice.state),
        tone: quiet !== undefined ? "" : (rowTones[notice.state] ?? ""),
      };
    }
    case "account":
      return { lead: { kind: "icon", icon: "clock" }, dir: "", what: notice.title, tone: "live" };
    case "design":
      return {
        lead: { kind: "icon", icon: "design" },
        dir: "",
        what: notice.title,
        tone: designTones[notice.state] ?? "",
      };
    case "alert":
      return { lead: { kind: "icon", icon: "bell" }, dir: "", what: notice.title, tone: "bad" };
  }
}

// NoticeAct is a notice's primary control (round 8's notices): Open the conversation, Answer, Read, Open, or none.
export type NoticeAct = "Open the conversation" | "Answer" | "Read" | "Open" | null;

// noticeAct is the control a notice draws. A pane or session waiting on you opens its conversation, where it asks; one whose
// listed row is waiting but does not wait on you (quietRow) is opened, as the inbox draws that row quiet. An epic whose block
// is a question is answered on its page, and one whose block is a contract is read. A design whose key names a question
// is answered on its page, and one that names a contract is read. An account's limit question and an alert have none.
// Anything else is opened.
export function noticeAct(notice: NoticeFields, rows: readonly Row[]): NoticeAct {
  switch (subjectOf(notice.key)) {
    case "epic":
      return notice.block?.kind === "question" ? "Answer" : notice.block?.kind === "contract" ? "Read" : "Open";
    case "row":
      return notice.state === stateWaiting && quietRowOf(notice, rows) === undefined ? "Open the conversation" : "Open";
    case "design":
      return notice.key?.designQuestion ? "Answer" : notice.key?.designContract ? "Read" : "Open";
    case "account":
    case "alert":
      return null;
  }
}

// designAnchorOf is the part of a design's page a design notice's key opens the page at: its question's thread, its
// contract's row or its step's row, as the page's own anchors name them. A key that names none of these (an epic of the
// design, or none) gives "", and the page opens at its top.
export function designAnchorOf(key: NoticeKey | undefined): string {
  if (key?.designQuestion) {
    return key.designQuestion;
  }
  if (key?.designContract) {
    return key.designContract;
  }
  return key?.designStep ?? "";
}

// bringBackRowOf is the listed row a notice's Bring it back takes: a pane that is put off and waiting. A headless session
// names no pane, and its Control.BringBack needs the open request id its row does not hold, so a session has none.
export function bringBackRowOf(notice: NoticeFields, rows: readonly Row[]): Row | undefined {
  const listed = listedRowOf(rows, notice.key);
  return listed !== undefined && listed.kind === "pane" && listed.putOff && listed.state === stateWaiting ? listed : undefined;
}

// Seconds in a minute, an hour and a day.
const minute = 60;
const hour = 3600;
const day = 86400;

// noticeAge is how long ago a notice was timed, at now in unix seconds: "now" under a minute or in the future, then whole
// minutes, hours and days.
export function noticeAge(time: bigint, now: number): string {
  const elapsed = now - Number(time);
  if (elapsed < minute) {
    return "now";
  }
  if (elapsed < hour) {
    return `${Math.floor(elapsed / minute)}m`;
  }
  if (elapsed < day) {
    return `${Math.floor(elapsed / hour)}h`;
  }
  return `${Math.floor(elapsed / day)}d`;
}

// noticeClock is a notice's time of day: 24-hour, two digits each side of the colon, in timeZone, or the viewer's zone
// when none is given. It is formatted in English, so its digits and colon are the same for every viewer.
export function noticeClock(time: bigint, timeZone?: string): string {
  return new Intl.DateTimeFormat("en-GB", { hour: "2-digit", minute: "2-digit", hourCycle: "h23", timeZone }).format(
    new Date(Number(time) * 1000),
  );
}

// NoticeDay is one day's heading and the rows timed on it, in the order given.
export interface NoticeDay<T> {
  head: string;
  rows: T[];
}

// dayOrdinal is the calendar day, in timeZone, of the instant seconds in unix seconds, as a count of days since the epoch.
// Counting days in UTC keeps the difference of two days exact across a change of clock.
function dayOrdinal(seconds: number, timeZone?: string): number {
  const iso = new Intl.DateTimeFormat("en-CA", { year: "numeric", month: "2-digit", day: "2-digit", timeZone }).format(
    new Date(seconds * 1000),
  );
  const [year, month, dayOfMonth] = iso.split("-").map(Number);
  return Date.UTC(year, month - 1, dayOfMonth) / (day * 1000);
}

// dayHead is the heading of a day: Today, Yesterday, or else its weekday, day and month, such as Monday 16 November.
function dayHead(seconds: number, today: number, ordinal: number, timeZone?: string): string {
  const ago = today - ordinal;
  if (ago === 0) {
    return "Today";
  }
  if (ago === 1) {
    return "Yesterday";
  }
  return new Intl.DateTimeFormat("en-GB", { weekday: "long", day: "numeric", month: "long", timeZone }).format(
    new Date(seconds * 1000),
  );
}

// noticeDays groups rows, which are newest first, by their calendar day in timeZone, or the viewer's zone when none is
// given. now, in unix seconds, is the day Today names.
export function noticeDays<T extends { time: bigint }>(rows: readonly T[], now: number, timeZone?: string): NoticeDay<T>[] {
  const today = dayOrdinal(now, timeZone);
  const days: NoticeDay<T>[] = [];
  let group: { ordinal: number; day: NoticeDay<T> } | undefined;
  for (const row of rows) {
    const seconds = Number(row.time);
    const ordinal = dayOrdinal(seconds, timeZone);
    if (group === undefined || group.ordinal !== ordinal) {
      group = { ordinal, day: { head: dayHead(seconds, today, ordinal, timeZone), rows: [] } };
      days.push(group.day);
    }
    group.day.rows.push(row);
  }
  return days;
}
