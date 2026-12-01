import type { JSX } from "preact";

import type { ConversationContext, HostEntry, HostStatusResponse } from "./gen/orrery/v1/orrery_pb";
import { HostLabel } from "./hostlabel";
import { hostOffline } from "./hostreach";
import { Meter, type MeterStat } from "./meter";
import { context } from "./tokens/rules";

// StripHost is the host a strip names, and the meters a conversation head's machine band draws for it: the serving host's
// stats as Host.Status gives them (cpu, ram, disk, net), or another host's load and memory from its entry. A page's strip
// draws the name alone.
export type StripHost = Pick<HostStatusResponse, "host"> & { stats?: readonly MeterStat[] };

// seriesCount is how many series colours a band's meters take in turn: the meter at index i takes series
// (i mod seriesCount) + 1.
const seriesCount = 5;

// contextBlocks are the blocks a context draws, numbered from one, each filled from its own percentPerBlock of the
// window.
const contextBlocks = Array.from({ length: context.blocks }, (_, index) => index + 1);
const percentPerBlock = context.percentPerBlock;

// ContextFigure is a context as the strip draws it: its percent of the window, the blocks it fills, and the band its
// percent falls in.
export interface ContextFigure {
  percent: number;
  blocks: number;
  band: "ok" | "warn" | "crit";
}

// PaneStrip is a page's strip, drawn under its title row: the host's name as a HostLabel, and a pane conversation's
// context. With no host it draws no host part, and a context with no tokens or no window draws no context part. A strip
// with neither draws nothing. As a band, it is a conversation head's machine band (round 8, D7), its own row under the
// title row: it begins by saying what it is, the word machine, then names the host and draws each of the host's meters,
// in its series colour in turn, as information on the row's own ground. entry and now, when given, are the host's entry as
// the status lists it and the page's clock: the label says when the host was last heard, offline once the page judges it
// so, and a band of a host judged offline draws no meters.
export function PaneStrip({
  host,
  context,
  band = false,
  entry,
  now,
}: {
  host: StripHost | null;
  context?: ConversationContext;
  band?: boolean;
  entry?: HostEntry;
  now?: number;
}): JSX.Element | null {
  const figure = context === undefined ? null : contextFigure(context);
  if (host === null && figure === null) {
    return null;
  }
  const label =
    host === null ? null : (
      <span class="pane-strip-host">
        <HostLabel name={host.host} entry={entry} now={now} />
      </span>
    );
  if (!band) {
    return (
      <div class="pane-strip">
        {label}
        {context !== undefined && <ContextMeter context={context} />}
      </div>
    );
  }
  const offline = entry !== undefined && now !== undefined && hostOffline(entry, now);
  const stats = offline ? [] : (host?.stats ?? []);
  return (
    <div class="pane-strip machine-band" aria-label="the machine this conversation runs on">
      <span class="machine-lead">
        <span class="rowlabel">machine</span>
        {label}
      </span>
      {stats.map((stat, index) => (
        <Meter key={index} stat={stat} series={(index % seriesCount) + 1} />
      ))}
      {context !== undefined && <ContextMeter context={context} />}
    </div>
  );
}

// ContextMeter draws a conversation's context: five blocks, the filled ones on, and its percent, at its band. Unless bare,
// it also names the context and says its tokens of the window. Its tooltip names it and says its tokens of the window
// either way, for a layout that leaves either out. A context with no tokens or no window draws nothing. A caller that has
// already read the context's figure passes it, so it is read once.
export function ContextMeter({
  context,
  bare = false,
  figure = contextFigure(context),
}: {
  context: ConversationContext;
  bare?: boolean;
  figure?: ContextFigure | null;
}): JSX.Element | null {
  if (figure === null) {
    return null;
  }
  const used = tokensText(context.tokens);
  const size = tokensText(context.window);
  return (
    <span class="ctx" data-level={figure.band} title={`context: ${used} of a ${size} window`}>
      {!bare && <span class="name">context</span>}
      <span class="blocks">
        {contextBlocks.map((block) => (
          <i key={block} class={block <= figure.blocks ? "on" : undefined} />
        ))}
      </span>
      <span class="pct">{`${Math.round(figure.percent)}%`}</span>
      {!bare && <span class="used">{`${used} of ${size}`}</span>}
    </span>
  );
}

// contextFigure reads a context as the strip draws it: the percent of its window, clamped to 0..100, the blocks that
// percent fills, and its band. A context with no tokens or no window has no figure.
export function contextFigure(context: ConversationContext): ContextFigure | null {
  if (context.tokens === 0n || context.window === 0n) {
    return null;
  }
  const percent = Math.min(100, Math.max(0, (Number(context.tokens) * 100) / Number(context.window)));
  return {
    percent,
    blocks: Math.max(percent > 0 ? 1 : 0, Math.round(percent / percentPerBlock)),
    band: bandOf(percent),
  };
}

// bandOf is the level a percent falls in, read from rules' context limits: ok below the first limit, warn below the
// second, and crit from the second on.
function bandOf(percent: number): ContextFigure["band"] {
  if (percent < context.limits[0]) {
    return "ok";
  }
  if (percent < context.limits[1]) {
    return "warn";
  }
  return "crit";
}

// tokensText writes a token count as the strip shows it: thousands under a million, as 152k, and millions from there, as
// 1M, in whole numbers.
function tokensText(tokens: bigint): string {
  const thousands = Math.round(Number(tokens) / 1000);
  return thousands < 1000 ? `${thousands}k` : `${Math.round(Number(tokens) / 1000000)}M`;
}
