// The marks round 8 draws wherever a design's record says who did a thing or names a row: the WhoTag, one maker as a tag of
// one shape so a column of them lines up; the ByMark, who made a decision with when and why; and the IdChip, a row's short
// id coloured by its kind. The design's page, its steelman, its question threads and its log draw them alike.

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

// ByMarkProps are who made a decision, the verb it is told with ("Adopted", "Chosen", "Delegated"), when, and why: the
// Director's reason, or your words, which the mark quotes.
export interface ByMarkProps {
  who: Who;
  verb?: string;
  at?: string;
  reason?: string;
}

// ByMark draws who made a decision, as "Adopted by the Director · 14:20", then its reason under the same line. Yours is
// quiet and quotes your words; the Director's is in the engine's colour, on its tint, since a decision made for you is the
// thing to look for (round 8, "Who decided is always said").
export function ByMark({ who, verb = "", at = "", reason = "" }: ByMarkProps): JSX.Element {
  const face = makerFace[who];
  const look = who === "director" ? "convo" : who === "orreryd" ? "orrery" : "you";
  const said = verb === "" ? face.name : `${verb} by ${face.name}`;
  return (
    <>
      <span class={`bymark ${look}`}>
        <Icon name={face.icon} />
        <span>{at === "" ? said : `${said} · ${at}`}</span>
      </span>
      {reason !== "" && <span class="bymark-why">{who === "you" ? `“${reason}”` : reason}</span>}
    </>
  );
}

// IdChip draws a row's short id (R4, F2, Q3, D1) in its kind's colour, the kind being the id's first letter.
export function IdChip({ id }: { id: string }): JSX.Element {
  return (
    <span class="idc" data-k={id.charAt(0)}>
      {id}
    </span>
  );
}
