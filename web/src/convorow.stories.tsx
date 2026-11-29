// The stories of ConvoRow: a conversation's row with what it steers under it, in each of round 6's five states. The rows
// are the fixture conversations the tree draws on the serving host, drawn with the real InboxRow, and the steered things
// are the fixture epics and contracts with no-op actions. Round 8's design blocks (section 4) are drawn over the offline
// tables conversation, with a design of their own: what it asks, its running steps, its epics after acceptance, and a design
// that owns nothing.

import { create, type MessageInitShape } from "@bufbuild/protobuf";
import type { VNode } from "preact";

import type { Stories } from "./catalog/story";
import { ConvoRow as ConvoRowView, RunRow as RunRowView } from "./convorow";
import { liveEpoch } from "./fixtures/clock";
import { shippedSlices } from "./fixtures/slices";
import { ContractSchema } from "./gen/orrery/v1/contracts_pb";
import { DesignSchema, DesignsGetResponseSchema } from "./gen/orrery/v1/designs_pb";
import { EpicSchema, EpicsGetResponseSchema } from "./gen/orrery/v1/epics_pb";
import type { HeldThing } from "./held";
import { inboxColumn } from "./inboxframe";
import { InboxRow } from "./inboxrow";
import type { MenuEntry } from "./menu";
import { type Row, rowsFrom } from "./rows";
import { buildTree, type Convo, type TreeInput } from "./tree";

// now is the instant the fixtures are set at, in unix seconds, as the page takes it.
const now = Date.parse(liveEpoch) / 1000;

// tree is the inbox tree of the fixtures, as the page places them on the serving host.
const tree = buildTree({
  rows: rowsFrom(shippedSlices.panes.panes, shippedSlices.sessions.sessions, shippedSlices.headless.sessions),
  epics: shippedSlices.epics.epics,
  details: shippedSlices.gets,
  contracts: shippedSlices.contracts.contracts,
  host: shippedSlices.host.host,
  view: "inbox",
});

// convoOf is the conversation the tree draws for the row key, which the fixtures must hold.
function convoOf(rowKey: string): Convo {
  const convo = tree.flatMap((project) => project.convos).find((candidate) => candidate.row?.key === rowKey);
  if (convo === undefined) {
    throw new Error(`the fixture tree draws no conversation for ${rowKey}`);
  }
  return convo;
}

const noop = () => {};

// row draws the conversation's row as one line of the inbox list, with its More holding the items the App gives a row.
function row(line: Row): VNode {
  const items: MenuEntry[] = [
    { label: "Open in a new window", icon: "open", onSelect: noop },
    ...(line.unseen ? [{ label: "Mark seen", icon: "check", kbd: "x", onSelect: noop } satisfies MenuEntry] : []),
    ...(line.archiveKind === "none" ? [] : ["sep" as const, { label: "Archive", icon: "archive", onSelect: noop } satisfies MenuEntry]),
  ];
  return (
    <InboxRow
      row={line}
      now={now}
      cursor={false}
      more={{ open: false, items, toggle: noop, close: noop }}
      onOpen={noop}
      onSeen={noop}
    />
  );
}

// convo draws the conversation with key, and what it steers under it, in the inbox column, with the cursor on no thing and
// held as the thing the desk holds open, if any.
function convo(key: string, held: HeldThing | null = null): VNode {
  return inboxColumn(
    <ConvoRowView
      convo={convoOf(key)}
      now={now}
      cursorKey=""
      endedOpen={false}
      onEnded={noop}
      renderRow={row}
      onSelect={noop}
      held={held}
    />,
  );
}

// The design stories' conversation: the offline tables conversation, at rest, and its session.
const offlineKey = "pane:halyard:%17";
const offlineSession = "sess-offline-17";
const designId = "orrery-0668c87/tide-alerts";
const slugs = ["change-feed", "office-alerts", "pilot-push", "alert-history"];

// designTree is the fixture rows with a design of the offline tables conversation, tide-alerts, and what the init gives:
// its contracts, its epics and their details, and its record.
function designTree(init: Partial<TreeInput> & { design?: MessageInitShape<typeof DesignSchema> }): Convo {
  const rows = rowsFrom(shippedSlices.panes.panes, shippedSlices.sessions.sessions, shippedSlices.headless.sessions);
  const design = create(DesignSchema, {
    id: designId,
    title: "The harbour office and the pilots on shift are told when a published tide table changes, and what changed",
    conversation: offlineSession,
    created: BigInt(now - 6 * 60),
    ...init.design,
  });
  const projects = buildTree({
    rows,
    epics: init.epics ?? [],
    details: init.details ?? new Map(),
    contracts: init.contracts ?? [],
    designs: [design],
    records: init.records,
    host: shippedSlices.host.host,
    view: "inbox",
  });
  const convo = projects.flatMap((project) => project.convos).find((candidate) => candidate.key === offlineKey);
  if (convo === undefined) {
    throw new Error("the fixture tree draws no offline tables conversation");
  }
  return convo;
}

// designConvo draws a design story's conversation in the inbox column.
function designConvo(convo: Convo): VNode {
  return inboxColumn(
    <ConvoRowView convo={convo} now={now} cursorKey="" endedOpen={false} onEnded={noop} renderRow={row} onSelect={noop} />,
  );
}

// proposedDesign is tide-alerts with its four contracts proposed, office-alerts with a decision and a question of its own,
// a scout and the steelman's discovery running, and two questions open.
function proposedDesign(): Convo {
  return designTree({
    design: { contracts: slugs.map((slug, index) => ({ id: `work/${slug}`, position: BigInt(index + 1), state: "proposed" })) },
    contracts: slugs.map((slug, index) =>
      create(ContractSchema, {
        id: `work/${slug}`,
        repository: "/home/owner/code/tidepool",
        title: slug,
        care: index === 0 ? "serious" : "severe",
        state: "proposed",
        conversation: offlineSession,
        version: 1n,
        openDecisions: index === 1 ? 1n : 0n,
      }),
    ),
    records: new Map([
      [
        designId,
        create(DesignsGetResponseSchema, {
          stage: {
            steps: [{ step: "s1", kind: "research", subject: "How many tables change on a normal day?", status: "running" }],
            questions: [
              { id: 3n, text: "Every change, or only the next two days?", contract: "work/office-alerts" },
              { id: 5n, text: "A change missed while down: send it late, or report it?" },
            ],
          },
        }),
      ],
    ]),
  });
}

// epicsDesign is tide-alerts after acceptance: change-feed released, office-alerts building, pilot-push ended with gaps,
// and alert-history, which starts after both senders, unable to start.
function epicsDesign(): Convo {
  const phases = ["released", "building", "ended_with_gaps", "held"];
  const epic = (slug: string, init: MessageInitShape<typeof EpicSchema>) =>
    create(EpicSchema, { id: `work/${slug}`, repository: "work", slug, live: true, path: "/home/owner/code/tidepool", steering: offlineSession, ...init });
  return designTree({
    design: {
      contracts: slugs.map((slug, index) => ({
        id: `work/${slug}`,
        position: BigInt(index + 1),
        state: "accepted",
        epic: `work/${slug}`,
        epicPhase: phases[index],
        after: index === 0 ? [] : index === 3 ? ["work/office-alerts", "work/pilot-push"] : ["work/change-feed"],
      })),
    },
    epics: [
      epic("change-feed", { live: false, outcome: "released" }),
      epic("office-alerts", {}),
      epic("pilot-push", { outcome: "ended_with_gaps" }),
      epic("alert-history", {}),
    ],
    details: new Map([
      ["work/office-alerts", create(EpicsGetResponseSchema, { requirements: [{ id: "R1", state: "proven" }, { id: "R2", state: "in_flight" }, { id: "R3" }, { id: "R4" }] })],
      ["work/pilot-push", create(EpicsGetResponseSchema, { requirements: [{ id: "R1", state: "failed" }, { id: "R2", state: "proven" }] })],
      ["work/alert-history", create(EpicsGetResponseSchema, { requirements: [{ id: "R1" }, { id: "R2" }] })],
    ]),
  });
}

// bareDesign is tide-alerts the moment it starts, owning nothing: a scout out, and four questions for the owner.
function bareDesign(): Convo {
  return designTree({
    records: new Map([
      [
        designId,
        create(DesignsGetResponseSchema, {
          stage: {
            steps: [{ step: "s1", kind: "research", subject: "How is a table published, and what identifies one?", status: "running" }],
            questions: [{ id: 1n }, { id: 2n }, { id: 3n }, { id: 4n }],
          },
        }),
      ],
    ]),
  });
}

export const ConvoRow: Stories = {
  // from-shell is the headless conversation that steers buoy-feeds, started from the shell.
  "from-shell": () => convo("session:6c2f9e14-3a7b-4d58-9b0e-2f7a1c8d4e55"),
  // plain is the lamp's conversation, which steers nothing, so it draws its row alone.
  plain: () => convo("pane:halyard:%11"),
  // steers-epic is the rota planner, which steers the rota-export epic.
  "steers-epic": () => convo("pane:halyard:%14"),
  // steers-several is the follow-ups conversation, which steers four epics.
  "steers-several": () => convo("pane:halyard:%22"),
  // wrote-contract is the tide conversation, which wrote the tide-alerts contract.
  "wrote-contract": () => convo("pane:halyard:%16"),
  // held is the follow-ups conversation holding its orbit-labels epic open: its block is the tab, its row and the epic's row
  // run their necks out to the inbox's edge, and the epic's row is in the open colour.
  held: () => convo("pane:halyard:%22", { kind: "epic", key: "epic:orrery/orbit-labels", convo: "pane:halyard:%22" }),
  // design-asks is a design whose four contracts are proposed: under its summary what it asks, then its scout running, then
  // its contracts, each naming what it leaves.
  "design-asks": () => designConvo(proposedDesign()),
  // design-epics is a design after acceptance: an epic building, one ended with gaps, one that cannot start with its rim grey,
  // and the released one quiet at the foot.
  "design-epics": () => designConvo(epicsDesign()),
  // design-owns-nothing is a design that has just started: it says it is researching and has questions for the owner, and
  // its conversation's row is waiting.
  "design-owns-nothing": () => designConvo(bareDesign()),
};

// runRow draws one running thing's row in the inbox column. Its held state is drawn in its conversation's tab, where its
// neck has somewhere to run, by the activity stories of the held card.
function runRow(item: { key: string; who: string; what: string; quiet: boolean }): VNode {
  return inboxColumn(<RunRowView item={item} held={false} move="" onSelect={noop} />);
}

export const RunRow: Stories = {
  // agent is a sub-agent running for its conversation: who it is and what it is for.
  agent: () => runRow({ key: "running:t1", who: "Explore", what: "Find every caller of keeperFor", quiet: false }),
  // shell is a shell left running, quiet.
  shell: () => runRow({ key: "running:t2", who: "shell", what: "just dev: the tide tables server on :8088", quiet: true }),
  // step is a design's scout, as its design's well draws it.
  step: () => runRow({ key: "running:s1", who: "scout", what: "How is a table published, and what identifies one?", quiet: false }),
};
