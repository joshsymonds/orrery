// The stories of BlockedGoal: Common Frame's planet as it stands while its goal has nothing to show it is done, drawn in the design's
// sheets. Its goal is the last tab, It should feel lonely out there; press that tab to see the goal, and press an offer or Leave this
// goal out to see the answer the fixture gives.

import { createClient } from "@connectrpc/connect";

import type { Stories } from "../../catalog/story";
import { planetBeforeOffer } from "../../fixtures/magnum";
import { createFixtureTransport } from "../../fixtures/transport";
import { Blueprints } from "../../gen/orrery/v1/blueprints_pb";
import { DesignSheets } from "./sheets";

const blueprints = createClient(Blueprints, createFixtureTransport().transport);

export const BlockedGoal: Stories = {
  // planet-blocked: the planet before the owner's call, with ask as he last looked at it, two pins on it.
  "cf-planet": () => (
    <DesignSheets
      record={planetBeforeOffer()}
      looked={{ ask: { revision: 1, pins: 2 } }}
      roomWidth={640}
      blueprints={blueprints}
    />
  ),
};
