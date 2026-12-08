import assert from "node:assert/strict";
import { test } from "node:test";

import { create, type MessageInitShape } from "@bufbuild/protobuf";

import {
  alertKeyOf,
  centreRows,
  emptyBook,
  endHere,
  listAlerts,
  markSeen,
  stackNotices,
  takeItem,
  unreadCount,
  unseenIds,
} from "./alertbook";
import { type Alert, AlertClearedSchema, AlertSchema } from "./gen/orrery/v1/inbox_pb";
import { NoticeKeySchema } from "./gen/orrery/v1/notice_pb";

// alertOf is an alert with the id and key given, raised at time 100 in the waiting state, with the fields given over it.
function alertOf(id: string, key: string, fields: MessageInitShape<typeof AlertSchema> = {}): Alert {
  return create(AlertSchema, {
    id,
    key,
    state: "waiting",
    title: `title ${id}`,
    body: `body ${id}`,
    time: 100n,
    ...fields,
  });
}

test("AlertBook: alertKeyOf reads each key form internal/alertinbox writes", () => {
  assert.deepStrictEqual(alertKeyOf("pane:laptop:%3"), create(NoticeKeySchema, { host: "laptop", pane: "%3" }));
  assert.deepStrictEqual(alertKeyOf("pane::%3"), create(NoticeKeySchema, { host: "", pane: "%3" }));
  assert.deepStrictEqual(alertKeyOf("pane:laptop:a:b"), create(NoticeKeySchema, { host: "laptop", pane: "a:b" }));
  assert.deepStrictEqual(alertKeyOf("session:sess-1"), create(NoticeKeySchema, { session: "sess-1" }));
  assert.deepStrictEqual(alertKeyOf("epic:lighthouse/rota"), create(NoticeKeySchema, { epic: "lighthouse/rota" }));
  assert.deepStrictEqual(alertKeyOf("alert:disk-full"), create(NoticeKeySchema, { alert: "disk-full" }));
  assert.deepStrictEqual(alertKeyOf("account:work"), create(NoticeKeySchema, { account: "work" }));
  assert.deepStrictEqual(
    alertKeyOf("design:checkout:epic:e1"),
    create(NoticeKeySchema, { design: "checkout", designEpic: "e1" }),
  );
  assert.deepStrictEqual(
    alertKeyOf("design:checkout:contract:c1"),
    create(NoticeKeySchema, { design: "checkout", designContract: "c1" }),
  );
  assert.deepStrictEqual(
    alertKeyOf("design:checkout:question:q1"),
    create(NoticeKeySchema, { design: "checkout", designQuestion: "q1" }),
  );
  assert.deepStrictEqual(
    alertKeyOf("design:checkout:step:s1"),
    create(NoticeKeySchema, { design: "checkout", designStep: "s1" }),
  );
  assert.deepStrictEqual(alertKeyOf("design:checkout:sprint:s1"), create(NoticeKeySchema, {}));
  assert.deepStrictEqual(alertKeyOf("pane:laptop"), create(NoticeKeySchema, {}));
  assert.deepStrictEqual(alertKeyOf("bogus:x"), create(NoticeKeySchema, {}));
});

test("AlertBook: a listed alert and a taken alert each show on the stack once per key", () => {
  const listed = listAlerts(emptyBook, [
    alertOf("a1", "epic:x", { time: 100n, title: "first" }),
    alertOf("a2", "session:s", { time: 110n, title: "other" }),
  ]);
  const taken = takeItem(listed, {
    case: "alert",
    value: alertOf("a3", "epic:x", { time: 120n, title: "second" }),
  });
  assert.deepStrictEqual(stackNotices(taken).map((notice) => notice.title), ["second", "other"]);
  assert.deepStrictEqual(stackNotices(taken).map((notice) => notice.key), [
    create(NoticeKeySchema, { epic: "x" }),
    create(NoticeKeySchema, { session: "s" }),
  ]);

  // An alert with the id of a listed one replaces it, so the centre holds it once.
  const retaken = takeItem(listed, {
    case: "alert",
    value: alertOf("a1", "epic:x", { time: 100n, title: "first, retaken" }),
  });
  assert.deepStrictEqual(centreRows(retaken).map((row) => row.title), ["other", "first, retaken"]);

  // An older alert for a key does not replace the newest one, and an alert for a new key adds a row.
  const older = takeItem(taken, { case: "alert", value: alertOf("a4", "epic:x", { time: 105n, title: "older" }) });
  assert.deepStrictEqual(stackNotices(older).map((notice) => notice.title), ["second", "other"]);
  const withNew = takeItem(older, {
    case: "alert",
    value: alertOf("a5", "alert:disk", { time: 130n, title: "disk" }),
  });
  assert.deepStrictEqual(stackNotices(withNew).map((notice) => notice.title), ["second", "other", "disk"]);

  // The book a take came from is unchanged.
  assert.deepStrictEqual(stackNotices(listed).map((notice) => notice.title), ["first", "other"]);
});

test("AlertBook: a quiet alert is listed in the centre but not on the stack", () => {
  const quiet = listAlerts(emptyBook, [alertOf("q1", "alert:quiet", { quiet: true, title: "quiet" })]);
  assert.deepStrictEqual(stackNotices(quiet), []);
  assert.deepStrictEqual(centreRows(quiet).map((row) => row.title), ["quiet"]);
  assert.equal(unreadCount(quiet), 1);
});

test("AlertBook: a cleared alert leaves the stack and the unread count and stays in the centre read", () => {
  const listed = listAlerts(emptyBook, [
    alertOf("a1", "epic:x", { title: "first" }),
    alertOf("a2", "session:s", { time: 110n, title: "other" }),
  ]);
  assert.equal(unreadCount(listed), 2);

  const cleared = takeItem(listed, {
    case: "cleared",
    value: create(AlertClearedSchema, { id: "a1", reason: "answered" }),
  });
  assert.deepStrictEqual(stackNotices(cleared).map((notice) => notice.title), ["other"]);
  assert.equal(unreadCount(cleared), 1);
  assert.deepStrictEqual(
    centreRows(cleared).map((row) => [row.title, row.read]),
    [
      ["other", false],
      ["first", true],
    ],
  );
});

test("AlertBook: a seen alert loses its unread mark and stays on the stack", () => {
  const listed = listAlerts(emptyBook, [
    alertOf("a1", "epic:x", { title: "first" }),
    alertOf("a2", "session:s", { time: 110n, title: "other", seen: 90n }),
  ]);
  // An alert seen on another device is read here already.
  assert.equal(unreadCount(listed), 1);

  const seen = markSeen(listed, ["a1"]);
  assert.equal(unreadCount(seen), 0);
  assert.deepStrictEqual(centreRows(seen).map((row) => row.read), [true, true]);
  assert.deepStrictEqual(stackNotices(seen).map((notice) => notice.title), ["first", "other"]);
});

test("AlertBook: an alert ended here leaves the stack", () => {
  const listed = listAlerts(emptyBook, [
    alertOf("a1", "epic:x", { title: "first" }),
    alertOf("a2", "session:s", { time: 110n, title: "other" }),
  ]);
  const ended = endHere(listed, ["a1"]);
  assert.deepStrictEqual(stackNotices(ended).map((notice) => notice.title), ["other"]);
  // Leaving the stack reads nothing: the centre still lists both, both unread.
  assert.equal(centreRows(ended).length, 2);
  assert.equal(unreadCount(ended), 2);
});

test("AlertBook: unseenIds names the unread alerts under a key or all", () => {
  const listed = listAlerts(emptyBook, [
    alertOf("a1", "epic:x", { time: 100n }),
    alertOf("a2", "session:s", { time: 110n }),
    alertOf("a3", "epic:x", { time: 120n }),
    alertOf("a4", "alert:disk", { time: 130n, quiet: true }),
  ]);
  const book = markSeen(listed, ["a3"]);
  assert.deepStrictEqual(unseenIds(book), ["a4", "a2", "a1"]);
  assert.deepStrictEqual(unseenIds(book, create(NoticeKeySchema, { epic: "x" })), ["a1"]);
  assert.deepStrictEqual(unseenIds(book, create(NoticeKeySchema, { session: "s" })), ["a2"]);
  assert.deepStrictEqual(unseenIds(book, create(NoticeKeySchema, { account: "work" })), []);
});
