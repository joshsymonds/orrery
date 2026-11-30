// The stories of DesignFace: an invented design's face with no contract yet, with one, with four in their tones, and with
// more than nine.

import type { Stories } from "./catalog/story";
import { DesignFace as Face } from "./designface";
import type { DotTone } from "./heldhead";

export const DesignFace: Stories = {
  none: () => <Face dots={[]} />,
  one: () => <Face dots={["attention"]} />,
  four: () => <Face dots={["ok", "live", "live", "quiet"]} />,
  many: () => <Face dots={Array.from({ length: 11 }, (_, index): DotTone => (index % 3 === 0 ? "ok" : index % 3 === 1 ? "live" : "draft"))} />,
};
