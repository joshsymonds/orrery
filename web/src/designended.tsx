// A design whose conversation has ended is never without a way on (round 8, design-convo-ended): where the dock was, the
// conversation says the design is still open and continues it in a new conversation, which starts with the design and its
// log, as Designs.Continue does.

import type { JSX } from "preact";
import { useState } from "preact/hooks";

import { ago } from "./dockwords";
import { Icon, StateGlyph } from "./glyphs";

// DesignEndedBarProps are the design's short name, how it stands in words, when its conversation ended (0 when the time
// is not known) and now, and the continue, which rejects with the refusal's message.
export interface DesignEndedBarProps {
  slug: string;
  standing: string;
  endedAt: number;
  now: number;
  onContinue: () => Promise<void>;
}

// continueFailed is a refused continue's words when its call fails without a message.
const continueFailed = "The design was not continued. Nothing changed.";

// DesignEndedBar stands where an ended conversation's dock was while a design it worked is still open: its state line,
// ended and when; that the conversation has ended and the design is still open, how it stands, and that a new
// conversation starts with the design and its log; and the primary "Continue in a new conversation". The button is held
// while its call is out, and a refusal shows under it.
export function DesignEndedBar({ slug, standing, endedAt, now, onContinue }: DesignEndedBarProps): JSX.Element {
  const [sending, setSending] = useState(false);
  const [failure, setFailure] = useState("");
  const run = async () => {
    setSending(true);
    setFailure("");
    try {
      await onContinue();
    } catch (error) {
      setFailure(error instanceof Error && error.message !== "" ? error.message : continueFailed);
    }
    setSending(false);
  };
  return (
    <div class="dock ended-bar design-ended">
      <div class="dock-box ended" data-state="stopped">
        <div class="statebar">
          <StateGlyph state="stopped" />
          <span class="word">ended</span>
          {endedAt > 0 && <span class="what">{`· ${ago(endedAt, now)}`}</span>}
        </div>
        <p class="ended-lead">
          {`This conversation has ended, and ${slug} is still open: ${standing}. Continue it in a new conversation, which starts with the design and its log.`}
        </p>
        <div class="acts">
          <button type="button" class="btn primary" disabled={sending} onClick={() => void run()}>
            <Icon name="plus" />
            <span>Continue in a new conversation</span>
          </button>
        </div>
        {failure !== "" && <p class="steer-note error">{failure}</p>}
      </div>
    </div>
  );
}
