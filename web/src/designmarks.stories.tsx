// The stories of the design record's marks: the WhoTag for each of the three makers, as a column of them lines up; the
// ByMark for a decision of yours with your words, and for one the Director made with its reason; and the IdChip for each kind
// of id a design names. Every word is invented.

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

export const ByMark: Stories = {
  yours: () => <drawing.ByMark who="you" verb="Chosen" at="13:31" reason="Yes, the sender." />,
  "the-directors": () => (
    <drawing.ByMark who="director" verb="Adopted" at="14:20" reason="The evidence is a line of code and the change is one row." />
  ),
};

export const IdChip: Stories = {
  kinds: () => (
    <span>
      {["R4", "F2", "P1", "A1", "Q3", "S2", "C1"].map((id) => (
        <drawing.IdChip key={id} id={id} />
      ))}
    </span>
  ),
};
