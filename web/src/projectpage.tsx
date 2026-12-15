import { toolName, toolSummary } from "./shell";
import type { JSX } from "preact";
import { useState } from "preact/hooks";

import { designName } from "./convorow";
import { hungName } from "./epicrow";
import { Icon, StateGlyph } from "./glyphs";
import { HostLabel } from "./hostlabel";
import { ageText, clockText, glyphStateOf, parseTool, quietRow, shortName, stateWaiting, waitingText } from "./inboxrow";
import type { Row } from "./rows";
import { contextFigure } from "./strip";
import { TitleRow } from "./titlerow";
import { asksThroughDesign, type Convo, changedOf, type Hung, type Project } from "./tree";
import { projectWaiting } from "./treefilter";
import { DesignWorkCard, designWorkCardOf, WorkCard, workCardOf } from "./workcard";

// ProjectPage draws one project of the inbox tree as its page: its name in the title row with New session here (in the
// foot bar under 760 px, with Back in the title row), its path and its host as a label, its counts, its Conversations
// with what each last said or asks and its WorkCards, and the ended line, which unfolds the ended conversations. A
// conversation and a WorkCard each call onOpen with their key. The counts and the last change are the tree's own, read
// from the project.
export function ProjectPage({
  project,
  now,
  narrow,
  onOpen,
  onNewHere,
  onBack,
}: {
  project: Project;
  now: number;
  narrow: boolean;
  onOpen: (key: string) => void;
  onNewHere: (dir: string) => void;
  onBack: () => void;
}): JSX.Element {
  const [unfolded, setUnfolded] = useState(false);
  const epics = project.convos.reduce((total, convo) => total + convo.hung.filter((hung) => hung.kind === "epic").length, 0);
  const waits = projectWaiting(project);
  const newest = Math.max(0, ...[...project.convos, ...project.ended].map((convo) => changedOf(convo)));
  const newHere = project.dir !== "";
  return (
    <section class="read project" aria-label="project">
      <div class="head">
        <TitleRow crumbs={[{ label: project.name }]} onBack={onBack}>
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
              <span>
                <Icon name="pools" />
                {countWords(epics, "Change", "Changes")}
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
          <NewHereButton grow onClick={() => onNewHere(project.dir)} />
        </div>
      )}
    </section>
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
// said or asks, and, beside its age, its context as a percent of its window when its row has a figure; and under it a
// DesignWorkCard for each design it works, which holds that design's contracts and epics as its lines (round 8, section
// 4), then a WorkCard for each other thing the tree hung under it. A conversation with no row of its own is its one thing:
// its title is that thing's name, or its design's, its glyph is the state its card reads, and it says nothing it last
// said. A quiet row, waiting but put off or archived, draws the idle glyph, as the inbox row does, and a failed row or an
// unbound pane draws the broken glyph; a row at rest whose design has questions open is waiting, as the inbox draws it.
function ConvoLine({ convo, now, onOpen }: { convo: Convo; now: number; onOpen: (key: string) => void }): JSX.Element {
  const row = convo.row === null || !asksThroughDesign(convo) ? convo.row : { ...convo.row, state: stateWaiting };
  const designs = convo.designs ?? [];
  const designed = new Set(designs.flatMap((node) => node.hung.map((hung) => hung.key)));
  const loose = convo.hung.filter((hung) => !designed.has(hung.key));
  const own = convo.row === null ? ownLook(convo, now) : null;
  const context = contextWordsOf(row);
  return (
    <div class="pconv">
      <button type="button" class="pc-row" data-key={convo.key} onClick={() => onOpen(convo.key)}>
        <StateGlyph state={row === null ? (own?.glyph ?? "idle") : glyphStateOf(row)} />
        <span class="t">{row !== null ? row.label : own?.name}</span>
        {row !== null && <Said row={row} now={now} />}
        <span class="end">
          {context !== "" && <span class="t-label">{context}</span>}
          <span class="id">{ageText(changedOf(convo), now)}</span>
          <Icon name="chevronRight" />
        </span>
      </button>
      {(designs.length > 0 || loose.length > 0) && (
        <div class="pc-kids">
          {designs.map((design) => (
            <DesignWorkCard key={design.key} card={designWorkCardOf(design, now)} onOpen={onOpen} />
          ))}
          {loose.length > 0 && (
            <div class="cards">
              {loose.map((hung) => (
                <WorkCard key={hung.key} card={workCardOf(hung, now)} onOpen={onOpen} />
              ))}
            </div>
          )}
        </div>
      )}
    </div>
  );
}

// ownLook is the glyph state and the title of a conversation with no row of its own: a design's short name, and the state
// its card's tone reads, waiting on you, working, done once it has released, or idle; or its one thing's name, and the state
// that thing's card reads.
function ownLook(convo: Convo, now: number): { glyph: string; name: string } {
  const [node] = convo.designs ?? [];
  if (node !== undefined) {
    const tone = designWorkCardOf(node, now).tone;
    const glyph = tone === "attention" ? "waiting" : tone === "live" ? "working" : tone === "ok" ? "done" : "idle";
    return { glyph, name: designName(node.design.id) };
  }
  const [thing] = convo.hung;
  return { glyph: ownState(thing, now), name: hungName(thing) };
}

// ownState is the glyph state of a thing drawn as its own conversation: waiting on you, working, or idle, as its card's
// tone reads it.
function ownState(hung: Hung, now: number): string {
  const tone = workCardOf(hung, now).tone;
  if (tone === "attention") {
    return "waiting";
  }
  return tone === "live" ? "working" : "idle";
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
function contextWordsOf(row: Row | null): string {
  const figure = row?.contextFigure === undefined ? null : contextFigure(row.contextFigure);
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
