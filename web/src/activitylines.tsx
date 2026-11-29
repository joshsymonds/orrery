import type { JSX } from "preact";

import { elapsed } from "./dockwords";
import { Icon, StateGlyph } from "./glyphs";
import type { ActivityLine } from "./work";

// shownLines is how many running things a conversation's activity draws as lines. More than this fold into one line
// that counts them, so the composer never leaves the screen.
const shownLines = 3;

export interface ActivityLinesProps {
  // lines are the conversation's running things, its designs' steps first, as activityOf gives them.
  lines: readonly ActivityLine[];
  // now is the clock the lines' times are read from, in unix seconds.
  now: number;
  // open is the key of the running thing held open as a card, or null when none is: its line, and only its, is lit.
  open: string | null;
  // onOpen is a press on a line: it opens the line's running thing, by its key, or folds it back when it is the one open.
  onOpen: (key: string) => void;
}

// ActivityLines draws what runs under a conversation as one line each above its composer (round 8, D1; section 4): its
// glyph, who it is, what it is for (a shell's command as machine text), what it is doing when it says, and how long it has
// run. Nothing running draws no container, so it takes no room. The first three lines are drawn, and the open thing's line
// too when it is past them; the rest fold into one line that counts them, which opens the first of them. A press on a line
// calls onOpen with its key: the thing opens as a card held beside the conversation, and its line is the one lit.
export function ActivityLines({ lines, now, open, onOpen }: ActivityLinesProps): JSX.Element | null {
  if (lines.length === 0) {
    return null;
  }
  const shown = lines.filter((line, index) => index < shownLines || line.key === open);
  const folded = lines.filter((line) => !shown.includes(line));
  return (
    <div class="activity-lines" role="group" aria-label="running now">
      {shown.map((line) => (
        <button
          key={line.key}
          type="button"
          class={line.key === open ? "activity-line on" : "activity-line"}
          data-key={line.key}
          data-type={line.type}
          aria-pressed={line.key === open}
          onClick={() => onOpen(line.key)}
        >
          <StateGlyph state={line.type === "shell" ? "idle" : "working"} />
          <span class="who">{line.who}</span>
          {line.mono ? <code class="what">{line.what}</code> : <span class="what">{line.what}</span>}
          {line.doing !== "" && <span class="doing">{line.doing}</span>}
          <span class="clock">{elapsed(now - line.started)}</span>
          <Icon name="chevronRight" />
        </button>
      ))}
      {folded.length > 0 && (
        <button type="button" class="activity-line more" onClick={() => onOpen(folded[0].key)}>
          <span class="what">and {folded.length} more running</span>
          <Icon name="chevronRight" />
        </button>
      )}
    </div>
  );
}
