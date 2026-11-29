// The held layout's shared types: the thing a desk holds open beside its conversation, and the motion between two holds.

// HeldKind is the kind of a thing held open: a design, a contract, an epic, a thing running for a conversation or one of
// its designs (round 8, D11: a sub-agent, a shell, or a step of a design's stage), or the list of all a conversation's
// designs and what it steers with none (round 8's designsPage, opened from "+n" in its title).
export type HeldKind = "design" | "contract" | "epic" | "running" | "designs";

// HeldThing is a thing held open. key is its tree key: design:<id>, contract:<id>, epic:<id> or running:<id>, and
// designs:<convo> for a conversation's list of designs, which no row of the tree is. convo is the tree key of the
// conversation that holds it, or "" when no conversation holds it.
export interface HeldThing { kind: HeldKind; key: string; convo: string }

// HeldMove is the motion a change of the held thing draws: "" for none, "open" for a thing held where none was, "switch"
// for another thing in the same conversation, "other" for a thing in another conversation, and "close" for a thing let go.
// "leave" is the mark a card, sheet, tab or neck carries while it folds or fades away after its thing was let go or replaced;
// heldMove never returns it.
export type HeldMove = "" | "open" | "switch" | "other" | "close" | "leave";

// heldMove says which HeldMove a change from before to after draws: open from null to a thing; close from a thing to null;
// switch between two keys with the same convo; other between two keys of different convos; and "" for the same key, or null
// to null.
export function heldMove(before: HeldThing | null, after: HeldThing | null): HeldMove {
  if (before === null) {
    return after === null ? "" : "open";
  }
  if (after === null) {
    return "close";
  }
  if (before.key === after.key) {
    return "";
  }
  return before.convo === after.convo ? "switch" : "other";
}
