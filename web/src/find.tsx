import type { JSX } from "preact";
import { useEffect, useRef } from "preact/hooks";

import type { ConversationItem, EngineText } from "./gen/orrery/v1/orrery_pb";
import { Icon } from "./glyphs";
import { drawnText } from "./markdown";
import { stepEventOf } from "./stepcard";
import { occurrences } from "./text";

// Match is one occurrence of a query in a conversation's drawn text: item is the index of the item it is drawn in, and
// start is its offset in that item's searched text. A call's result is searched as part of its call, so a match in the
// result has the call's index. A live reply is not an item: its match's item is the item count plus the live block's
// index among the unfinished blocks, so the matches of the items and of the live replies are told apart by their item.
export interface Match {
  item: number;
  start: number;
}

// findMatches returns the case-insensitive occurrences of query in the drawn text of items, in item order, then those
// of the unfinished text blocks, in their order. A prompt is searched as its Markdown draws, a step's
// end by the lines of its brief, a call by its input or question and by the text of the result that answers it, a notice
// by its kind and text, a compaction by its summary, an agent-finished item by its name and description, and a live reply
// as Markdown draws it. Unfinished thinking is not searched. An interrupted item and a result that answers no call are not
// searched. An empty query matches nothing.
export function findMatches(items: ConversationItem[], query: string, unfinished: EngineText[] = []): Match[] {
  // A closed find bar also reaches here on streaming updates. Avoid parsing the transcript as Markdown.
  if (query === "") return [];
  const answers = resultsByCall(items);
  const matches: Match[] = [];
  items.forEach((item, index) => {
    for (const [start] of occurrences(searchedText(item, answers.get(index)), query)) {
      matches.push({ item: index, start });
    }
  });
  unfinished.forEach((block, index) => {
    if (block.kind !== "text") {
      return;
    }
    for (const [start] of occurrences(drawnText(block.text), query)) {
      matches.push({ item: items.length + index, start });
    }
  });
  return matches;
}

// searchedText is the text an item's occurrences are found in, the parts it draws joined one to a line, so a query with
// no line break cannot match across two parts. result is the result that answers the item, when it is a call.
function searchedText(item: ConversationItem, result: ConversationItem | undefined): string {
  switch (item.kind) {
    case "prompt": {
      const step = item.sender === "event" ? stepEventOf(item.text) : null;
      return step === null ? drawnText(item.text) : joinParts(step.brief.map((line) => drawnText(line)));
    }
    case "tool":
    case "question":
      return joinParts([item.kind === "question" ? item.text : item.command || item.input, result?.text]);
    case "notice":
      return joinParts([item.notice, item.text]);
    case "compaction":
      return item.text;
    case "agent_finished":
      return joinParts([item.tool, item.text]);
    case "interrupted":
    case "result":
      return "";
    default:
      return drawnText(item.text);
  }
}

function joinParts(parts: (string | undefined)[]): string {
  return parts.filter((part) => part !== undefined).join("\n");
}

// resultsByCall pairs each result with the call it answers, as reader.tsx does: a result answers the latest call before
// it with the same id, and a later result for that call replaces an earlier one. The map is keyed by the call's index.
function resultsByCall(items: ConversationItem[]): Map<number, ConversationItem> {
  const callIndexById = new Map<string, number>();
  const results = new Map<number, ConversationItem>();
  items.forEach((item, index) => {
    if (item.kind === "tool" || item.kind === "question") {
      callIndexById.set(item.id, index);
    } else if (item.kind === "result") {
      const call = callIndexById.get(item.id);
      if (call !== undefined) {
        results.set(call, item);
      }
    }
  });
  return results;
}

// FindBar is the find field over the transcript: a focused input for the query, then the current match as n of N, or
// no matches when a query finds none, and nothing while the query is empty. Enter goes to the next match and
// Shift+Enter to the previous, and Escape or the Close find button closes the bar. The keys the bar handles stop here,
// so the page's keydown handler never sees them.
export function FindBar({
  query,
  matches,
  current,
  onQuery,
  onNext,
  onPrevious,
  onClose,
}: {
  query: string;
  matches: number;
  current: number;
  onQuery: (query: string) => void;
  onNext: () => void;
  onPrevious: () => void;
  onClose: () => void;
}): JSX.Element {
  const field = useRef<HTMLInputElement>(null);
  useEffect(() => {
    field.current?.focus();
  }, []);
  const onKeyDown = (event: KeyboardEvent) => {
    switch (event.key) {
      case "Enter":
        event.stopPropagation();
        if (event.shiftKey) {
          onPrevious();
        } else {
          onNext();
        }
        break;
      case "Escape":
        event.stopPropagation();
        onClose();
        break;
    }
  };
  return (
    <div class="find">
      <Icon name="search" />
      <input
        ref={field}
        type="text"
        value={query}
        placeholder="Find in this conversation"
        onInput={(event) => onQuery(event.currentTarget.value)}
        onKeyDown={onKeyDown}
      />
      {matches > 0 && <span class="count">{`${current + 1} of ${matches}`}</span>}
      {matches === 0 && query !== "" && <span class="count">no matches</span>}
      <button type="button" class="icon" aria-label="Close find" onClick={onClose}>
        <Icon name="close" />
      </button>
    </div>
  );
}
