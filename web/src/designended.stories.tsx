// The stories of DesignEndedBar: the bar where an ended conversation's dock was while tide-alerts is still open, ended two
// days ago, and with the time it ended unknown. Every word is invented.

import type { Stories } from "./catalog/story";
import * as drawing from "./designended";
import { at, liveEpoch } from "./fixtures/clock";

const now = Date.parse(liveEpoch) / 1000;
const noop = async () => {};

export const DesignEndedBar: Stories = {
  "two-days-ago": () => (
    <drawing.DesignEndedBar
      slug="tide-alerts"
      standing="four contracts are proposed"
      endedAt={Number(at("@-2d 15:10"))}
      now={now}
      onContinue={noop}
    />
  ),
  "time-unknown": () => (
    <drawing.DesignEndedBar slug="tide-alerts" standing="no contract is proposed yet" endedAt={0} now={now} onContinue={noop} />
  ),
};
