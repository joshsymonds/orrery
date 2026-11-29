// The stories of WorkLink, what a conversation is working on in its title row: one link, two links at the desk, and the
// phone's one link, with the "+n" control for the rest. Every name and key here is invented.

import { create } from "@bufbuild/protobuf";

import type { Stories } from "./catalog/story";
import { EpicRequirementSchema } from "./gen/orrery/v1/epics_pb";
import type { WorkLinkItem } from "./work";
import { WorkLink as Links } from "./worklink";

const noop = () => undefined;

// rim is an invented epic's mark: one requirement proven of three, running.
const rim = {
  centre: "running",
  requirements: [
    create(EpicRequirementSchema, { id: "R1", state: "proven" }),
    create(EpicRequirementSchema, { id: "R2", state: "in_flight" }),
    create(EpicRequirementSchema, { id: "R3", state: "not_reached" }),
  ],
};

const design: WorkLinkItem = {
  kind: "design",
  key: "design:invented-1234567/round8-links",
  id: "invented-1234567/round8-links",
  name: "round8-links",
  face: { kind: "design", dots: ["ok", "live", "live", "quiet"] },
  kids: ["contract:widgets/rail", "epic:widgets/rail"],
};
const epic: WorkLinkItem = {
  kind: "epic",
  key: "epic:widgets/rail",
  id: "widgets/rail",
  name: "rail",
  face: { kind: "epic", mark: rim },
  kids: [],
};
const contract: WorkLinkItem = {
  kind: "contract",
  key: "contract:c-picker",
  id: "c-picker",
  name: "picker",
  face: { kind: "contract", tone: "attention" },
  kids: [],
};
const other: WorkLinkItem = {
  kind: "design",
  key: "design:invented-1234567/quiet-hours",
  id: "invented-1234567/quiet-hours",
  name: "quiet-hours",
  face: { kind: "design", dots: [] },
  kids: [],
};

export const WorkLink: Stories = {
  one: () => <Links items={[epic]} narrow={false} onOpen={noop} onAll={noop} />,
  two: () => <Links items={[design, epic]} narrow={false} onOpen={noop} onAll={noop} />,
  many: () => <Links items={[design, other, epic, contract]} narrow={false} onOpen={noop} onAll={noop} />,
  phone: () => <Links items={[design, epic, contract]} narrow={true} lit="epic:widgets/rail" onOpen={noop} onAll={noop} />,
};
