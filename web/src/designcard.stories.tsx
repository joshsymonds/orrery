// The stories of DesignCard, the contracts of a design on its page: four contracts proposed, each with what it leaves the
// owner, one long; one set aside with the contract after it unable to go on; and every contract accepted, its epics in
// their states. Every name and word is invented (fixtures/design.ts).

import type { Stories } from "./catalog/story";
import { DesignCard as Card } from "./designcard";
import { acceptedAll, designOf, feed, history, listedContracts, office, pilots, proposedAll, proposedGets } from "./fixtures/design";

const noop = () => undefined;

export const DesignCard: Stories = {
  proposed: () => <Card design={designOf(proposedAll)} contracts={listedContracts()} gets={proposedGets()} onOpenContract={noop} />,
  "set-aside": () => (
    <Card
      design={designOf({
        [feed]: { state: "accepted", phase: "accepted" },
        [office]: { state: "accepted", phase: "held" },
        [pilots]: { state: "set_aside" },
        [history]: { state: "proposed" },
      })}
      contracts={listedContracts()}
      gets={proposedGets()}
      onOpenContract={noop}
    />
  ),
  accepted: () => (
    <Card
      design={designOf(acceptedAll(["released", "built", "ended_with_gaps", "held"]))}
      contracts={listedContracts()}
      onOpenContract={noop}
    />
  ),
};
