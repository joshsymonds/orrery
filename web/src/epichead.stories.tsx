// The stories of EpicHeadCommands: an invented epic's commands while it builds, and while it is paused.

import { create } from "@bufbuild/protobuf";

import type { Stories } from "./catalog/story";
import { EpicHeadCommands as Commands } from "./epichead";
import { EpicSchema, EpicsGetResponseSchema } from "./gen/orrery/v1/epics_pb";

const noop = () => undefined;
const calls = { pause: noop, resume: noop, stop: noop };

// building is an invented live epic in accepted, on an invented host.
const building = create(EpicsGetResponseSchema, {
  epic: create(EpicSchema, { id: "invented-repo/invented-epic", slug: "invented-epic", live: true, outcome: "accepted", host: "invented-host" }),
});

export const EpicHeadCommands: Stories = {
  building: () => <Commands detail={building} commands={calls} />,
  paused: () => <Commands detail={create(EpicsGetResponseSchema, { ...building, paused: true })} commands={calls} />,
};
