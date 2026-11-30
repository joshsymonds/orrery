// The stories of DesignsList: an invented conversation working two designs, one with its epics building and one asking
// questions before it has contracts, and steering one epic with no design. Every name, key and count here is invented.

import { create } from "@bufbuild/protobuf";

import type { Stories } from "./catalog/story";
import { DesignsList as List } from "./designslist";
import { DesignSchema, DesignsGetResponseSchema, DesignStageSchema } from "./gen/orrery/v1/designs_pb";
import { EpicSchema } from "./gen/orrery/v1/epics_pb";
import type { Row } from "./rows";
import { buildTree, type Convo } from "./tree";

const noop = () => undefined;
const now = 100_000;
const repository = "invented-1234567";

// row is the invented conversation that works the designs.
const row: Row = {
  key: "session:invented-conversation",
  id: "invented-conversation",
  archiveId: "invented-conversation",
  kind: "session",
  archiveKind: "session",
  label: "Invented backlog",
  project: "/work/invented",
  host: "",
  state: "working",
  summary: "",
  question: "",
  questionHash: "",
  tool: "",
  changed: now,
  seen: now,
  unseen: false,
  archived: false,
  putOff: false,
};

// epic is an invented epic the conversation steers, live.
const epic = (slug: string) =>
  create(EpicSchema, { id: `${repository}/${slug}`, repository, slug, live: true, steering: row.archiveId, outcome: "accepted" });

const built = create(DesignSchema, {
  id: "invented-design/tide-alerts",
  title: "Tide alerts",
  conversation: row.archiveId,
  created: BigInt(now - 3600),
  contracts: [
    { id: `${repository}/feed`, epic: `${repository}/feed`, state: "accepted", epicPhase: "released", position: 1n },
    { id: `${repository}/office`, epic: `${repository}/office`, state: "accepted", epicPhase: "accepted", position: 2n },
  ],
});
const asking = create(DesignSchema, {
  id: "invented-design/quiet-hours",
  title: "Quiet hours",
  conversation: row.archiveId,
  created: BigInt(now - 1800),
});

// convo is the invented conversation as the inbox's tree holds it.
const convo: Convo = (() => {
  const tree = buildTree({
    rows: [row],
    epics: [epic("feed"), epic("office"), epic("loose")],
    details: new Map(),
    contracts: [],
    designs: [built, asking],
    host: "",
    view: "inbox",
  });
  const found = tree.flatMap((project) => project.convos).find((candidate) => candidate.key === row.key);
  if (found === undefined) {
    throw new Error("the invented tree draws no conversation");
  }
  return found;
})();

// record is the asking design's record: two questions open.
const record = create(DesignsGetResponseSchema, {
  design: asking,
  stage: create(DesignStageSchema, { questions: [{ id: 1n }, { id: 2n }] }),
});

export const DesignsList: Stories = {
  several: () => (
    <List convo={convo} now={now} recordOf={(id) => (id === asking.id ? record : null)} onOpen={noop} />
  ),
};
