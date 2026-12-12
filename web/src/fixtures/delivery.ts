import { createClient, createRouterTransport } from "@connectrpc/connect";

import { Delivery, type DeliveryDecideRequest } from "../gen/orrery/v1/delivery_pb";

// The agreement tests use a proposed Plan at the version the fixture supplies.
export function proposedDelivery(version: bigint, decide?: (request: DeliveryDecideRequest) => Promise<void>) {
  return createClient(Delivery, createRouterTransport(({ service }) => {
    service(Delivery, {
      get: ({ contract }) => ({ record: {
        contract, version, state: "proposed",
        plan: { revision: 1n, version, changes: [{ id: `${contract}-first`, title: "Send office alerts" }] },
      } }),
      decide: async (request) => {
        await decide?.(request);
        return {};
      },
    });
  }));
}
