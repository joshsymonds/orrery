import { toolName, toolSummary } from "./shell";
import type { ComponentChildren, JSX } from "preact";
import { useState } from "preact/hooks";

import { Icon, StateGlyph } from "./glyphs";
import { HostLabel } from "./hostlabel";
import { ServiceRow, ageText, clockText, glyphStateOf, parseTool, quietRow, shortName, stateWaiting, waitingText } from "./inboxrow";
import type { Row } from "./rows";
import { contextFigure } from "./strip";
import { TitleRow } from "./titlerow";
import type { Convo, Project } from "./tree";
import { projectWaiting } from "./treefilter";

// ProjectPage draws one project of the inbox tree as its page: its name in the title row with New session here (in the
// foot bar under 760 px, with Back in the title row), its path and its host as a label, its counts, its Conversations
// with what each last said or asks, and the ended line, which unfolds the ended conversations. A conversation calls onOpen
// with its key. The counts and the last change are the tree's own, read from the project. children is the project's
// scheduled work, drawn over its conversations, and onSchedule, when given, draws the command that adds to it. The page
// may hold no conversation: scheduled work outlives them.
export function ProjectPage({
  project,
  now,
  narrow,
  onOpen,
  onNewHere,
  onBack,
  onSchedule,
  children,
}: {
  project: Project;
  now: number;
  narrow: boolean;
  onOpen: (key: string) => void;
  onNewHere: (dir: string) => void;
  onBack: () => void;
  onSchedule?: () => void;
  children?: ComponentChildren;
}): JSX.Element {
  const [unfolded, setUnfolded] = useState(false);
  const waits = projectWaiting(project);
  const newest = Math.max(0, ...[...project.convos, ...project.ended].map((convo) => convo.row.changed));
  const newHere = project.dir !== "";
  return (
    <section class="read project" aria-label="project">
      <div class="head">
        <TitleRow crumbs={[{ label: project.name }]} onBack={onBack}>
          {!narrow && newHere && onSchedule && <ScheduleButton grow={false} onClick={onSchedule} />}
          {!narrow && newHere && <NewHereButton grow={false} onClick={() => onNewHere(project.dir)} />}
        </TitleRow>
      </div>
      <div class="spage">
        <div class="inner">
          <section class="proj-head">
            <span class="path">{project.path}</span>
            <HostLabel name={project.host} />
            <div class="counts">
              <span>
                <Icon name="chat" />
                {countWords(project.convos.length, "conversation", "conversations")}
              </span>
              {waits > 0 && (
                <span class="is-attention">
                  <Icon name="question" />
                  {waitsWords(waits)}
                </span>
              )}
              {newest > 0 && (
                <span>
                  <Icon name="clock" />
                  {`last change ${ageText(newest, now)} ago`}
                </span>
              )}
            </div>
          </section>
          {children}
          {project.convos.length > 0 && (
            <section>
              <div class="sec">
                <span class="name">Conversations</span>
                <span class="n">{project.convos.length}</span>
              </div>
              <div class="pconvs">
                {project.convos.map((convo) => (
                  <ConvoLine key={convo.key} convo={convo} now={now} onOpen={onOpen} />
                ))}
              </div>
            </section>
          )}
          {project.ended.length > 0 && (
            <section>
              <button type="button" class="fold-line" aria-expanded={unfolded} onClick={() => setUnfolded((open) => !open)}>
                <Icon name={unfolded ? "chevronDown" : "chevronRight"} />
                <span>{countWords(project.ended.length, "ended conversation", "ended conversations")}</span>
              </button>
              {unfolded && (
                <div class="pconvs">
                  {project.ended.map((convo) => (
                    <ConvoLine key={convo.key} convo={convo} now={now} onOpen={onOpen} />
                  ))}
                </div>
              )}
            </section>
          )}
        </div>
      </div>
      {narrow && newHere && (
        <div class="cmdbar">
          {onSchedule && <ScheduleButton grow onClick={onSchedule} />}
          <NewHereButton grow onClick={() => onNewHere(project.dir)} />
        </div>
      )}
    </section>
  );
}

// ScheduleButton opens the form that schedules work in the project.
function ScheduleButton({ grow, onClick }: { grow: boolean; onClick: () => void }): JSX.Element {
  return (
    <button type="button" class={grow ? "btn grow" : "btn"} onClick={onClick}>
      <Icon name="clock" />
      Schedule work
    </button>
  );
}

// NewHereButton is the New session here command, which starts a session in the project's directory.
function NewHereButton({ grow, onClick }: { grow: boolean; onClick: () => void }): JSX.Element {
  return (
    <button type="button" class={grow ? "btn grow" : "btn"} onClick={onClick}>
      <Icon name="plus" />
      New session here
    </button>
  );
}

// ConvoLine draws one conversation of the page: a button that opens it, with its state's glyph, its title, what it last
// said or asks, and, beside its age, its context as a percent of its window when its row has a figure. A quiet row, waiting
// but put off or archived, draws the idle glyph, as the inbox row does, and a failed row or an unbound pane draws the broken
// glyph.
function ConvoLine({ convo: { key, row }, now, onOpen }: { convo: Convo; now: number; onOpen: (key: string) => void }): JSX.Element {
  if (row.serviceRole) return <ServiceRow row={row} onOpen={() => onOpen(key)} />;
  const context = contextWordsOf(row);
  return (
    <div class="pconv">
      <button type="button" class="pc-row" data-key={key} onClick={() => onOpen(key)}>
        <StateGlyph state={glyphStateOf(row)} />
        <span class="t">{row.label}</span>
        <Said row={row} now={now} />
        <span class="end">
          {context !== "" && <span class="t-label">{context}</span>}
          <span class="id">{ageText(row.changed, now)}</span>
          <Icon name="chevronRight" />
        </span>
      </button>
    </div>
  );
}

// Said draws what a row last said or asks, in the inbox row's words: a waiting row's question, led by its icon, or else
// what it waits on, in the asks style unless the row is quiet; a working pane's tool, its argument and its clock; a
// terminal with no conversation; a session's summary. Any other row says nothing.
function Said({ row, now }: { row: Row; now: number }): JSX.Element | null {
  if (row.state === stateWaiting) {
    const asks = row.question !== "";
    return (
      <span class={asks && !quietRow(row) ? "said asked" : "said"}>
        {asks && <Icon name="question" />}
        {waitingText(row)}
      </span>
    );
  }
  const tool = row.kind === "pane" && row.state === "working" ? parseTool(row.tool) : null;
  if (tool !== null) {
    return (
      <span class="said">
        <span class="name">{shortName(toolName(tool.name))}</span>
        {tool.input !== "" && ` ${toolSummary(tool.name, tool.input, "preview")}`}
        {tool.start > 0 && ` · ${clockText(now - tool.start)}`}
      </span>
    );
  }
  if (row.kind === "pane" && row.state === "") {
    return <span class="said">a terminal with no conversation</span>;
  }
  if (row.kind === "session" && row.summary !== "") {
    return <span class="said">{row.summary}</span>;
  }
  return null;
}

// contextWordsOf is a row's context as its line says it: its percent of its window, rounded, then the word context. A row
// with no figure says nothing.
function contextWordsOf(row: Row): string {
  const figure = row.contextFigure === undefined ? null : contextFigure(row.contextFigure);
  return figure === null ? "" : `${Math.round(figure.percent)}% context`;
}

// countWords is a count with its noun, singular for one.
function countWords(count: number, one: string, many: string): string {
  return `${count} ${count === 1 ? one : many}`;
}

// waitsWords is what waits on you, counted.
function waitsWords(count: number): string {
  return count === 1 ? "1 thing waits on you" : `${count} things wait on you`;
}
