// DesignFace draws a design's face, as round 8 draws it wherever a design is named by its face (design.js designFace): a
// grid of one dot per contract, each in its contract's tone, three to a row at most, or the design's mark while it has no
// contract. It is the face of a design's work link in a conversation's title, of the phone's sheet head, and of a design
// in the list of a conversation's designs.

import type { JSX } from "preact";

import { designMark } from "./convorow";
import type { DotTone } from "./heldhead";

// faceDots is how many dots a face draws at most: three rows of three.
const faceDots = 9;

// columnsOf is the grid's columns for count dots: one for one dot, two for up to four, and three past that, as the
// wireframe's c1 and c2 grids draw them.
function columnsOf(count: number): 1 | 2 | 3 {
  if (count === 1) {
    return 1;
  }
  return count <= 4 ? 2 : 3;
}

// DesignFace draws dots as a grid, or the design's mark when there are none. The dots past nine are not drawn. It is
// decoration beside the design's name, so it is hidden from the accessibility tree.
export function DesignFace({ dots }: { dots: readonly DotTone[] }): JSX.Element {
  if (dots.length === 0) {
    return (
      <svg class="icon design-mark" viewBox="0 0 16 16" aria-hidden="true">
        <path d={designMark} />
      </svg>
    );
  }
  return (
    <span class="dotgrid" data-columns={columnsOf(dots.length)} aria-hidden="true">
      {dots.slice(0, faceDots).map((tone, index) => (
        <i key={index} data-tone={tone} />
      ))}
    </span>
  );
}
