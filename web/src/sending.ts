import type { Conversation } from "./conversation";
import type { ConversationItem } from "./gen/orrery/v1/orrery_pb";

// SentText is a message a composer sent: its text and the id of the message it went under, which is the prompt id a
// session's say carries and a pane's send_text carries as the id of its prompt item.
export interface SentText {
  promptId: string;
  text: string;
}

// Sending is a message the page draws as sending until the conversation holds its prompt, or until a delta of its row
// arrives after its delivered receipt. delivered is whether that receipt has arrived: its row then draws as the owner's
// own row, no longer as sending, and the next delta of the row ends the entry.
export interface Sending extends SentText {
  delivered: boolean;
}

// sendingEntry makes the entry for a send that starts, not yet delivered.
export function sendingEntry(sent: SentText): Sending {
  return { ...sent, delivered: false };
}

// unsentEntries returns the entries whose prompt the conversation a row holds has not stored, in their order. An entry
// is sent once a prompt item whose message is its id is held, or, for a session, once its message is in the queued set.
// The text of a held prompt does not match an entry, so an echo of the text under another id leaves the entry unsent.
// With no conversation held, every entry is unsent. It returns entries itself when none is sent.
export function unsentEntries(entries: Sending[], held: Conversation | null): Sending[] {
  if (held === null || entries.length === 0) {
    return entries;
  }
  const kept = entries.filter((entry) => !sentIn(entry.promptId, held));
  return kept.length === entries.length ? entries : kept;
}

function sentIn(promptId: string, held: Conversation): boolean {
  return promptHeld(promptId, held.items) || held.queued.some((message) => message.promptId === promptId);
}

// promptHeld reports whether items hold the prompt of the message id: a prompt item whose message is id. A prompt item
// with no message is not that prompt, and an empty id matches none.
export function promptHeld(id: string, items: ConversationItem[]): boolean {
  return id !== "" && items.some((item) => item.kind === "prompt" && item.message === id);
}

// sameText compares two messages' text as the page does for a sent message: trimmed.
export function sameText(a: string, b: string): boolean {
  return a.trim() === b.trim();
}

// withoutTexts takes texts back out of entries: for each text in order, the first entry still in the list whose text is
// the same text is removed, so entries of equal text are taken one for each text. It returns entries itself when no
// text matches.
export function withoutTexts<T extends { text: string }>(entries: T[], texts: string[]): T[] {
  const kept = [...entries];
  for (const text of texts) {
    const index = kept.findIndex((entry) => sameText(entry.text, text));
    if (index >= 0) {
      kept.splice(index, 1);
    }
  }
  return kept.length === entries.length ? entries : kept;
}
