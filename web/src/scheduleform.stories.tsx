// The stories of ScheduleForm: a new schedule from a conversation, an edit, and the phone's sheet.

import type { Stories } from "./catalog/story";
import { createFixtureTransport } from "./fixtures/transport";
import { makeSchedule } from "./fixtures/schedules";
import { ScheduleForm as FormView, type ScheduleTarget } from "./scheduleform";

const noop = () => {};
const client = createFixtureTransport().clients.schedules;
const fresh: ScheduleTarget = {
  project: { host: "halyard", dir: "/home/owner/code/lighthouse" }, name: "lighthouse", creator: "conversation", host: "halyard", engine: "Claude Code · opus",
};
const edited: ScheduleTarget = {
  schedule: makeSchedule({ id: "weekly", title: "Weekly tide report", timing: { cron: "0 9 * * 1", timeZone: "Europe/London" }, overrides: { host: "brine" } }),
};
const draw = (target: ScheduleTarget, sheet: boolean) => () => (
  <FormView client={client} target={target} hosts={[{ name: "halyard", offline: false }, { name: "brine", offline: true }]} sheet={sheet} onSaved={noop} onClose={noop} />
);

export const ScheduleForm: Stories = {
  "from-conversation": draw(fresh, false),
  edit: draw(edited, false),
  sheet: draw(fresh, true),
};
