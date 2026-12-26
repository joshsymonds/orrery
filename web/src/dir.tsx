import type { ComponentChildren, JSX } from "preact";

import type { HostEntry } from "./gen/orrery/v1/orrery_pb";
import { Icon } from "./glyphs";
import { HostLabel } from "./hostlabel";
import type { Project } from "./tree";

// DirProps are a project's card: the project; whether it is folded; the waiting count a folded head says; whether the
// ended line is open; the presses; the conversations that hang under the head, which the caller draws; the ended
// conversations, which the caller draws and the card shows only while the ended line is open; whether the ended line's
// button is marked as moving, when a move landed behind it; the project's host as the status lists it, and the page's
// clock, which say when that host was last heard and whether it is offline; and, when given, the press that opens the
// project's page from its head.
export interface DirProps {
  project: Project;
  folded: boolean;
  waiting: number;
  endedOpen: boolean;
  onFold: () => void;
  onEnded: () => void;
  onOpen?: (key: string) => void;
  moving?: boolean;
  entry?: HostEntry;
  now?: number;
  // What the card says of the project's schedules, and how many could not start. With onOpen it is a line that opens the
  // project's page, which holds them.
  scheduled?: { words: string; problems: number };
  children: ComponentChildren;
  ended: ComponentChildren;
}

// Dir draws a project's card. Its head is the fold button, the folder icon, the project's name and path, and the host the
// project's rows run on, drawn once as a heading label (none for a card with no host), with the words that say when that
// host was last heard, offline once the page judges it so, with queue details reserved for Hosts. With onOpen, the folder, the name
// and the path are one button that opens the project.
// Folded, the head also says how many things wait on you (only when the count is not zero) and how many conversations it
// holds, and nothing else is drawn. Open, the conversations hang from a line under the head, then the ended line, which
// opens to the ended conversations.
export function Dir({
  project,
  folded,
  waiting,
  endedOpen,
  onFold,
  onEnded,
  onOpen,
  moving = false,
  entry,
  now,
  scheduled,
  children,
  ended,
}: DirProps): JSX.Element {
  const label = (
    <>
      <Icon name="folder" />
      <span class="project-name">{project.name}</span>
      <span class="path">{project.path}</span>
      {project.host && (
        <span class="dir-host">
          <HostLabel name={project.host} heading entry={entry} now={now} />
        </span>
      )}
    </>
  );
  const head = (
    <div class="dir-head">
      <button
        type="button"
        class="fold"
        aria-expanded={!folded}
        aria-label={`${folded ? "Unfold" : "Fold"} ${project.name}`}
        onClick={() => onFold()}
      >
        <Icon name={folded ? "chevronRight" : "chevronDown"} />
      </button>
      {onOpen === undefined ? (
        <div class="proj">{label}</div>
      ) : (
        <button
          type="button"
          class="proj"
          title={`Everything working in ${project.path === "" ? project.name : project.path}`}
          onClick={() => onOpen(project.key)}
        >
          {label}
        </button>
      )}
      <span class="end">
        {folded && waiting > 0 && <span class="is-attention">{waiting} waiting</span>}
        {folded && conversationCount(project) > 0 && <span>{conversationCount(project)}</span>}
      </span>
    </div>
  );
  if (folded) {
    return (
      <section class="dir" aria-label={project.name}>
        {head}
      </section>
    );
  }
  const hasEnded = project.ended.length > 0;
  return (
    <section class="dir" aria-label={project.name}>
      {head}
      <div class="dir-kids">
        {children}
        {scheduled !== undefined && onOpen !== undefined && (
          <button type="button" class="fold-line" data-scheduled onClick={() => onOpen(project.key)}>
            <Icon name="clock" />
            <span>{scheduled.words}</span>
            {scheduled.problems > 0 && <span class="is-attention">{scheduled.problems} could not start</span>}
          </button>
        )}
        {hasEnded && (
          <button
            type="button"
            class="fold-line"
            aria-expanded={endedOpen}
            data-moving={moving ? "true" : undefined}
            onClick={() => onEnded()}
          >
            <Icon name={endedOpen ? "chevronDown" : "chevronRight"} />
            <span>{project.ended.length} ended</span>
          </button>
        )}
        {hasEnded && endedOpen && ended}
      </div>
    </section>
  );
}

// conversationCount is how many conversations a project holds.
function conversationCount(project: Project): number {
  return project.convos.length + project.ended.length;
}
