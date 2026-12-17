import { activityCount, activityTone, previewCall, showActivityTrail } from "./activity.gen.mjs";
// The Lines of a conversation: machinery that hangs on the hairline thread, small and without a rail. A tool call is one
// line, and three or more calls in a row are one run line that opens to a line per call. A line with something to open is
// a button, and what it opens follows it in an opened element.

import { isShell, toolName, toolSummary } from "./shell";
import { createContext, type ComponentChildren } from "preact";
import { useContext, useLayoutEffect, useState } from "preact/hooks";

import { elapsed } from "./dockwords";
import { designToolLine } from "./designtools";
import { useFlash } from "./flash";
import type { ConversationItem } from "./gen/orrery/v1/orrery_pb";
import { Icon, type IconName } from "./glyphs";
import { Markdown } from "./markdown";
import { MarkedText, ReplyText } from "./text";

// partCurrent is the offset within a part of an item's searched text where the current match starts, when it starts in
// that part, and -1 when it does not. The part starts at start in the item's searched text, where findMatches joins the
// item's parts one to a line, so the part after a newline starts one past the part before it.
export function partCurrent(current: number, start: number, length: number): number {
  return current >= start && current < start + length ? current - start : -1;
}

// useReveal opens a fold when revealed turns true, which is when a find's current match moves into it. The owner can
// close the fold after that, and it opens again only when revealed turns true once more. The fold opens in a layout
// effect, so the current mark it holds mounts in the render that follows and scrolls itself into view.
export function useReveal(revealed: boolean, setShown: (shown: boolean) => void): void {
  useLayoutEffect(() => {
    if (revealed) {
      setShown(true);
    }
  }, [revealed]);
}

// toolIcons is the icon of each tool kind the design names. A tool not in it draws the gear.
const toolIcons = new Map<string, IconName>([
  ["Read", "doc"],
  ["Write", "edit"],
  ["Edit", "edit"],
  ["MultiEdit", "edit"],
  ["NotebookEdit", "edit"],
  ["Grep", "search"],
  ["Glob", "search"],
  ["Agent", "agent"],
  ["Task", "agent"],
]);

// toolIcon is the icon a tool's line draws, and a running thing's card draws for the tool it reports.
export function toolIcon(tool: string): IconName {
  return isShell(tool) ? "shell" : toolIcons.get(tool) ?? "gear";
}

function ChangeCounts({ added, removed }: { added: bigint; removed: bigint }) {
  return (
    <span class="changes">
      {added > 0n && <span class="plus">{`+${added}`}</span>}
      {removed > 0n && <span class="minus">{`−${removed}`}</span>}
    </span>
  );
}

// ToolLine draws a tool or question item as one line of its tool's icon, its tool and its input or question. A call with a
// result is a button: a click shows the result under the line, as an opened element, and a second click folds it again.
// A failed result marks the line with a cross. A running call's line carries the running class and the running mark. The
// result opens when the current match moves into it, and then its match is marked. A result that counts lines it added or
// removed draws +N and −M after the input. query and current are as ItemRow's are. A design's or a contract's tool call is
// drawn compactly (round 8, section 4): its short name and the words of its input a reader needs, designToolLine's, marked
// with the query but holding no current match, since its words are not the searched input. tail, when given, ends the
// line: the running clock of the step a design's call started, which the reader draws.
export function ToolLine({
  item,
  result,
  running,
  query,
  current,
  tail,
  onOpen,
}: {
  item: ConversationItem;
  result: ConversationItem | undefined;
  running: boolean;
  query: string;
  current: number;
  tail?: ComponentChildren;
  onOpen?: () => void;
}) {
  const [shown, setShown] = useState(false);
  const [flashing, flash] = useFlash();
  const shell = item.kind === "tool" && isShell(item.tool);
  const called = item.kind === "question" ? item.text : item.command || item.input;
  const inputCurrent = partCurrent(current, 0, called.length);
  const expanded = shell && (shown || inputCurrent >= 0);
  const resultCurrent = result === undefined ? -1 : partCurrent(current, called.length + 1, result.text.length);
  useReveal(resultCurrent >= 0, setShown);
  const compact = item.kind === "tool" ? designToolLine(item.tool, item.input) : null;
  const className = `line tool call${compact === null ? "" : " design-tool"}${running ? " running" : ""}${flashing ? " flash" : ""}`;
  const line = (
    <>
      <Icon name={toolIcon(item.tool)} />
      <b>{compact?.name ?? toolName(item.tool)}</b>
      <span class={expanded ? "in invocation" : "in"}>
        {compact === null ? (
          <MarkedText text={expanded ? called : toolSummary(item.tool, called, item.command ? "full" : "preview")} query={query} current={inputCurrent} />
        ) : (
          <MarkedText text={compact.words} query={query} current={-1} />
        )}
      </span>
      {result !== undefined && (result.added > 0n || result.removed > 0n) && (
        <span class="more"><ChangeCounts added={result.added} removed={result.removed} /></span>
      )}
      {result && (result.error
        ? <span class="fail" role="img" aria-label="Tool flagged an error">✗</span>
        : <Icon name="check" mark="tool-ok" label="Tool succeeded" />)}
      {running && <span class="running-mark">running</span>}
      {tail}
    </>
  );
  if (result === undefined && !shell) {
    return (
      <div class={className} data-shape="line">
        {line}
      </div>
    );
  }
  return (
    <>
      <button
        type="button"
        class={className}
        aria-expanded={shown}
        data-shape="line"
        onClick={() => {
          if (!shown) onOpen?.();
          flash();
          setShown((value) => !value);
        }}
      >
        {line}
      </button>
      {shown && result !== undefined && (
        <div class={result.error ? "opened result err" : "opened result"}>
          <MarkedText text={result.text} query={query} current={resultCurrent} />
        </div>
      )}
    </>
  );
}

// RunCall is one call of a run: its key, its item, its result when it has one, whether it is running, and the current match
// in its searched text.
export type RunCall = {
  key: string;
  item: ConversationItem;
  result: ConversationItem | undefined;
  running: boolean;
  current: number;
};

// Only running clocks subscribe to ticks. A result's timestamp fixes the
// elapsed time, even when the user opens a conversation days later.
export const readerNowContext = createContext<number | undefined>(undefined);

function LiveClock({ start }: { start: bigint }) {
  const now = useContext(readerNowContext);
  return now === undefined || start <= 0n ? null : <span class="activity-time">{elapsed(now - Number(start))}</span>;
}

function duration(start: bigint, end?: bigint) {
  if (start <= 0n || end === undefined || end < start) return null;
  return <span class="activity-time">{elapsed(Number(end - start))}</span>;
}

// Keep the latest four operations in view while following, plus all open
// calls (parallel execution can leave older calls running). Opening a result
// pins the group open so the next event cannot take it away.
export function ToolRun({
  calls,
  query,
  tailOf,
  title,
  live = false,
  detailed = false,
  entry,
}: {
  calls: RunCall[];
  query: string;
  tailOf?: (call: RunCall) => ComponentChildren;
  title?: string;
  live?: boolean;
  detailed?: boolean;
  entry?: string;
}) {
  // A live group starts in preview. Explicitly opened groups remain open
  // when the next reply arrives. Switching views resets the local choice.
  const [choice, choose] = useState<{ detailed: boolean; open?: boolean }>({ detailed });
  const override = choice.detailed === detailed ? choice.open : undefined;
  const setShown = (open: boolean) => choose({ detailed, open });
  useLayoutEffect(() => {
    if (choice.detailed !== detailed) choose({ detailed });
  }, [detailed]);
  useReveal(calls.some(call => call.current >= 0), setShown);
  const running = calls.some(call => call.running);
  const shown = override ?? (live || detailed);
  const preview = live && !detailed && override === undefined;
  const visible = !shown ? [] : preview
    ? calls.filter((call, i) => previewCall(call.running, i, calls.length))
    : calls;
  const earlier = calls.length - visible.length;
  const start = calls[0].item.time;
  let end = 0n;
  let flags = 0;
  let returned = 0;
  let added = 0n;
  let removed = 0n;
  for (const { result } of calls) {
    if (!result) continue;
    returned++;
    if (result.error) flags++;
    if (result.time > end) end = result.time;
    added += result.added;
    removed += result.removed;
  }
  // Count a clean run only when every tool has returned. A missing result
  // after an interruption says nothing about whether the operation worked.
  const complete = returned === calls.length;
  const tone = activityTone(running, flags, complete) || undefined;
  const count = activityCount(calls.length);
  const names = title ? count : toolCounts(calls);
  return (
    <div class="t" data-entry={entry}>
      <span class="gut" />
      <div class="body">
        <div class="line run" data-shape="line" data-outcome={tone}>
          <button
            type="button"
            class={running ? "fold calls running" : "fold calls"}
            aria-expanded={shown}
            onClick={() => setShown(!shown)}
          >
            <b title={title}>{title || count}</b>
            <span class="names">{names}</span>
            {(added > 0n || removed > 0n) && <ChangeCounts added={added} removed={removed} />}
            {flags > 0 && <span class="flagged">{flags} flagged</span>}
            {running && <span class="running-mark">running</span>}
            {showActivityTrail(live, !!title, calls.length) && (
              <span class="trail">
                {calls.map(call => <span key={call.key} class={dotClass(call)} />)}
              </span>
            )}
            {tone === "ok" && <Icon name="check" mark="tool-ok" label="All tool calls succeeded" />}
            {running ? <LiveClock start={start} /> : complete && duration(start, end)}
          </button>
          {visible.length > 0 && (
            <div class="opened calls">
              {earlier > 0 && (
                <button type="button" class="fold earlier" onClick={() => setShown(true)}>
                  {earlier === 1 ? "1 earlier operation" : `${earlier} earlier operations`}
                </button>
              )}
              {visible.map(call => (
                <ToolLine
                  key={call.key}
                  item={call.item}
                  result={call.result}
                  running={call.running}
                  query={query}
                  current={call.current}
                  onOpen={() => setShown(true)}
                  tail={<>
                    {tailOf?.(call)}
                    {call.running ? <LiveClock start={call.item.time} /> : duration(call.item.time, call.result?.time)}
                  </>}
                />
              ))}
            </div>
          )}
        </div>
      </div>
    </div>
  );
}

// sameCalls is whether two runs hold the same calls in the same order: each call has the same key, item, result,
// running state and current match. A run's calls array is rebuilt on each render, so the calls are what is compared, not
// the array.
export function sameCalls(previous: RunCall[], next: RunCall[]): boolean {
  return (
    previous.length === next.length &&
    previous.every((call, index) => {
      const other = next[index];
      return (
        other !== undefined &&
        call.key === other.key &&
        call.item === other.item &&
        call.result === other.result &&
        call.running === other.running &&
        call.current === other.current
      );
    })
  );
}

// toolCounts names each tool of a run once, in first-seen order, with its count when it is more than one. A design's or a
// contract's tool goes by its short name, as its line does.
function toolCounts(calls: RunCall[]): string {
  const counts = new Map<string, number>();
  for (const call of calls) {
    const tool = designToolLine(call.item.tool, "")?.name ?? toolName(call.item.tool);
    counts.set(tool, (counts.get(tool) ?? 0) + 1);
  }
  return [...counts].map(([tool, count]) => (count > 1 ? `${tool} ×${count}` : tool)).join(", ");
}

// dotClass is the class of a call's dot in a run's trail: running while the call is running, failed when its result
// failed, ok when it succeeded, and none when it has no result and is not running.
function dotClass(call: RunCall): string {
  if (call.running) {
    return "dot running";
  }
  if (call.result === undefined) {
    return "dot none";
  }
  return call.result.error === true ? "dot failed" : "dot ok";
}

// ThinkingLine draws an unfinished thinking block as one line, thinking, that opens to the block's text. A click shows the
// text under the line, and a second click folds it again.
export function ThinkingLine({ text }: { text: string }) {
  const [shown, setShown] = useState(false);
  const [flashing, flash] = useFlash();
  return (
    <>
      <button
        type="button"
        class={flashing ? "line thinking flash" : "line thinking"}
        data-shape="line"
        onClick={() => {
          flash();
          setShown((value) => !value);
        }}
      >
        <Icon name={shown ? "chevronDown" : "chevronRight"} />
        thinking
      </button>
      {shown && <div class="opened">{text}</div>}
    </>
  );
}

// NoticeLine draws a notice as one line: its notice word as the label, then its text. An error notice carries the error
// class. query and current are the item's, as ToolLine's are.
export function NoticeLine({ item, query, current }: { item: ConversationItem; query: string; current: number }) {
  return (
    <div class={item.error ? "line notice err" : "line notice"} data-shape="line">
      <span class="notice-kind">
        <MarkedText text={item.notice} query={query} current={partCurrent(current, 0, item.notice.length)} />
      </span>
      {item.text !== "" && (
        <ReplyText
          text={item.text}
          query={query}
          current={partCurrent(current, item.notice.length + 1, item.text.length)}
        />
      )}
    </div>
  );
}

// EngineFold draws a prompt a step's engine sent as one line that opens to its text: Brief with from the engine for a brief,
// and Engine with the text's first line for an engine prompt. The line is drawn as written and is not marked. The text is
// marked, and it opens when the current match is in it, as useReveal says.
export function EngineFold({ item, query, current }: { item: ConversationItem; query: string; current: number }) {
  const [shown, setShown] = useState(false);
  const [flashing, flash] = useFlash();
  useReveal(current >= 0, setShown);
  const brief = item.sender === "brief";
  const [first] = item.text.split("\n");
  const kind = brief ? "brief" : "engine";
  return (
    <>
      <button
        type="button"
        class={flashing ? `line fold ${kind} flash` : `line fold ${kind}`}
        data-shape="line"
        onClick={() => {
          flash();
          setShown((value) => !value);
        }}
      >
        <Icon name={shown ? "chevronDown" : "chevronRight"} />
        <b>{brief ? "Brief" : "Engine"}</b>
        <span class="names">{brief ? "from the engine" : first}</span>
      </button>
      {shown && (
        <div class="opened">
          <div class="reply">
            <Markdown text={item.text} query={query} current={current} />
          </div>
        </div>
      )}
    </>
  );
}
