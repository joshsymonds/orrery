// The stories of the inbox rail's tiles: round 6's Tile on the collapsed inbox's rail, one story for each of its states.
// The project tiles are round 7's B2c tiles: the project's whole name set sideways, its count above and its dots below.
// The lineage under a project's tile is round 8's: a pill per conversation, a pill per design, and a mark for each contract or epic.

import { create } from "@bufbuild/protobuf";

import type { Stories } from "./catalog/story";
import type { MarkDetail } from "./epicrow";
import { EpicRequirementSchema } from "./gen/orrery/v1/epics_pb";
import { ProjectTile, RailLineage as Lineage, RailTile } from "./inboxrail";
import type { LineageConvo, RailTileModel } from "./railtiles";

const noop = () => undefined;

// tileOf is a project's tile model: quiet unless it counts, is live or is new, and titled as railTiles titles it.
function tileOf(name: string, init: Partial<RailTileModel> = {}): RailTileModel {
  const n = init.n ?? 0;
  const fresh = init.fresh ?? false;
  return {
    key: `|/home/owner/code/${name}`,
    name,
    n,
    live: false,
    fresh,
    quiet: n === 0 && !fresh,
    cur: false,
    title: n === 0 ? name : `${name}: ${n} ${n === 1 ? "waits" : "wait"} on you`,
    ...init,
  };
}

export const Tile: Stories = {
  mark: () => <RailTile mark bare label="Expand the inbox" tip="Expand the inbox  b" onClick={noop} />,
  project: () => <ProjectTile tile={tileOf("lighthouse")} onClick={noop} />,
  "project-waiting": () => <ProjectTile tile={tileOf("tidepool", { n: 3, live: true })} onClick={noop} />,
  "project-new": () => <ProjectTile tile={tileOf("almanac", { fresh: true })} onClick={noop} />,
  current: () => <ProjectTile tile={tileOf("lighthouse", { n: 1, live: true, cur: true })} onClick={noop} />,
  new: () => <RailTile icon="plus" tone="primary" label="New session" onClick={noop} />,
};

// The lineage's conversations: tidepool's session works the design Tide alerts, with an epic and a contract under it; the
// design's epic is open in the first story. twoDesigns has the session work two designs, each a stack of its own. The epic
// alerts draws its rim: one requirement proven, one being worked, two not reached.
const tide = { key: "design:tide", name: "Tide alerts" };
const alertsMark: MarkDetail = {
  requirements: ["proven", "in_flight", "not_reached", "not_reached"].map((state, index) =>
    create(EpicRequirementSchema, { id: `R${index + 1}`, state }),
  ),
  centre: "running",
};
const alerts = { key: "epic:tide/alerts", kind: "epic" as const, name: "alerts", detail: alertsMark, ended: false };
const table = { key: "contract:tide/table", kind: "contract" as const, name: "table", detail: null, ended: false };
const oneDesign: LineageConvo[] = [
  {
    key: "sess-tide",
    held: false,
    row: true,
    running: [],
    own: [],
    designs: [{ ...tide, open: false, steps: [], marks: [{ ...alerts, open: false }, { ...table, open: false }] }],
  },
];
const openEpic: LineageConvo[] = [
  {
    key: "sess-tide",
    held: true,
    row: true,
    running: [],
    own: [],
    designs: [{ ...tide, open: false, steps: [], marks: [{ ...alerts, open: true }, { ...table, open: false }] }],
  },
];
// heldConvo is the session the open epic alerts holds: it steers the epic alerts in no design, which is open, so the epic
// is its own mark, drawn before the design Tide alerts with its table.
const heldConvo: LineageConvo[] = [
  {
    key: "sess-tide",
    held: true,
    row: true,
    running: [],
    own: [{ ...alerts, open: true }],
    designs: [{ ...tide, open: false, steps: [], marks: [{ ...table, open: false }] }],
  },
];
const twoDesigns: LineageConvo[] = [
  {
    key: "sess-tide",
    held: false,
    row: true,
    running: [],
    own: [],
    designs: [
      { ...tide, open: false, steps: [], marks: [{ ...table, open: false }] },
      {
        key: "design:feed",
        name: "Harbour feed",
        open: false,
        steps: [],
        marks: [
          { key: "epic:feed/ingest", kind: "epic", name: "ingest", open: false, detail: null, ended: false },
          { key: "epic:feed/publish", kind: "epic", name: "publish", open: false, detail: null, ended: false },
        ],
      },
    ],
  },
];

// heldRunning is the session holding its sub-agent open: its tab marks the sub-agent, open, and a shell, and the design's
// running scout.
const heldRunning: LineageConvo[] = [
  {
    key: "sess-tide",
    held: true,
    row: true,
    running: [
      { key: "running:t1", who: "Explore", what: "Find every caller of keeperFor", quiet: false, open: true },
      { key: "running:t2", who: "shell", what: "just dev", quiet: true, open: false },
    ],
    own: [],
    designs: [
      {
        ...tide,
        open: false,
        steps: [{ key: "running:s1", who: "scout", what: "Who is on shift?", quiet: false, open: false }],
        marks: [{ ...alerts, open: false }, { ...table, open: false }],
      },
    ],
  },
];

const tidepool = "|/home/owner/code/tidepool";

export const RailLineage: Stories = {
  design: () => <Lineage projectKey={tidepool} convos={oneDesign} onPress={noop} />,
  "two-designs": () => <Lineage projectKey={tidepool} convos={twoDesigns} onPress={noop} />,
  open: () => <Lineage projectKey={tidepool} convos={openEpic} onPress={noop} />,
  held: () => <Lineage projectKey={tidepool} convos={heldConvo} onPress={noop} />,
  // held-running is the session holding its sub-agent open as a card: the tab marks what runs for it, the sub-agent and a
  // shell, and the design's scout in the design's pill; the sub-agent's mark is the neck.
  "held-running": () => <Lineage projectKey={tidepool} convos={heldRunning} onPress={noop} />,
};
