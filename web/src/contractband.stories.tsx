// The stories of ContractBand: the band under a held contract's head, while the design's four contracts are proposed and
// once three are accepted and their epics run, read over the fixture transport.

import type { Stories } from "./catalog/story";
import { ContractBand as Band } from "./contractband";
import { acceptedIn, feedId, historyId, officeEpic, officeGet, officeId, pilotsId, tideDesign } from "./fixtures/contractdesign";
import { shippedSlices } from "./fixtures/slices";
import { createFixtureTransport } from "./fixtures/transport";

const ignore = () => {};

// clients answer each proposed contract's Get: change-feed with nothing left, the others with something for the owner.
const clients = createFixtureTransport({
  ...shippedSlices,
  contractGets: {
    ...shippedSlices.contractGets,
    [feedId]: officeGet({ left: [] }),
    [officeId]: officeGet(),
    [pilotsId]: officeGet(),
    [historyId]: officeGet(),
  },
}).clients;

// running is the design once change-feed released, office-alerts and pilot-push build, and alert-history waits for both.
const running = tideDesign({
  feed: acceptedIn("released", feedId),
  office: acceptedIn("built", officeId),
  pilots: acceptedIn("reviewing", pilotsId),
  history: acceptedIn("held", historyId),
});

export const ContractBand: Stories = {
  // proposed is office-alerts held while all four contracts are proposed: change-feed has nothing left.
  proposed: () => (
    <Band design={tideDesign()} current={officeId} clients={clients} onOpenDesign={ignore} onOpenContract={ignore} />
  ),
  // running is office-alerts held once its epic builds: each chip leads with its epic's rim.
  running: () => (
    <Band
      design={running}
      current={officeId}
      clients={clients}
      epicMarkOf={(id) => (id === officeId ? officeEpic() : undefined)}
      onOpenDesign={ignore}
      onOpenContract={ignore}
    />
  ),
};
