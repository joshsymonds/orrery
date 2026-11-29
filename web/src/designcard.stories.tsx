// The stories of DesignCard, the contracts of a design on its page: four contracts proposed, each with what it leaves the
// owner, one long; one set aside with the contract after it unable to go on; and every contract accepted, its epics in
// their states. Every name and word is invented (fixtures/design.ts).

import type { Stories } from "./catalog/story";
import { DesignCard as Card } from "./designcard";
import { acceptedAll, designOf, feed, history, office, pilots, proposedAll, proposedGets } from "./fixtures/design";
import { ContractSchema } from "./gen/orrery/v1/contracts_pb";
import { create } from "@bufbuild/protobuf";

const noop = () => undefined;

// listed are the four contracts as the list holds them, with their version and level of care.
const listed = [
  create(ContractSchema, { id: feed, version: 1n, care: "serious", state: "proposed" }),
  create(ContractSchema, { id: office, version: 1n, care: "severe", state: "proposed" }),
  create(ContractSchema, { id: pilots, version: 1n, care: "severe", state: "proposed" }),
  create(ContractSchema, { id: history, version: 1n, care: "limited", state: "proposed" }),
];

export const DesignCard: Stories = {
  proposed: () => <Card design={designOf(proposedAll)} contracts={listed} gets={proposedGets()} onOpenContract={noop} />,
  "set-aside": () => (
    <Card
      design={designOf({
        [feed]: { state: "accepted", phase: "accepted" },
        [office]: { state: "accepted", phase: "held" },
        [pilots]: { state: "set_aside" },
        [history]: { state: "proposed" },
      })}
      contracts={listed}
      gets={proposedGets()}
      onOpenContract={noop}
    />
  ),
  accepted: () => (
    <Card design={designOf(acceptedAll(["released", "built", "ended_with_gaps", "held"]))} contracts={listed} onOpenContract={noop} />
  ),
};
