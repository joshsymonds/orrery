// The fixture slices: the data the in-memory fixture transport answers with, one field per answer. sampleSlices is the
// set the transport serves when it is given none.

import type { Schedule, ScheduleRun } from "../gen/orrery/v1/schedules_pb";
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import type { Code } from "@connectrpc/connect";

import type { Account, RouteRegistry } from "../gen/orrery/v1/accounts_pb";
import type { Alert } from "../gen/orrery/v1/inbox_pb";
import type { UsageReading, UsageSeatSpend } from "../gen/orrery/v1/usage_pb";
import {
  type HostStatusResponse,
  type ListHeadlessResponse,
  ListHeadlessResponseSchema,
  type ListResponse,
  type PanesListResponse,
  PanesListResponseSchema,
  type PickerRowSchema,
  type SessionsWatchConversationResponse,
  type WatchConversationResponse,
} from "../gen/orrery/v1/orrery_pb";
import { accounts, registry } from "./accounts";
import { host } from "./host";
import { inboxAlerts, stackAlerts } from "./notices";
import { panes, paneStreams } from "./panes";
import { headless, sessions, sessionStreams } from "./sessions";
import { usageReadings, usageSpend } from "./usage";

// PickerRowInit is one row of a Picker.Ask answer, as a plain object.
export type PickerRowInit = MessageInitShape<typeof PickerRowSchema>;

// AskAnswer is what Picker.Ask answers with for the words it is asked: the rows it finds, a call held open until it
// aborts, or a failure with the Connect code the call fails with.
export type AskAnswer =
  | { readonly rows: readonly PickerRowInit[] }
  | { readonly held: true }
  | { readonly failure: Code };

// Slices is the data a fixture transport answers with. asks holds the answer Picker.Ask gives for each words, and words with
// no entry are refused. fail holds the procedures that answer Unavailable, and hold the procedures that stay unanswered until
// their call aborts, each named as "orrery.v1.Panes/List".
export interface Slices {
  readonly panes: PanesListResponse;
  readonly sessions: ListResponse;
  readonly headless: ListHeadlessResponse;
  readonly host: HostStatusResponse;
  readonly paneStreams: ReadonlyMap<string, WatchConversationResponse>;
  readonly sessionStreams: ReadonlyMap<string, SessionsWatchConversationResponse>;
  // alerts are the alerts the inbox serves, oldest first. An alert with a seen time is one a device has seen: Take sends it
  // cleared as seen after the alerts, and List leaves it out.
  readonly alerts: readonly Alert[];
  // say is how the fixture answers Control.Say. refused fails it as a session that takes no messages does, and unanswered
  // fails it as a call with no answer does. Unset, the write is absorbed.
  readonly say?: "refused" | "unanswered";
  // interrupt is how the fixture answers Control.Interrupt: with texts, the messages it cancels from the queue. then is the
  // next frame each open conversation stream of the session sends once the interrupt is called, after which the stream
  // stays open until its call aborts. Unset, the interrupt is absorbed and no texts come back.
  readonly interrupt?: { texts: string[]; then?: SessionsWatchConversationResponse };
  // keysThen is the next frame each open conversation stream of a pane sends once Panes.SendKeys is called for that pane,
  // by pane id, after which the stream stays open until its call aborts. Unset, the keys are absorbed and no frame comes.
  readonly keysThen?: ReadonlyMap<string, WatchConversationResponse>;
  readonly asks: ReadonlyMap<string, AskAnswer>;
  readonly fail?: ReadonlySet<string>;
  readonly hold?: ReadonlySet<string>;
  // accounts and registry are the accounts and route registry Accounts.List and Routes.Get answer from at the start. The
  // fixture's accounts service changes its own copy, so these are never changed.
  readonly accounts: readonly Account[];
  readonly registry: RouteRegistry;
  // readings and spend are the Usage.Readings and Usage.Spend answers at the start. The fixture's usage service seeds its
  // own copy from them, so these are never changed.
  readonly readings: readonly UsageReading[];
  readonly spend: readonly UsageSeatSpend[];
  // schedules and scheduleRuns, by schedule id, are what the Schedules service starts from. Unset, no project has any.
  readonly schedules?: readonly Schedule[];
  readonly schedulePrimaries?: Readonly<Record<string, string>>;
  readonly scheduleRuns?: Readonly<Record<string, ScheduleRun[]>>;
}

// sampleSlices is the data the fixture transport serves when it is given no slices.
export const sampleSlices: Slices = {
  panes,
  sessions,
  headless,
  host,
  paneStreams,
  sessionStreams,
  alerts: inboxAlerts,
  asks: new Map<string, AskAnswer>(),
  accounts,
  registry,
  readings: usageReadings,
  spend: usageSpend,
};

// noticeStackSlices are the sample slices with the inbox serving the five open alerts the stack draws.
export const noticeStackSlices: Slices = { ...sampleSlices, alerts: stackAlerts };

// noNoticeSlices are the sample slices with no alert, so the inbox serves none.
export const noNoticeSlices: Slices = { ...sampleSlices, alerts: [] };

// emptySlices is the world with nothing running: no panes and no headless sessions. Every other answer is the sample one.
export const emptySlices: Slices = {
  ...sampleSlices,
  panes: create(PanesListResponseSchema, { panes: [] }),
  headless: create(ListHeadlessResponseSchema, { sessions: [] }),
};
