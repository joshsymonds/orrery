// The held layout's shared types: the thing a desk holds open beside its conversation, and the motion between two holds.

// HeldThing is a thing running for a conversation, held open: key is running:<id>, and convo is the key of the conversation
// that holds it.
export interface HeldThing { key: string; convo: string }

// HeldMove is the motion a change of the held thing draws: "" for none, "open" for a thing held where none was, "switch"
// for another thing in the same conversation, and "close" for a thing let go. "leave" is the mark a card, sheet, tab or
// neck carries while it folds or fades away after its thing was let go or replaced; heldMove never returns it.
export type HeldMove = "" | "open" | "switch" | "close" | "leave";

// heldMove says which HeldMove a change from before to after draws: open from null to a thing; close from a thing to null;
// switch between two keys; and "" for the same key, or null to null.
export function heldMove(before: HeldThing | null, after: HeldThing | null): HeldMove {
  if (before === null) {
    return after === null ? "" : "open";
  }
  if (after === null) {
    return "close";
  }
  return before.key === after.key ? "" : "switch";
}
