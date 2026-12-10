// The stories of DesignSheets: round 9's sheets with a tab each, from the fixtures' blueprint record. The head has gained a revision
// since the viewer last looked, so its tab says new; the store has not, so its tab says nothing.

import { createClient } from "@connectrpc/connect";

import type { Stories } from "../../catalog/story";
import { blueprintRecordOf } from "../../fixtures/magnum";
import { createFixtureTransport } from "../../fixtures/transport";
import { Blueprints } from "../../gen/orrery/v1/blueprints_pb";
import { DesignSheets as Sheets } from "./sheets";

const blueprints = createClient(Blueprints, createFixtureTransport().transport);

export const DesignSheets: Stories = {
  // round-9 is round 9's sheets: the head new at its second revision, which the viewer had not seen, and the store as he left it.
  "round-9": () => (
    <Sheets
      record={blueprintRecordOf("accounts-round9")}
      looked={{ head: { revision: 1, pins: 4 }, store: { revision: 1, pins: 2 } }}
      roomWidth={640}
      blueprints={blueprints}
    />
  ),
};
