import type { JSX } from "preact";

import { designName } from "./convorow";
import { elapsed } from "./dockwords";
import { stepSubject, stepWords } from "./designrows";
import type { DesignStep } from "./gen/orrery/v1/designs_pb";
import type { ConversationItem } from "./gen/orrery/v1/orrery_pb";
import { Icon, StateGlyph } from "./glyphs";
import type { HeldPill } from "./heldhead";
import { toolIcon } from "./lines";
import { Markdown } from "./markdown";
import { clock } from "./reader";
import type { ActivityLine } from "./work";

// The held card of a thing running for a conversation or one of its designs (round 8, D11, section 4): opened from its
// line above the composer or its row in the tree, it says what the thing is for and what it is doing, in place of round
// 6's side panel of a conversation's lists.

// RunningThing is a running thing as its card draws it: its key, running:<id>; its type; who it is and what it is for, which
// the card's head names; its brief, what it was started to do, in full where that is held; when it started, in unix
// seconds; what it is doing now, "" when it says nothing; and what started it, which the note under the brief says.
export interface RunningThing {
  key: string;
  type: ActivityLine["type"];
  who: string;
  what: string;
  brief: string;
  started: number;
  doing: string;
  starter: string;
}

// runningThingOf is the running thing of an activity line, or of a design's step when its line is not drawn yet (the step's
// record is held, its conversation's stream is not), with the items of its conversation. An agent's brief is the input of
// the Agent call that started it, read from the transcript by the tool use's id when the transcript holds it, and a
// shell's the call's input in the same way; else, and for a step with no record, the brief is what the line says it is for.
// A step's brief is what it looks into, from its design's record, and a discovery pass, which looks into nothing past its
// design, is briefed by who it is and its design: "steelman discovery on tide-alerts". An agent or a shell was started by
// the conversation's turn, and a step by its design.
export function runningThingOf(
  line: ActivityLine | undefined,
  step: { design: string; step: DesignStep } | null,
  items: readonly ConversationItem[],
): RunningThing | null {
  if (line === undefined && step === null) {
    return null;
  }
  const design = step?.design ?? line?.design ?? "";
  if (step !== null && (line === undefined || line.type === "step")) {
    const words = stepWords(step.step, step.design);
    return {
      key: `running:${step.step.step}`,
      type: "step",
      who: words.who,
      what: words.what,
      brief: stepSubject(step.step, step.design) || `${words.who} ${words.what} on ${designName(design)}`,
      started: line?.started ?? Number(step.step.created),
      doing: line?.doing ?? "",
      starter: `the design ${designName(design)}`,
    };
  }
  if (line === undefined) {
    return null;
  }
  const call = line.toolUseId === "" ? undefined : items.find((item) => item.kind === "tool" && item.id === line.toolUseId);
  return {
    key: `running:${line.key}`,
    type: line.type,
    who: line.who,
    what: line.what,
    brief: call?.input || line.what,
    started: line.started,
    doing: line.doing,
    starter: line.type === "step" ? `the design ${designName(design)}` : "this conversation's turn",
  };
}

// runningTitle is the card's head's title: who the thing is and what it is for.
export function runningTitle(thing: RunningThing): string {
  return `${thing.who} · ${thing.what}`;
}

// runningPill is the pill of the card's head's second line: that the thing runs, with its clock, in the live tone (D11).
export function runningPill(thing: RunningThing, now: number): HeldPill {
  return { text: `running · ${elapsed(now - thing.started)}`, tone: "live" };
}

// RunningCard draws the held card's body for a running thing. "What it is for" is its brief, as Markdown, then a note that
// says what started it and when. "What it is doing" is the last thing it reported, drawn as a running tool line with its
// tool's icon, its tool and its argument and the thing's clock; a thing that has reported nothing says it is running, with
// its clock. A note says its line goes when it ends. A sub-agent's own tool lines are not served, so the line is its last
// report alone.
export function RunningCard({ thing, now }: { thing: RunningThing; now: number }): JSX.Element {
  const [tool, ...rest] = thing.doing.split(" ");
  const verb = thing.type === "shell" ? "Left running by" : "Started by";
  return (
    <div class="running-card">
      <section aria-label="what it is for">
        <div class="sec">
          <Icon name="goal" />
          <span class="name">What it is for</span>
        </div>
        <div class={thing.type === "shell" ? "running-brief mono" : "running-brief"}>
          {thing.type === "shell" ? <code>{thing.brief}</code> : <Markdown text={thing.brief} />}
        </div>
        <p class="inote">{`${verb} ${thing.starter} at ${clock(BigInt(thing.started))}.`}</p>
      </section>
      <section aria-label="what it is doing">
        <div class="sec" data-hue="live">
          <Icon name="clock" />
          <span class="name">What it is doing</span>
        </div>
        <div class="lines">
          {thing.doing !== "" ? (
            <div class="line tool call running" data-shape="line">
              <Icon name={toolIcon(tool)} />
              <b>{tool}</b>
              <span class="in">{rest.join(" ")}</span>
              <span class="running-mark">{elapsed(now - thing.started)}</span>
            </div>
          ) : (
            <div class="line running" data-shape="line">
              <StateGlyph state={thing.type === "shell" ? "idle" : "working"} />
              <span class="in">{`running for ${elapsed(now - thing.started)}`}</span>
            </div>
          )}
        </div>
        <p class="inote">When it ends, its line above the composer goes, and it is a line in the conversation where it ended.</p>
      </section>
    </div>
  );
}
