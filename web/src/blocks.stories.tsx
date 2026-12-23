// The stories of the blocks: round 6's YouBlock states, Default, FromPhone and Sending, and its EventBlock. Block's stories are the YouBlock's, which Block draws (catalog/coverage.ts storyRenames).
// Every state draws inside the reader's element, where the reader's CSS applies.

import { EventBlock as EventBlockShape, YouBlock as YouBlockShape } from "./blocks";
import { type Stories, inReader } from "./catalog/story";
import { at } from "./fixtures/clock";

export const YouBlock: Stories = inReader({
  default: () => <YouBlockShape text="The uploader loses readings whenever the collector is unreachable. Make it retry." time={at("@14:02")} />,
  "from-phone": () => <YouBlockShape text="Pin the Lisbon case first, then the rest." time={at("@14:05")} phone />,
  sending: () => <YouBlockShape text="Keep the pin and skip the Lisbon case." sending />,
});

export const EventBlock: Stories = inReader({
  default: () => <EventBlockShape text="The step **rota-export** finished. Its result is ready to read." time={at("@13:58")} />,
});
