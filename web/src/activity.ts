import { activityParts } from "./activity.gen.mjs";
import type { ConversationItem } from "./gen/orrery/v1/orrery_pb";

// Both Director harnesses can end a progress update with this Markdown paragraph.
// Only the immediately following calls inherit it. Never interpret an owner's
// message, command, result or generic bold text as an agent's intent.
export function activityNote(item?: ConversationItem): { title: string; text: string } | undefined {
  const parts = item && activityParts(item.kind, item.text);
  if (parts) return { title: parts[0], text: parts[1] };
}

// Use the same boundary as the transcript. A new reply, question or owner
// message ends the previous label even if the next call has yet to start.
export function currentIntent(items: readonly ConversationItem[]): string {
  for (let index = items.length - 1; index >= 0; index--) {
    const item = items[index];
    if (item.kind !== "tool" && item.kind !== "result") return activityNote(item)?.title ?? "";
  }
  return "";
}
