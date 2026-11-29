// The stories of WhoTag: each of the three makers, as a column of them lines up. Every word is invented.

import type { Stories } from "./catalog/story";
import * as drawing from "./designmarks";

export const WhoTag: Stories = {
  "three-makers": () => (
    <span>
      <drawing.WhoTag who="you" />
      <drawing.WhoTag who="director" />
      <drawing.WhoTag who="orreryd" />
    </span>
  ),
};
