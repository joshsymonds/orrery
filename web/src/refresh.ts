import type { WatchResponse } from "./gen/orrery/v1/orrery_pb";

// changesRows is whether an Events.Watch event can change the rows loadRows reads: the panes, the pane sessions and the
// headless sessions.
//
// A pane session changes only with a session event. A headless session's row reads its session columns, which only
// engine_added and engine_changed write, the first prompt, the newest main-conversation reply, which is a finished
// assistant text block outside any tool use, and the time of that reply or of the newest request that was not refused. So
// a block of another kind, a refused request, a withdrawn request, a turn's end, an interrupt and a background task change
// no row, and neither does an engine_text, which is the text so far of an unfinished block and is never stored as an
// event.
//
// An event of a kind this page does not know can change them.
export function changesRows(event: WatchResponse): boolean {
  const payload = event.event;
  switch (payload.case) {
    case "engineText":
    case "engineTask":
    case "engineRequestCanceled":
    case "engineTurnEnded":
    case "engineInterrupt":
      return false;
    case "engineRequest":
      return !payload.value.refused;
    case "engineBlock": {
      const block = payload.value;
      return block.kind === "text" && block.role === "assistant" && block.parentToolUseId === "";
    }
    default:
      return true;
  }
}
