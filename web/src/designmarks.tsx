// The WhoTag, the mark round 8 draws wherever a design's record says who did a thing: one maker as a tag of one shape, so a
// column of them lines up. The design's question threads and its log draw it. Who made a decision, with when and why, is
// bymark.tsx's ByMark, and a row's short id is contractline.tsx's IdChip, which the contract's record draws too.

import type { JSX } from "preact";

import { Icon, type IconName } from "./glyphs";
import type { Who } from "./stagewho";

// makerFace is each maker's icon and name: you as a person, the Director as the agent's star, orreryd as the gear.
const makerFace: Readonly<Record<Who, { icon: IconName; name: string }>> = {
  you: { icon: "person", name: "you" },
  director: { icon: "agent", name: "the Director" },
  orreryd: { icon: "gear", name: "orreryd" },
};

// WhoTag draws one of the three makers as a tag of one shape (DECISIONS.md F4): its icon and its name, bold. The
// Director's is in the engine's colour; yours and orreryd's differ by icon and ink only, so the names form a straight edge.
export function WhoTag({ who }: { who: Who }): JSX.Element {
  const face = makerFace[who];
  return (
    <span class={`whotag ${who}`}>
      <Icon name={face.icon} />
      <span>{face.name}</span>
    </span>
  );
}
