// The marks a contract's page draws that the icon set does not hold: a design's mark, which the band's pin leads with;
// the after mark, which leads a chip for a contract another starts after; and the steelman's mark, which leads a version's
// steelman chip. Each is drawn on the 16 grid in the current colour, as glyphs.tsx draws its icons, and is hidden from a
// screen reader, since the words beside it say the same.

import type { JSX } from "preact";

import { designMark } from "./convorow";

// ContractGlyphName names one of the contract page's own marks.
export type ContractGlyphName = "design" | "after" | "steel";

// marks holds each mark's path: the design's, round 8's after icon (a line down and along to an arrow, a contract that
// waits for another), and the steelman's (a shield with a check, a pass that read a version).
const marks: Readonly<Record<ContractGlyphName, string>> = {
  design: designMark,
  after: "M3 3v6a2 2 0 0 0 2 2h8M10 8l3 3-3 3",
  steel: "M8 2l5 2v4c0 3-2.2 5-5 6-2.8-1-5-3-5-6V4zM5.8 8l1.6 1.6 2.9-3.2",
};

// ContractGlyph draws the named mark at the icon size.
export function ContractGlyph({ name }: { name: ContractGlyphName }): JSX.Element {
  return (
    <svg class="icon" viewBox="0 0 16 16" aria-hidden="true" data-glyph={name}>
      <path d={marks[name]} />
    </svg>
  );
}
