// The stories of StepCard: a step's end in a conversation, passed, failed and stopped. Every state draws inside the
// reader's element, where the reader's CSS applies.

import { type Stories, inReader } from "./catalog/story";
import { at } from "./fixtures/clock";
import * as card from "./stepcard";

const stepResult = () => Promise.resolve('{"answer":"The export writes one row per shift."}');

export const StepCard: Stories = inReader({
  done: () => (
    <card.StepCard
      event={{ step: "step-7", agent: "builder", end: "done", brief: ["answer: The export writes one row per shift."] }}
      time={at("@14:06")}
      stepResult={stepResult}
    />
  ),
  "checks-failed": () => (
    <card.StepCard
      event={{ step: "step-8", agent: "builder", end: "checks_failed", brief: ["Reason: `just check` failed in `web/`."] }}
      time={at("@14:11")}
      stepResult={stepResult}
    />
  ),
  stopped: () => (
    <card.StepCard
      event={{ step: "step-9", agent: "reviewer", end: "stopped", brief: ["Reason: Stopped by you."] }}
      time={at("@14:12")}
      stepResult={stepResult}
    />
  ),
});
