// ByMark: who made a change of a contract, as round 8 draws it (design.js O.by). Yours is quiet, with the person mark;
// the Director's is in the engine's colour on its tint, with the agent mark, since a decision made for the owner is the
// thing to look for. Then the words: yours quoted, the Director's as it gave them.

import type { JSX } from "preact";

import type { ByMark as Mark } from "./contracts";
import { Icon } from "./glyphs";

// ByMark draws the mark: the maker's icon, the verb with who, when and where, each left out when it is empty, and then
// the words, when there are any.
export function ByMark({ mark }: { mark: Mark }): JSX.Element {
  const director = mark.who === "director";
  const parts = [`${mark.verb} by ${director ? "the Director" : "you"}`, mark.at, mark.where].filter((part) => part !== "");
  return (
    <>
      <span class={director ? "by convo" : "by you"}>
        <Icon name={director ? "agent" : "person"} />
        <span>{parts.join(" · ")}</span>
      </span>
      {mark.words !== "" && <span class="why">{director ? mark.words : `“${mark.words}”`}</span>}
    </>
  );
}
