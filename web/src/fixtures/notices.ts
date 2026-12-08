// The notice fixtures: the history the Notices service lists and the notices its Watch shows, shaped as the server shapes
// them. A session notice is titled "<dir> · session <first 8 of id>", an epic's by its id, and an alert's by its
// summary under its name. Every epic notice reports waiting (internal/planner/attention.go attentionNotice); a
// question's body is its Q line and advice lines, and a release step's its tell and advice. The times are the fixtures'
// instant's, in the browser's UTC zone (clock.ts).

import { create } from "@bufbuild/protobuf";

import { type Alert, AlertSchema } from "../gen/orrery/v1/inbox_pb";
import {
  type InAppNotice,
  InAppNoticeSchema,
  type ListedNotice,
  ListedNoticeSchema,
  type NoticeKey,
} from "../gen/orrery/v1/notice_pb";
import { at } from "./clock";

// noticeHistory is the notice history Notices.List answers with, newest first. tidepool's conversation and rota-export
// are unread; the rest are read.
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
    key: { epic: "lighthouse/rota-export" },
    state: "waiting",
    title: "lighthouse/rota-export",
    body: [
      "Q1: Bump the embedded tz database? The pinned database lacks the 2026 Lisbon rule, so one fixture cannot pass. A bump changes go.mod, which is outside this unit’s owned files, and the contract says no dependency changes.",
      "  Keep the pin: Skip the Lisbon case. The contract holds: R5 is met for every port on today’s rota.",
      "  Allow the bump: A contract change. Adds go.mod to this task and reruns the full gate.",
      "  other: answer in your own words",
    ].join("\n"),
    block: { kind: "question", ref: "Q1" },
    time: at("@14:39"),
    read: false,
  }),
  create(ListedNoticeSchema, {
    key: { epic: "orrery/holder-scopes" },
    state: "waiting",
    title: "orrery/holder-scopes",
    body: "All four requirements proven. No gaps.",
    block: { kind: "report", ref: "" },
    time: at("@09:52"),
    read: true,
  }),
  create(ListedNoticeSchema, {
    key: { epic: "tidepool/offline-tables" },
    state: "waiting",
    title: "tidepool/offline-tables",
    body: ["CI is red on the tag. The step has no undo.", "Q2 release:", "  other: answer in your own words"].join("\n"),
    block: { kind: "release_step", ref: "2" },
    time: at("@09:31"),
    read: true,
  }),
  create(ListedNoticeSchema, {
    key: { alert: "disk-full" },
    state: "failed",
    title: "disk nearly full",
    body: "The state disk is 92% full on the gate box.",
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

// noticeStack is what Notices.Watch shows at the desk: the five notices that are showing, in the order the stack draws
// them. Each is a history row's own notice, without its time or read mark.
export const noticeStack: readonly InAppNotice[] = noticeHistory.slice(0, 5).map((notice) =>
  create(InAppNoticeSchema, {
    key: notice.key,
    state: notice.state,
    title: notice.title,
    body: notice.body,
    block: notice.block,
  }),
);

// alertKey names a notice's key as internal/alertinbox names an alert's: 'session:<id>', 'epic:<id>' or 'alert:<name>'. A
// key that names none of those is a notice the fixtures do not turn into alerts, so it fails.
function alertKey(key: NoticeKey | undefined): string {
  if (key?.session) {
    return `session:${key.session}`;
  }
  if (key?.epic) {
    return `epic:${key.epic}`;
  }
  if (key?.alert) {
    return `alert:${key.alert}`;
  }
  throw new Error("fixtures: notice key is not a session, epic or alert key");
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
    block: notice.block?.kind ?? "",
    message: notice.message,
    time: notice.time,
    quiet: false,
    seen: notice.read ? notice.time : 0n,
  }),
);

// stackAlerts are the alerts the stack draws when the five notices of noticeStack are showing: each is open, under the
// notice's own key, timed as its history row is, in the order the stack draws them.
export const stackAlerts: readonly Alert[] = noticeHistory.slice(0, 5).map((notice, index) =>
  create(AlertSchema, {
    id: `n-stack-${index + 1}`,
    key: alertKey(notice.key),
    state: notice.state,
    title: notice.title,
    body: notice.body,
    block: notice.block?.kind ?? "",
    message: notice.message,
    time: notice.time,
    quiet: false,
    seen: 0n,
  }),
);
