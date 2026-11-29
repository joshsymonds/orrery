// The stories of WorkCard: a project page's card in round 6's three states, over the fixture transport's tree. Each card is
// a fixture thing as the tree hangs it, with a no-op opener. DesignWorkCard is round 8's card of a design on its project's
// page (section 4), drawn over a design of the fixture world's tide conversation, with its contracts and epics.

import { create, type MessageInitShape } from "@bufbuild/protobuf";

import type { Stories } from "./catalog/story";
import { liveEpoch } from "./fixtures/clock";
import { contracts } from "./fixtures/contracts";
import { epics, gets } from "./fixtures/epics";
import { blockOf } from "./epics";
import { ContractSchema } from "./gen/orrery/v1/contracts_pb";
import { DesignSchema, DesignsGetResponseSchema } from "./gen/orrery/v1/designs_pb";
import { EpicSchema, EpicsGetResponseSchema } from "./gen/orrery/v1/epics_pb";
import type { ContractItem, DesignNode, EpicNode, Hung } from "./tree";
import { DesignWorkCard as DesignCardView, designWorkCardOf, WorkCard as Card, workCardOf } from "./workcard";

const now = Date.parse(liveEpoch) / 1000;

const noop = () => {};

// epicOf hangs the fixture's listed epic under its conversation as the tree does, with its detail from the fixture's Get
// answer.
function epicOf(id: string): EpicNode {
  const listed = epics.epics.find((epic) => epic.id === id);
  if (listed === undefined) {
    throw new Error(`the fixture epics hold no row for ${id}`);
  }
  return { kind: "epic", key: `epic:${id}`, block: blockOf(listed, gets.get(id)), listed, contract: null };
}

// contractItem hangs the fixture's proposed contract under its conversation.
const contract: ContractItem = { kind: "contract", key: `contract:${contracts.contracts[0].id}`, contract: contracts.contracts[0] };

export const WorkCard: Stories = {
  // contract-waiting is a contract proposed and waiting to be read and accepted.
  "contract-waiting": () => <Card card={workCardOf(contract, now)} onOpen={noop} />,
  // epic-asks is an epic with an open question, which the card draws under its track.
  "epic-asks": () => <Card card={workCardOf(epicOf("lighthouse/rota-export"), now)} onOpen={noop} />,
  // epic-building is an epic whose tasks are under way, with nothing asked.
  "epic-building": () => <Card card={workCardOf(epicOf("orrery/orrery-followups"), now)} onOpen={noop} />,
};

// The design's four contracts, in its start order: change-feed first, the two senders after it, the history after both.
const slugs = ["change-feed", "office-alerts", "pilot-push", "alert-history"];
const afters = [[], ["change-feed"], ["change-feed"], ["office-alerts", "pilot-push"]];

// designNode is the design tide-alerts with its contracts in the states and epic phases given, each hung as the tree hangs
// it: a proposed contract as itself, an accepted one as its epic, with the detail given; and its record when given.
function designNode(
  states: { state: string; phase?: string; requirements?: string[] }[],
  record?: MessageInitShape<typeof DesignsGetResponseSchema>,
): DesignNode {
  const design = create(DesignSchema, {
    id: "orrery-0668c87/tide-alerts",
    title: "The harbour office and the pilots on shift are told when a published tide table changes",
    conversation: "sess-tide-16",
    created: BigInt(now - 70 * 60),
    contracts: slugs.map((slug, index) => ({
      id: `tidepool/${slug}`,
      position: BigInt(index + 1),
      state: states[index].state,
      epic: states[index].phase === undefined ? "" : `tidepool/${slug}`,
      epicPhase: states[index].phase ?? "",
      after: afters[index].map((after) => `tidepool/${after}`),
    })),
  });
  const hung = slugs.map((slug, index): Hung => {
    const { state, phase, requirements } = states[index];
    if (phase === undefined) {
      const item = create(ContractSchema, { id: `tidepool/${slug}`, title: slug, state, care: "severe", version: 1n });
      return { kind: "contract", key: `contract:tidepool/${slug}`, contract: item };
    }
    const shipped = phase === "released";
    const listed = create(EpicSchema, {
      id: `tidepool/${slug}`,
      repository: "tidepool",
      slug,
      live: !shipped,
      outcome: shipped ? "released" : phase === "ended_with_gaps" ? phase : "",
    } satisfies MessageInitShape<typeof EpicSchema>);
    const detail = create(EpicsGetResponseSchema, {
      requirements: (requirements ?? []).map((requirement, at) => ({ id: `R${at + 1}`, state: requirement })),
      centre: shipped ? "shipped" : "running",
    });
    return { kind: "epic", key: `epic:tidepool/${slug}`, block: blockOf(listed, detail), listed, contract: null };
  });
  return {
    kind: "design",
    key: "design:orrery-0668c87/tide-alerts",
    design,
    hung,
    record: record === undefined ? undefined : create(DesignsGetResponseSchema, record),
  };
}

export const DesignWorkCard: Stories = {
  // proposed is the design with its four contracts proposed, a question open on office-alerts and the steelman's closure
  // running: it asks, in attention.
  proposed: () => (
    <DesignCardView
      card={designWorkCardOf(
        designNode(
          slugs.map(() => ({ state: "proposed" })),
          {
            stage: {
              steps: [{ step: "s2", kind: "closure", subject: "the revised drafts", status: "running" }],
              questions: [{ id: 3n, text: "Every change, or the next two days?", contract: "tidepool/office-alerts" }],
            },
          },
        ),
        now,
      )}
      onOpen={noop}
    />
  ),
  // building is the design after acceptance: change-feed released, office-alerts and pilot-push building, alert-history
  // waiting for both, each line led by its epic's rim.
  building: () => (
    <DesignCardView
      card={designWorkCardOf(
        designNode([
          { state: "accepted", phase: "released", requirements: ["proven", "proven", "proven"] },
          { state: "accepted", phase: "building", requirements: ["proven", "in_flight", "in_flight", "not_reached"] },
          { state: "accepted", phase: "building", requirements: ["in_flight", "not_reached"] },
          { state: "accepted", phase: "held", requirements: ["not_reached", "not_reached"] },
        ]),
        now,
      )}
      onOpen={noop}
    />
  ),
  // owns-nothing is the design as it starts: a scout out and two questions for the owner, no contract yet.
  "owns-nothing": () => (
    <DesignCardView
      card={designWorkCardOf(
        {
          ...designNode(slugs.map(() => ({ state: "proposed" }))),
          design: create(DesignSchema, { id: "orrery-0668c87/tide-alerts", title: "Tide alerts", created: BigInt(now - 60) }),
          hung: [],
          record: create(DesignsGetResponseSchema, {
            stage: {
              steps: [{ step: "s1", kind: "research", subject: "Who is on shift?", status: "running" }],
              questions: [{ id: 1n }, { id: 2n }],
            },
          }),
        },
        now,
      )}
      onOpen={noop}
    />
  ),
};
