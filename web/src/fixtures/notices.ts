// The notice fixtures: the notice history the centre draws and the inbox's alerts made from it, as the server shapes them. A
// session notice is titled "<dir> · session <first 8 of id>", and an alert's by its summary under its name. The times are the
// fixtures' instant's, in the browser's UTC zone (clock.ts).

import { create } from "@bufbuild/protobuf";

import { type Alert, AlertSchema } from "../gen/orrery/v1/inbox_pb";
import { type ListedNotice, ListedNoticeSchema, type NoticeKey } from "../gen/orrery/v1/notice_pb";
import { at } from "./clock";

// noticeHistory is the notice history, newest first, that the notice centre draws and the inbox's alerts are made from.
// tidepool's and lighthouse's conversations are unread; the rest are read.
export const noticeHistory: readonly ListedNotice[] = [
  create(ListedNoticeSchema, {
    key: { session: "sess-beacon-12" },
    state: "waiting",
    title: "tidepool · session sess-bea",
    body: "Why the roster page is slow past forty shifts: which fix should I make?",
    time: at("@14:41"),
    read: false,
  }),
  create(ListedNoticeSchema, {
    key: { session: "sess-rota-14" },
    state: "waiting",
    title: "lighthouse · session sess-rot",
    body: "Export the rota as CSV: may I bump the embedded tz database?",
    time: at("@14:39"),
    read: false,
  }),
  create(ListedNoticeSchema, {
    key: { session: "sess-holder-19" },
    state: "done",
    title: "tidepool · session sess-hol",
    body: "Holder scopes for the tide API: the scopes are in and the suite passes.",
    time: at("@09:52"),
    read: true,
  }),
  create(ListedNoticeSchema, {
    key: { session: "sess-offline-17" },
    state: "failed",
    title: "tidepool · session sess-off",
    body: "Offline tables for the tide page: the API refused the request.",
    time: at("@09:31"),
    read: true,
  }),
  create(ListedNoticeSchema, {
    key: { alert: "disk-full" },
    state: "failed",
    title: "disk nearly full",
    body: "The state disk is 92% full on halyard.",
    time: at("@08:47"),
    read: true,
  }),
  create(ListedNoticeSchema, {
    key: { session: "8b0e5d21-6c4a-4f19-a7e3-2d9c1b5f0a47" },
    state: "done",
    title: "orchard · session 8b0e5d21",
    body: "Parser tests for nested scion grafting: all 41 cases pass.",
    time: at("@-1d 18:20"),
    read: true,
  }),
  create(ListedNoticeSchema, {
    key: { session: "c41f9a07-2e8b-4d63-9a15-7f0b3e6c2d98" },
    state: "failed",
    title: "kelp · session c41f9a07",
    body: "Kelp bed survey importer: the API refused the request.",
    time: at("@-1d 16:02"),
    read: true,
  }),
];

// alertKey names a notice's key as internal/alertinbox names an alert's: 'session:<id>' or 'alert:<name>'. A
// key that names none of those is a notice the fixtures do not turn into alerts, so it fails.
function alertKey(key: NoticeKey | undefined): string {
  if (key?.session) {
    return `session:${key.session}`;
  }
  if (key?.alert) {
    return `alert:${key.alert}`;
  }
  throw new Error("fixtures: notice key is not a session or alert key");
}

// inboxAlerts are the alerts the inbox serves, oldest first: one alert for each row of noticeHistory, made from the row. An
// alert whose row is read is seen, so its seen time is the row's own time, the only time the history holds for it. Take
// sends it cleared as seen, and List leaves it out, as an alert no device has seen is left open.
export const inboxAlerts: readonly Alert[] = [...noticeHistory].reverse().map((notice, index) =>
  create(AlertSchema, {
    id: `n-fixture-${index + 1}`,
    key: alertKey(notice.key),
    state: notice.state,
    title: notice.title,
    body: notice.body,
    time: notice.time,
    quiet: false,
    seen: notice.read ? notice.time : 0n,
  }),
);

// stackAlerts are the alerts the stack draws: the first five rows of noticeHistory, each open, under the row's own key,
// timed as its history row is, in the order the stack draws them.
export const stackAlerts: readonly Alert[] = noticeHistory.slice(0, 5).map((notice, index) =>
  create(AlertSchema, {
    id: `n-stack-${index + 1}`,
    key: alertKey(notice.key),
    state: notice.state,
    title: notice.title,
    body: notice.body,
    time: notice.time,
    quiet: false,
    seen: 0n,
  }),
);
