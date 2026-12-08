import { create, type MessageInitShape } from "@bufbuild/protobuf";

import type { Alert, InboxTakeResponse } from "./gen/orrery/v1/inbox_pb";
import {
  type InAppNotice,
  InAppNoticeSchema,
  type ListedNotice,
  ListedNoticeSchema,
  type NoticeBlock,
  NoticeBlockSchema,
  type NoticeKey,
  NoticeKeySchema,
} from "./gen/orrery/v1/notice_pb";
import { noticeKey } from "./noticewords";

// AlertBook is the page's alerts from the client inbox: each alert once, with the marks the page keeps on it. An alert is
// read when it is cleared, when this device has seen it, or when its seen time is set. Every change returns a new book,
// and the book it came from is unchanged.
export interface AlertBook {
  // alerts holds each alert once, in the order each first arrived. An alert with the id of one held replaces it in place.
  readonly alerts: readonly Alert[];
  // cleared holds the ids of the alerts that are no longer open.
  readonly cleared: ReadonlySet<string>;
  // seenHere holds the ids this device has seen.
  readonly seenHere: ReadonlySet<string>;
  // endedHere holds the ids that have left the stack on this device.
  readonly endedHere: ReadonlySet<string>;
}

// emptyBook is a book with no alerts and no marks.
export const emptyBook: AlertBook = {
  alerts: [],
  cleared: new Set(),
  seenHere: new Set(),
  endedHere: new Set(),
};

// splitOnce splits s at its first colon, or returns undefined when s holds none.
function splitOnce(s: string): [string, string] | undefined {
  const at = s.indexOf(":");
  return at < 0 ? undefined : [s.slice(0, at), s.slice(at + 1)];
}

// emptyKey is a notice key that sets no field.
function emptyKey(): NoticeKey {
  return create(NoticeKeySchema, {});
}

// alertKeyOf reads an alert's key, as internal/alertinbox writes it, into the notice key the page names a notice by. The
// forms are 'pane:<host>:<pane>' (the host may be empty and the pane splits at the first colon after the host),
// 'session:<id>', 'epic:<id>', 'alert:<name>', 'account:<rest>' and 'design:<design>:<part>:<id>', where part is epic,
// contract, question or step. Each value is the rest of the string after its prefix. A key of any other form is an empty
// notice key.
export function alertKeyOf(key: string): NoticeKey {
  const parts = splitOnce(key);
  if (parts === undefined) {
    return emptyKey();
  }
  const [form, rest] = parts;
  switch (form) {
    case "pane": {
      const pane = splitOnce(rest);
      return pane === undefined ? emptyKey() : create(NoticeKeySchema, { host: pane[0], pane: pane[1] });
    }
    case "session":
      return create(NoticeKeySchema, { session: rest });
    case "epic":
      return create(NoticeKeySchema, { epic: rest });
    case "alert":
      return create(NoticeKeySchema, { alert: rest });
    case "account":
      return create(NoticeKeySchema, { account: rest });
    case "design": {
      const design = splitOnce(rest);
      const part = design === undefined ? undefined : splitOnce(design[1]);
      if (design === undefined || part === undefined) {
        return emptyKey();
      }
      const init: MessageInitShape<typeof NoticeKeySchema> = { design: design[0] };
      switch (part[0]) {
        case "epic":
          init.designEpic = part[1];
          break;
        case "contract":
          init.designContract = part[1];
          break;
        case "question":
          init.designQuestion = part[1];
          break;
        case "step":
          init.designStep = part[1];
          break;
        default:
          return emptyKey();
      }
      return create(NoticeKeySchema, init);
    }
    default:
      return emptyKey();
  }
}

// withAlert returns book with alert added, or in place of the alert it replaces by id.
function withAlert(book: AlertBook, alert: Alert): AlertBook {
  const at = book.alerts.findIndex((held) => held.id === alert.id);
  const alerts = at < 0 ? [...book.alerts, alert] : book.alerts.map((held, i) => (i === at ? alert : held));
  return { ...book, alerts };
}

// withIds returns a set of the ids in set and in ids.
function withIds(set: ReadonlySet<string>, ids: readonly string[]): ReadonlySet<string> {
  return new Set([...set, ...ids]);
}

// listAlerts returns book with each of alerts added, or replacing the alert of its id.
export function listAlerts(book: AlertBook, alerts: readonly Alert[]): AlertBook {
  return alerts.reduce(withAlert, book);
}

// takeItem returns book with an item taken from the inbox applied: an alert is added or replaces the alert of its id, and
// a cleared item marks its id cleared and keeps it. A receipt, a keepalive or an empty item changes nothing.
export function takeItem(book: AlertBook, item: InboxTakeResponse["item"]): AlertBook {
  switch (item.case) {
    case "alert":
      return withAlert(book, item.value);
    case "cleared":
      return { ...book, cleared: withIds(book.cleared, [item.value.id]) };
    default:
      return book;
  }
}

// markSeen returns book with the alerts of ids marked seen on this device.
export function markSeen(book: AlertBook, ids: readonly string[]): AlertBook {
  return { ...book, seenHere: withIds(book.seenHere, ids) };
}

// endHere returns book with the alerts of ids marked as left the stack on this device.
export function endHere(book: AlertBook, ids: readonly string[]): AlertBook {
  return { ...book, endedHere: withIds(book.endedHere, ids) };
}

// isRead says whether an alert of book is read: it is cleared, seen here, or its seen time is set.
function isRead(book: AlertBook, alert: Alert): boolean {
  return book.cleared.has(alert.id) || book.seenHere.has(alert.id) || alert.seen !== 0n;
}

// onStack says whether an alert of book belongs on the stack: it is not cleared, not quiet and not ended here.
function onStack(book: AlertBook, alert: Alert): boolean {
  return !book.cleared.has(alert.id) && !alert.quiet && !book.endedHere.has(alert.id);
}

// alertBlock is the block an alert opens on, as a notice names it, or undefined when the alert names none.
function alertBlock(alert: Alert): NoticeBlock | undefined {
  return alert.block === "" ? undefined : create(NoticeBlockSchema, { kind: alert.block });
}

// byNewest orders alerts newest first by time. Alerts of one time keep their order.
function byNewest(a: Alert, b: Alert): number {
  if (a.time === b.time) {
    return 0;
  }
  return a.time > b.time ? -1 : 1;
}

// stackNotices returns the notices on the stack: the alerts not cleared, not quiet and not ended here, one per key. The
// newest alert of a key by time stands for the key, and a tie goes to the one that arrived later. The keys are in the
// order each first arrived among the alerts on the stack.
export function stackNotices(book: AlertBook): InAppNotice[] {
  // A map keeps its first insertion order, and a key set again keeps its place.
  const newest = new Map<string, Alert>();
  for (const alert of book.alerts) {
    if (!onStack(book, alert)) {
      continue;
    }
    const held = newest.get(alert.key);
    if (held === undefined || alert.time >= held.time) {
      newest.set(alert.key, alert);
    }
  }
  return [...newest.values()].map((alert) =>
    create(InAppNoticeSchema, {
      key: alertKeyOf(alert.key),
      state: alert.state,
      title: alert.title,
      body: alert.body,
      block: alertBlock(alert),
      message: alert.message,
    }),
  );
}

// centreRows returns every alert of book, quiet and cleared ones included, newest first by time.
export function centreRows(book: AlertBook): ListedNotice[] {
  return [...book.alerts].sort(byNewest).map((alert) =>
    create(ListedNoticeSchema, {
      key: alertKeyOf(alert.key),
      state: alert.state,
      title: alert.title,
      body: alert.body,
      block: alertBlock(alert),
      time: alert.time,
      read: isRead(book, alert),
      message: alert.message,
    }),
  );
}

// unreadCount returns the number of centre rows that are not read.
export function unreadCount(book: AlertBook): number {
  return book.alerts.filter((alert) => !isRead(book, alert)).length;
}

// unseenIds returns the ids of the alerts that are not read, newest first. With key, it names only the alerts under that
// key, compared as noticeKey compares keys; without it, every unread alert.
export function unseenIds(book: AlertBook, key?: NoticeKey): string[] {
  const want = key === undefined ? undefined : noticeKey(key);
  return [...book.alerts]
    .sort(byNewest)
    .filter((alert) => !isRead(book, alert))
    .filter((alert) => want === undefined || noticeKey(alertKeyOf(alert.key)) === want)
    .map((alert) => alert.id);
}
