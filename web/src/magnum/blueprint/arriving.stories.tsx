// The stories of Arriving: a sheet of a design's blueprints as its Field.Watch events from the fixtures move it on. Each story
// runs its arrivals on the browser's clock, so they play as the story opens; the reduced-motion story draws each arrival as a cut.

import type { BlueprintRecord, Sheet } from "../../gen/orrery/v1/blueprint_pb";
import { FieldWatchResponseSchema } from "../../gen/orrery/v1/field_pb";
import type { FieldEvent } from "../../gen/orrery/v1/fieldevent_pb";
import type { Story, Stories } from "../../catalog/story";
import { blueprintRecordOf, decodeFixture } from "../../fixtures/magnum";
import accountsWatch from "../../../../testdata/magnum/json/field_watch_accounts_round9.json";
import hostsPushWatch from "../../../../testdata/magnum/json/field_watch_hosts_push.json";
import { Arriving as ArrivingView, type Clock } from "./arriving";
import type { Moment } from "./model";

// liveClock is the clock the stories run on: the browser's time, and its own timeouts.
const liveClock: Clock = {
  now: () => performance.now(),
  after: (ms, run) => {
    const timer = setTimeout(run, ms);
    return () => clearTimeout(timer);
  },
};

// watchEvents gives a fixture's Field.Watch events, in order, each frame's event.
function watchEvents(frames: unknown[]): FieldEvent[] {
  return frames.map((frame) => {
    const event = decodeFixture(FieldWatchResponseSchema, frame).event;
    if (event === undefined) {
      throw new Error("a Field.Watch frame holds no event");
    }
    return event;
  });
}

// through gives the events up to and including sequence number seq.
function through(events: FieldEvent[], seq: number): FieldEvent[] {
  return events.filter((event) => event.seq <= BigInt(seq));
}

// sheetOf is the sheet of a record with id, which the record must hold.
function sheetOf(record: BlueprintRecord, id: string): Sheet {
  const sheet = record.sheets.find((s) => s.id === id);
  if (sheet === undefined) {
    throw new Error(`${record.design} has no sheet ${id}`);
  }
  return sheet;
}

// sheetStory is the story of one sheet: its design's record, the moment it stands at, and the events it has been given.
function sheetStory(design: string, sheetId: string, moment: Moment, events: FieldEvent[], reduced: boolean): Story {
  return () => {
    const record = blueprintRecordOf(design);
    return (
      <ArrivingView
        record={record}
        sheet={sheetOf(record, sheetId)}
        moment={moment}
        roomWidth={864}
        events={events}
        clock={liveClock}
        reduced={reduced}
      />
    );
  };
}

// accounts round 9's web head stands at its capture 6, and its events move it on: its first batch fills its regions, its second
// batch passes with a gap, its third fills them again, and its part lands with a sheen across them and pins ruled on it.
const headAtSix: Moment = { revision: 2, column: { kind: "capture", ordinal: 6 }, reached: 6 };
const accountsEvents = watchEvents(accountsWatch);

// hosts push's take sheet stands at its capture 2, before host protocol's batch: the batch fills its three regions, and the landing
// after it crosses them with a sheen.
const takeAtTwo: Moment = { revision: 1, column: { kind: "capture", ordinal: 2 }, reached: 2 };
const hostsEvents = watchEvents(hostsPushWatch);

export const Arriving: Stories = {
  "accounts-round9-head-pour": sheetStory("accounts-round9", "head", headAtSix, through(accountsEvents, 20), false),
  "accounts-round9-head-landing": sheetStory("accounts-round9", "head", headAtSix, through(accountsEvents, 29), false),
  "hosts-push-take-pour-and-landing": sheetStory("hosts-push", "take", takeAtTwo, through(hostsEvents, 6), false),
  "hosts-push-take-reduced": sheetStory("hosts-push", "take", takeAtTwo, through(hostsEvents, 6), true),
};
