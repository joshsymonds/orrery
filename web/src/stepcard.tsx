import type { JSX } from "preact";
import { useRef, useState } from "preact/hooks";

import { Block } from "./blocks";
import type { IconName } from "./glyphs";
import { partCurrent } from "./lines";
import { Markdown, drawnText } from "./markdown";
import { clock } from "./reader";

// StepEvent is a step's end: the step's id, the agent that ran it (empty when the block names none), how it ended, and the
// brief the block gives, one string a line.
export interface StepEvent {
  step: string;
  agent: string;
  end: string;
  brief: string[];
}

// blockPattern matches a step's end as store.StepEndBlock writes it: the opening tag with its kind and id first and any
// further attributes after them, the body on lines of its own, and the closing tag. A value holds no raw double quote,
// since the daemon escapes it.
const blockPattern = /^<orrery-event kind="step_end" id="step:([^"]*)"((?: [a-z_]+="[^"]*")*)>\n([\s\S]*)\n<\/orrery-event>$/;
// attributePattern matches one attribute after the id in an opening tag.
const attributePattern = / ([a-z_]+)="([^"]*)"/g;
// entities are the escapes the daemon writes into an attribute value and a body.
const entities: Record<string, string> = { amp: "&", lt: "<", gt: ">", quot: '"' };
// morePrefix starts a block's last line, which points to the full return and is not part of the brief.
const morePrefix = "More: ";

// unescapeText reverses the daemon's escapes in one pass, so &amp;lt; reads as &lt; and not as <.
function unescapeText(text: string): string {
  return text.replace(/&(amp|lt|gt|quot);/g, (_, name: string) => entities[name]);
}

// stepEventOf reads a prompt's text as a step's end. Its brief is the body's lines, without a last line that starts with
// More:. It is null for any other text, and for a block that names no end or no status.
export function stepEventOf(text: string): StepEvent | null {
  const match = blockPattern.exec(text.trim());
  if (match === null) {
    return null;
  }
  const [, step, further, body] = match;
  const attributes = new Map<string, string>();
  for (const [, name, value] of further.matchAll(attributePattern)) {
    attributes.set(name, unescapeText(value));
  }
  const end = attributes.get("end");
  if (end === undefined || !attributes.has("status")) {
    return null;
  }
  const lines = body === "" ? [] : unescapeText(body).split("\n");
  return {
    step: unescapeText(step),
    agent: attributes.get("agent") ?? "",
    end,
    brief: lines.at(-1)?.startsWith(morePrefix) === true ? lines.slice(0, -1) : lines,
  };
}

// briefStarts is where each line of a brief starts in the text a find searches the brief in: its lines drawn one to a line,
// as findMatches joins them.
function briefStarts(lines: string[]): number[] {
  let next = 0;
  return lines.map((line) => {
    const start = next;
    next += drawnText(line).length + 1;
    return start;
  });
}

// returnBody is a return as the fold draws it: pretty-printed when the return parses as JSON, its raw text otherwise.
function returnBody(result: string): string {
  let value: unknown;
  try {
    value = JSON.parse(result);
  } catch {
    return result;
  }
  return JSON.stringify(value, null, 2);
}

// endWords is the chip of each step end whose word is not the end as it is written.
const endWords = new Map<string, string>([
  ["checks_failed", "checks failed"],
  ["engine_restarted", "engine restarted"],
]);

// endLookOf is a step end's tone and icon: done and returned pass, stopped is quiet, and every other end failed.
function endLookOf(end: string): { tone: "ok" | "quiet" | "bad"; icon: IconName } {
  if (end === "done" || end === "returned") {
    return { tone: "ok", icon: "check" };
  }
  if (end === "stopped") {
    return { tone: "quiet", icon: "stop" };
  }
  return { tone: "bad", icon: "cross" };
}

// ReturnLoad is a step's full return as its fold holds it: the return once it loads, failed when it did not load, and
// null until then.
type ReturnLoad = { result: string } | "failed" | null;

// StepCard draws a step's end as a block that names the step's id, its agent when the block names one, the time when one is
// given, and its end as a chip. Its body is each line of the brief as Markdown, marked with the find's query, then, with
// stepResult, a return fold closed until it is opened. The first time the fold is opened, the step's full return is read
// through stepResult. It draws pretty-printed when it is JSON, and a read that fails draws a fixed line. current is the
// offset in the brief's searched text, its lines drawn one to a line, where the current match starts.
export function StepCard({
  event,
  time,
  stepResult,
  query = "",
  current = -1,
}: {
  event: StepEvent;
  time?: bigint;
  stepResult?: (id: string) => Promise<string>;
  query?: string;
  current?: number;
}): JSX.Element {
  const starts = briefStarts(event.brief);
  const [loaded, setLoaded] = useState<ReturnLoad>(null);
  const asked = useRef(false);
  const openReturn = (details: HTMLDetailsElement) => {
    if (stepResult === undefined || asked.current || !details.open) {
      return;
    }
    asked.current = true;
    stepResult(event.step).then(
      (result) => setLoaded({ result }),
      () => setLoaded("failed"),
    );
  };
  const look = endLookOf(event.end);
  return (
    <div class="step-card">
      <Block
        tone={look.tone}
        kind="stepend"
        icon={look.icon}
        label="STEP ENDED"
        who={event.step}
        words={event.agent}
        time={time === undefined ? undefined : clock(time)}
        end={<span class={`chip ${look.tone}`}>{endWords.get(event.end) ?? event.end}</span>}
      >
        {event.brief.map((line, index) => (
          <div key={index} class="step-summary">
            <Markdown text={line} query={query} current={partCurrent(current, starts[index], drawnText(line).length)} />
          </div>
        ))}
        {stepResult !== undefined && (
          <details class="step-return" onToggle={(toggled) => openReturn(toggled.currentTarget)}>
            <summary>return</summary>
            {loaded === "failed" && <p class="error">return could not be loaded</p>}
            {loaded !== null && loaded !== "failed" && <pre>{returnBody(loaded.result)}</pre>}
          </details>
        )}
      </Block>
    </div>
  );
}
